package proxy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"caas-proxy/cache"
	"caas-proxy/events"
	"caas-proxy/metrics"
	"caas-proxy/privacy"
	"caas-proxy/router"
	"caas-proxy/telemetry"
	"caas-shared/keys"
	"caas-shared/rules"
	"caas-shared/schemas"
	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"
)

type Options struct {
	ProxyID         string
	Router          *router.Router
	Cache           *cache.Cache
	Matcher         *rules.Matcher
	Dispatcher      *events.Dispatcher
	Tracker         *telemetry.Tracker
	AuthSalt               string
	SensitiveFields        []string
	IgnoredResponseHeaders []string
	MaxBodyBytes           int
	HTTPClient      *http.Client
	RandFloat64     func() float64  // injectable for deterministic canary tests
	NowFn           func() time.Time // injectable for deterministic TTL / refresh tests
}

// Proxy is the unified CaaS data-plane HTTP handler.
type Proxy struct {
	proxyID          string
	router           *router.Router
	cache            *cache.Cache
	matcher          *rules.Matcher
	dispatcher       *events.Dispatcher
	tracker          *telemetry.Tracker
	authSalt         string
	sensitiveFields  []string
	maxBodyBytes     int
	client           *http.Client
	randFloat64      func() float64
	nowFn            func() time.Time
	sfGroup                singleflight.Group
	ongoingRefreshes       sync.Map
	cachingDisabled        atomic.Bool
	ignoredMu              sync.RWMutex
	ignoredResponseHeaders []string
}

// SetCachingDisabled toggles proxy-wide caching bypass (pass-through mode) controlled by caas-cp.
func (p *Proxy) SetCachingDisabled(disabled bool) {
	p.cachingDisabled.Store(disabled)
}

// IsCachingDisabled reports whether caching is currently bypassed on this proxy instance.
func (p *Proxy) IsCachingDisabled() bool {
	return p.cachingDisabled.Load()
}

// SetIgnoredResponseHeaders updates the proxy-level list of response headers ignored during response hashing.
func (p *Proxy) SetIgnoredResponseHeaders(headers []string) {
	normalized := keys.NormalizeHeaderList(headers)
	p.ignoredMu.Lock()
	p.ignoredResponseHeaders = normalized
	p.ignoredMu.Unlock()
}

// IgnoredResponseHeaders returns a copy of the proxy-level ignored response headers.
func (p *Proxy) IgnoredResponseHeaders() []string {
	p.ignoredMu.RLock()
	defer p.ignoredMu.RUnlock()
	if len(p.ignoredResponseHeaders) == 0 {
		return nil
	}
	return append([]string(nil), p.ignoredResponseHeaders...)
}

func (p *Proxy) effectiveIgnoredResponseHeaders(serviceID, method, path string, rule *schemas.CacheRule) []string {
	proxyHeaders := p.IgnoredResponseHeaders()
	var epHeaders []string
	if p.matcher != nil {
		epHeaders = p.matcher.MatchEndpointIgnoredHeaders(serviceID, method, path)
	}
	var ruleHeaders []string
	if rule != nil {
		ruleHeaders = rule.IgnoredResponseHeaders
	}
	return keys.MergeHeaderLists(proxyHeaders, epHeaders, ruleHeaders)
}

func NewProxy(opts Options) *Proxy {
	cli := opts.HTTPClient
	if cli == nil {
		cli = &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        256,
				MaxIdleConnsPerHost: 128,
				IdleConnTimeout:     90 * time.Second,
			},
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = 5 * 1024 * 1024
	}
	rf := opts.RandFloat64
	if rf == nil {
		rf = rand.Float64
	}
	nf := opts.NowFn
	if nf == nil {
		nf = time.Now
	}
	return &Proxy{
		proxyID:                opts.ProxyID,
		router:                 opts.Router,
		cache:                  opts.Cache,
		matcher:                opts.Matcher,
		dispatcher:             opts.Dispatcher,
		tracker:                opts.Tracker,
		authSalt:               opts.AuthSalt,
		sensitiveFields:        opts.SensitiveFields,
		ignoredResponseHeaders: keys.NormalizeHeaderList(opts.IgnoredResponseHeaders),
		maxBodyBytes:           maxBody,
		client:                 cli,
		randFloat64:            rf,
		nowFn:                  nf,
	}
}

type upstreamResult struct {
	status       int
	headers      http.Header
	body         []byte
	bodyHash     string // effective response hash (body + non-ignored headers)
	rawBodyHash  string // pure response body SHA-256 hash
	hasSetCookie bool
	cacheControl string
	vary         string
	latencyMS    int64
	duration     time.Duration
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	target, ok := p.router.Resolve(r)
	if !ok {
		http.Error(w, "CaaS: no upstream route matched", http.StatusBadGateway)
		return
	}

	traceID := r.Header.Get("X-Trace-ID")
	if traceID == "" {
		traceID = uuid.NewString()
	}

	var reqBody []byte
	if r.Body != nil {
		reqBody, _ = io.ReadAll(r.Body)
		r.Body.Close()
	}

	// Prevent loops and double-counting for internal refresh/canary requests.
	if r.Header.Get(schemas.InternalHeader) != "" {
		p.handlePassthrough(w, r, target, reqBody, traceID, "internal", "bypass", "internal", start)
		return
	}

	// Operator-controlled per-proxy bypass mode: forward directly to upstream without cache reads/writes.
	if p.IsCachingDisabled() {
		p.handlePassthrough(w, r, target, reqBody, traceID, "bypass", "proxy-bypass", "proxy-bypass", start)
		return
	}

	matchRes := p.matcher.Match(target.ServiceID, r.Method, target.ForwardPath)

	// Exclusions always bypass cache (and do not trigger cache writes).
	if matchRes.Excluded {
		p.handlePassthrough(w, r, target, reqBody, traceID, "excluded", "excluded", "excluded", start)
		return
	}

	// Request explicitly forbids caching.
	if hasCacheDirective(strings.Join(r.Header.Values("Cache-Control"), ", "), "no-store") {
		p.handlePassthrough(w, r, target, reqBody, traceID, "bypass", "bypass", "no-store", start)
		return
	}

	if !matchRes.Matched {
		p.handlePassthrough(w, r, target, reqBody, traceID, "listen", "bypass", "unmatched", start)
		return
	}

	rule := matchRes.Rule
	routeLabel := rule.RouteTemplate
	if routeLabel == "" {
		routeLabel = rule.PathPattern
	}

	cacheKey := keys.GenerateCacheKeyWithBody(
		target.ServiceID,
		rule.Version,
		rule.PurgeEpoch,
		r.Method,
		target.ForwardPath,
		r.URL.Query(),
		flattenHeaders(r.Header),
		rule.CacheKeyHeaders,
		reqBody,
		rule.ShouldIncludeRequestBody(),
		rule.CacheKeyBodyFields,
	)

	switch rule.Phase {
	case schemas.PhaseShadow:
		p.handleShadow(w, r, target, rule, routeLabel, cacheKey, reqBody, traceID, start)
	case schemas.PhaseLive:
		p.handleLive(w, r, target, rule, routeLabel, cacheKey, reqBody, traceID, start)
	default:
		p.handlePassthrough(w, r, target, reqBody, traceID, "listen", "bypass", routeLabel, start)
	}
}

func (p *Proxy) handlePassthrough(
	w http.ResponseWriter,
	r *http.Request,
	target router.ResolvedTarget,
	reqBody []byte,
	traceID, phase, result, routeLabel string,
	start time.Time,
) {
	ignoredHeaders := p.effectiveIgnoredResponseHeaders(target.ServiceID, r.Method, target.ForwardPath, nil)
	upRes, err := p.callUpstream(r.Context(), r, target, reqBody, "", ignoredHeaders)
	if err != nil {
		http.Error(w, fmt.Sprintf("upstream error: %v", err), http.StatusBadGateway)
		p.recordRequestMetrics(target.ServiceID, r.Method, routeLabel, phase, "error", start, 0)
		return
	}

	overheadMS := computeProxyOverheadMS(time.Since(start), upRes.duration)
	writeUpstreamResponse(w, upRes, strings.ToUpper(result), overheadMS)
	p.recordRequestMetrics(target.ServiceID, r.Method, routeLabel, phase, result, start, upRes.duration)

	if phase != "excluded" {
		p.emitEvent(target, r, reqBody, upRes, traceID, overheadMS)
	}
}

func (p *Proxy) handleShadow(
	w http.ResponseWriter,
	r *http.Request,
	target router.ResolvedTarget,
	rule schemas.CacheRule,
	routeLabel, cacheKey string,
	reqBody []byte,
	traceID string,
	start time.Time,
) {
	cached, _, state := p.cache.Get(r.Context(), cacheKey)

	ignoredHeaders := p.effectiveIgnoredResponseHeaders(target.ServiceID, r.Method, target.ForwardPath, &rule)
	upRes, err := p.callUpstream(r.Context(), r, target, reqBody, "", ignoredHeaders)
	if err != nil {
		http.Error(w, fmt.Sprintf("upstream error: %v", err), http.StatusBadGateway)
		p.recordRequestMetrics(target.ServiceID, r.Method, routeLabel, schemas.PhaseShadow, "error", start, 0)
		return
	}

	overheadMS := computeProxyOverheadMS(time.Since(start), upRes.duration)
	writeUpstreamResponse(w, upRes, "SHADOW", overheadMS)

	if state == cache.StateHit && cached != nil {
		matched := cached.BodyHash == upRes.bodyHash && cached.Status == upRes.status
		outcome := "mismatch"
		if matched {
			outcome = "match"
		}
		metrics.ShadowComparisonsTotal.WithLabelValues(target.ServiceID, r.Method, routeLabel, outcome).Inc()
		if p.tracker != nil {
			p.tracker.RecordShadow(rule, matched)
		}
		// Refresh shadow cache entry on mismatch so shadow tracks latest state cleanly.
		if !matched && p.isResponseCacheable(upRes) {
			p.storeCacheEntry(cacheKey, rule, upRes)
		}
	} else if p.isResponseCacheable(upRes) {
		p.storeCacheEntry(cacheKey, rule, upRes)
	}

	p.recordRequestMetrics(target.ServiceID, r.Method, routeLabel, schemas.PhaseShadow, "bypass", start, upRes.duration)
	p.emitEvent(target, r, reqBody, upRes, traceID, overheadMS)
}

func (p *Proxy) handleLive(
	w http.ResponseWriter,
	r *http.Request,
	target router.ResolvedTarget,
	rule schemas.CacheRule,
	routeLabel, cacheKey string,
	reqBody []byte,
	traceID string,
	start time.Time,
) {
	cached, layer, state := p.cache.Get(r.Context(), cacheKey)
	if state == cache.StateHit && cached != nil {
		result := "hit_" + layer
		hitOverheadMS := durationMS(time.Since(start))
		writeCachedResponse(w, cached, "HIT-"+strings.ToUpper(layer), hitOverheadMS)
		elapsed := time.Since(start).Milliseconds()
		p.recordRequestMetrics(target.ServiceID, r.Method, routeLabel, schemas.PhaseLive, result, start, 0)
		if p.tracker != nil {
			p.tracker.RecordLiveOutcome(rule, result, elapsed, int64(len(cached.Body)))
		}

		// Proactive Background Refresh (SWR)
		if rule.EnableBackgroundRefresh {
			refreshAfter := time.Duration(rule.RefreshIntervalSeconds) * time.Second
			if refreshAfter <= 0 {
				refreshAfter = time.Duration(float64(rule.TTLSeconds) * 0.8 * float64(time.Second))
			}
			if refreshAfter > 0 && p.nowFn().Sub(cached.CreatedAt) >= refreshAfter {
				if _, already := p.ongoingRefreshes.LoadOrStore(cacheKey, true); !already {
					clonedReq := cloneRequestForBackground(r)
					bodyCopy := append([]byte(nil), reqBody...)
					go func() {
						defer p.ongoingRefreshes.Delete(cacheKey)
						p.runBackgroundRefresh(clonedReq, target, rule, routeLabel, cacheKey, bodyCopy, cached.BodyHash)
					}()
				}
			}
		}

		// Low-rate async canary verification for Live Drift Circuit Breaker
		if rule.CanarySampleRate > 0 && p.randFloat64() < rule.CanarySampleRate {
			clonedReq := cloneRequestForBackground(r)
			bodyCopy := append([]byte(nil), reqBody...)
			expectedHash := cached.BodyHash
			expectedStatus := cached.Status
			go p.runCanaryCheck(clonedReq, target, rule, routeLabel, expectedHash, expectedStatus, bodyCopy)
		}
		return
	}

	// Cache miss (or stale entry available for stale-if-error fallback).
	// Coalesce concurrent identical misses via singleflight using a detached upstream context
	// so one caller disconnecting does not abort other coalesced callers.
	rCopy := cloneRequestForBackground(r)
	bodyCopy := append([]byte(nil), reqBody...)
	ch := p.sfGroup.DoChan(cacheKey, func() (any, error) {
		timeout := p.client.Timeout
		if timeout <= 0 {
			timeout = 30 * time.Second
		}
		upCtx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		ignoredHeaders := p.effectiveIgnoredResponseHeaders(target.ServiceID, rCopy.Method, target.ForwardPath, &rule)
		upRes, err := p.callUpstream(upCtx, rCopy, target, bodyCopy, "", ignoredHeaders)
		if err != nil {
			return nil, err
		}
		if p.isResponseCacheable(upRes) {
			p.storeCacheEntry(cacheKey, rule, upRes)
		}
		return upRes, nil
	})

	var (
		v   any
		err error
	)
	select {
	case <-r.Context().Done():
		err = r.Context().Err()
	case res := <-ch:
		v, err = res.Val, res.Err
	}

	if err != nil {
		if r.Context().Err() != context.Canceled && state == cache.StateStale && cached != nil && rule.StaleIfErrorSeconds > 0 {
			writeCachedResponse(w, cached, "STALE", durationMS(time.Since(start)))
			elapsed := time.Since(start).Milliseconds()
			p.recordRequestMetrics(target.ServiceID, r.Method, routeLabel, schemas.PhaseLive, "stale", start, 0)
			if p.tracker != nil {
				p.tracker.RecordLiveOutcome(rule, "stale", elapsed, int64(len(cached.Body)))
			}
			return
		}
		http.Error(w, fmt.Sprintf("upstream error: %v", err), http.StatusBadGateway)
		p.recordRequestMetrics(target.ServiceID, r.Method, routeLabel, schemas.PhaseLive, "error", start, 0)
		return
	}

	upRes := v.(*upstreamResult)

	// Serve stale on upstream 5xx when stale-if-error is configured.
	if upRes.status >= 500 && state == cache.StateStale && cached != nil && rule.StaleIfErrorSeconds > 0 {
		writeCachedResponse(w, cached, "STALE", computeProxyOverheadMS(time.Since(start), upRes.duration))
		elapsed := time.Since(start).Milliseconds()
		p.recordRequestMetrics(target.ServiceID, r.Method, routeLabel, schemas.PhaseLive, "stale", start, upRes.duration)
		if p.tracker != nil {
			p.tracker.RecordLiveOutcome(rule, "stale", elapsed, int64(len(cached.Body)))
		}
		return
	}

	overheadMS := computeProxyOverheadMS(time.Since(start), upRes.duration)
	writeUpstreamResponse(w, upRes, "MISS", overheadMS)

	elapsed := time.Since(start).Milliseconds()
	p.recordRequestMetrics(target.ServiceID, r.Method, routeLabel, schemas.PhaseLive, "miss", start, upRes.duration)
	if p.tracker != nil {
		p.tracker.RecordLiveOutcome(rule, "miss", elapsed, 0)
	}
	p.emitEvent(target, r, reqBody, upRes, traceID, overheadMS)
}

func (p *Proxy) runBackgroundRefresh(
	req *http.Request,
	target router.ResolvedTarget,
	rule schemas.CacheRule,
	routeLabel, cacheKey string,
	reqBody []byte,
	prevHash string,
) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ignoredHeaders := p.effectiveIgnoredResponseHeaders(target.ServiceID, req.Method, target.ForwardPath, &rule)
	upRes, err := p.callUpstream(ctx, req, target, reqBody, schemas.InternalHeaderRefresh, ignoredHeaders)
	if err != nil {
		log.Printf("[REFRESH] background refresh failed for %s: %v", routeLabel, err)
		return
	}
	if p.isResponseCacheable(upRes) {
		p.storeCacheEntry(cacheKey, rule, upRes)
		// If response already changed before refresh interval, track as canary drift signal.
		if prevHash != "" && upRes.bodyHash != prevHash {
			metrics.CanaryComparisonsTotal.WithLabelValues(target.ServiceID, req.Method, routeLabel, "mismatch").Inc()
			if p.tracker != nil {
				p.tracker.RecordCanary(rule, "mismatch")
			}
		}
	}
}

func (p *Proxy) runCanaryCheck(
	req *http.Request,
	target router.ResolvedTarget,
	rule schemas.CacheRule,
	routeLabel, expectedHash string,
	expectedStatus int,
	reqBody []byte,
) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ignoredHeaders := p.effectiveIgnoredResponseHeaders(target.ServiceID, req.Method, target.ForwardPath, &rule)
	upRes, err := p.callUpstream(ctx, req, target, reqBody, schemas.InternalHeaderCanary, ignoredHeaders)
	if err != nil || upRes.status >= 500 {
		metrics.CanaryComparisonsTotal.WithLabelValues(target.ServiceID, req.Method, routeLabel, "error").Inc()
		if p.tracker != nil {
			p.tracker.RecordCanary(rule, "error")
		}
		return
	}

	outcome := "mismatch"
	if upRes.bodyHash == expectedHash && upRes.status == expectedStatus {
		outcome = "match"
	}
	metrics.CanaryComparisonsTotal.WithLabelValues(target.ServiceID, req.Method, routeLabel, outcome).Inc()
	if p.tracker != nil {
		p.tracker.RecordCanary(rule, outcome)
	}
}

func (p *Proxy) callUpstream(
	ctx context.Context,
	origReq *http.Request,
	target router.ResolvedTarget,
	reqBody []byte,
	internalTag string,
	ignoredResponseHeaders []string,
) (*upstreamResult, error) {
	forwardPath := target.ForwardPath
	if target.Target.Path != "" && target.Target.Path != "/" {
		forwardPath = strings.TrimRight(target.Target.Path, "/") + forwardPath
	}
	u := &url.URL{
		Scheme:   target.Target.Scheme,
		Host:     target.Target.Host,
		Path:     forwardPath,
		RawQuery: origReq.URL.RawQuery,
	}

	var bodyReader io.Reader
	if len(reqBody) > 0 {
		bodyReader = bytes.NewReader(reqBody)
	}

	outReq, err := http.NewRequestWithContext(ctx, origReq.Method, u.String(), bodyReader)
	if err != nil {
		return nil, err
	}
	copyHeaders(outReq.Header, origReq.Header)
	outReq.Host = target.Target.Host
	if internalTag != "" {
		outReq.Header.Set(schemas.InternalHeader, internalTag)
	}

	start := time.Now()
	resp, err := p.client.Do(outReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	upDur := time.Since(start)
	latencyMS := upDur.Milliseconds()

	rawBodyHash := keys.HashResponseBody(respBody)
	respHash := keys.HashResponse(respBody, flattenHeaders(resp.Header), ignoredResponseHeaders)
	return &upstreamResult{
		status:       resp.StatusCode,
		headers:      resp.Header.Clone(),
		body:         respBody,
		bodyHash:     respHash,
		rawBodyHash:  rawBodyHash,
		hasSetCookie: len(resp.Header.Values("Set-Cookie")) > 0,
		cacheControl: strings.Join(resp.Header.Values("Cache-Control"), ", "),
		vary:         strings.Join(resp.Header.Values("Vary"), ", "),
		latencyMS:    latencyMS,
		duration:     upDur,
	}, nil
}

func (p *Proxy) isResponseCacheable(res *upstreamResult) bool {
	if res.status != http.StatusOK {
		return false
	}
	if res.hasSetCookie {
		return false
	}
	if hasCacheDirective(res.cacheControl, "private") || hasCacheDirective(res.cacheControl, "no-store") {
		return false
	}
	if len(res.body) > p.maxBodyBytes {
		return false
	}
	return true
}

func (p *Proxy) storeCacheEntry(cacheKey string, rule schemas.CacheRule, res *upstreamResult) {
	now := p.nowFn()
	ttl := time.Duration(rule.TTLSeconds) * time.Second
	if ttl <= 0 {
		return
	}
	var staleUntil time.Time
	if rule.StaleIfErrorSeconds > 0 {
		staleUntil = now.Add(ttl + time.Duration(rule.StaleIfErrorSeconds)*time.Second)
	}

	bodyCopy := make([]byte, len(res.body))
	copy(bodyCopy, res.body)

	entry := cache.CachedResponse{
		Status:     res.status,
		Headers:    flattenHeaders(res.headers),
		Body:       bodyCopy,
		BodyHash:   res.bodyHash,
		CreatedAt:  now,
		ExpiresAt:  now.Add(ttl),
		StaleUntil: staleUntil,
		TTLSeconds: rule.TTLSeconds,
	}

	bgCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	p.cache.Set(bgCtx, cacheKey, entry)
	cancel()

	metrics.CacheBytes.WithLabelValues("l1").Set(float64(p.cache.CurrentBytes()))
}

func (p *Proxy) emitEvent(
	target router.ResolvedTarget,
	r *http.Request,
	reqBody []byte,
	upRes *upstreamResult,
	traceID string,
	proxyOverheadMS float64,
) {
	if p.dispatcher == nil {
		return
	}
	if r.Header.Get(schemas.InternalHeader) != "" {
		return
	}

	authFP, hasAuth := privacy.AuthFingerprint(p.authSalt, r.Header)
	maskedBody := ""
	reqBodyHash := ""
	if len(reqBody) > 0 {
		reqBodyHash = keys.HashRequestBody(reqBody, nil)
		if m := privacy.MaskSensitiveJSON(reqBody, p.sensitiveFields); len(m) > 0 {
			maskedBody = string(m)
		}
	}

	p.dispatcher.Enqueue(schemas.TrafficEvent{
		ServiceID:        target.ServiceID,
		ProxyID:          p.proxyID,
		Timestamp:        time.Now().UTC(),
		TraceID:          traceID,
		Method:           r.Method,
		Path:             target.ForwardPath,
		Query:            r.URL.RawQuery,
		AuthFingerprint:  authFP,
		HasAuthHeader:    hasAuth,
		RequestHeaders:   privacy.SanitizeHeaders(r.Header),
		RequestBody:      maskedBody,
		RequestBodyHash:  reqBodyHash,
		ResponseStatus:   upRes.status,
		ResponseHash:     upRes.bodyHash,
		ResponseBodyHash: upRes.rawBodyHash,
		ResponseHeaders:  privacy.SanitizeHeaders(upRes.headers),
		ResponseSize:     len(upRes.body),
		ResponseCacheCtl: upRes.cacheControl,
		ResponseVary:     upRes.vary,
		HasSetCookie:     upRes.hasSetCookie,
		LatencyMS:        upRes.latencyMS,
		ProxyOverheadMS:  proxyOverheadMS,
	})
}

func (p *Proxy) recordRequestMetrics(serviceID, method, route, phase, result string, start time.Time, upstreamDur time.Duration) {
	totalDur := time.Since(start)
	metrics.RequestsTotal.WithLabelValues(serviceID, method, route, phase, result).Inc()
	metrics.RequestDurationMS.WithLabelValues(serviceID, method, route, phase, result).Observe(durationMS(totalDur))
	if upstreamDur > 0 {
		metrics.UpstreamDurationMS.WithLabelValues(serviceID, method, route, phase, result).Observe(durationMS(upstreamDur))
	}
	metrics.ProxyOverheadMS.WithLabelValues(serviceID, method, route, phase, result).Observe(computeProxyOverheadMS(totalDur, upstreamDur))
}

func durationMS(d time.Duration) float64 {
	if d <= 0 {
		return 0
	}
	return float64(d.Microseconds()) / 1000.0
}

func computeProxyOverheadMS(totalDur, upstreamDur time.Duration) float64 {
	overhead := totalDur - upstreamDur
	if overhead <= 0 {
		return 0
	}
	return float64(overhead.Microseconds()) / 1000.0
}

func writeUpstreamResponse(w http.ResponseWriter, res *upstreamResult, cacheHeader string, overheadMS float64) {
	copyHeaders(w.Header(), res.headers)
	w.Header().Del("Content-Length")
	if cacheHeader != "" {
		w.Header().Set("X-CaaS-Cache", cacheHeader)
	}
	upstreamMS := durationMS(res.duration)
	w.Header().Set("X-CaaS-Upstream-Ms", fmt.Sprintf("%.2f", upstreamMS))
	w.Header().Set("X-CaaS-Proxy-Overhead-Ms", fmt.Sprintf("%.2f", overheadMS))
	w.Header().Add("Server-Timing", fmt.Sprintf("upstream;dur=%.2f, proxy;dur=%.2f", upstreamMS, overheadMS))
	w.WriteHeader(res.status)
	_, _ = w.Write(res.body)
}

func writeCachedResponse(w http.ResponseWriter, entry *cache.CachedResponse, cacheHeader string, overheadMS float64) {
	for k, v := range entry.Headers {
		if strings.EqualFold(k, "Content-Length") || strings.EqualFold(k, "Transfer-Encoding") {
			continue
		}
		w.Header().Set(k, v)
	}
	w.Header().Set("X-CaaS-Cache", cacheHeader)
	w.Header().Set("X-CaaS-Proxy-Overhead-Ms", fmt.Sprintf("%.2f", overheadMS))
	w.Header().Add("Server-Timing", fmt.Sprintf("proxy;dur=%.2f", overheadMS))
	w.WriteHeader(entry.Status)
	_, _ = w.Write(entry.Body)
}

func cloneRequestForBackground(r *http.Request) *http.Request {
	cloned := r.Clone(context.Background())
	cloned.Body = nil
	return cloned
}

func copyHeaders(dst, src http.Header) {
	for k, vals := range src {
		if isHopByHop(k) {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func flattenHeaders(h http.Header) map[string]string {
	m := make(map[string]string, len(h))
	for k, vals := range h {
		if len(vals) > 0 && !isHopByHop(k) {
			m[k] = strings.Join(vals, ", ")
		}
	}
	return m
}

func isHopByHop(k string) bool {
	switch strings.ToLower(k) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "te", "trailers", "transfer-encoding", "upgrade":
		return true
	default:
		return false
	}
}

func hasCacheDirective(headerVal, directive string) bool {
	if headerVal == "" {
		return false
	}
	lower := strings.ToLower(headerVal)
	for _, part := range strings.Split(lower, ",") {
		part = strings.TrimSpace(part)
		if part == directive || strings.HasPrefix(part, directive+"=") {
			return true
		}
	}
	return false
}
