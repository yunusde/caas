package analyzer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"caas-cp/config"
	"caas-cp/metrics"
	"caas-cp/store"
	"caas-shared/keys"
	"caas-shared/normalize"
	"caas-shared/schemas"
)

var ttlBuckets = []int{5, 10, 15, 30, 60, 120, 300, 600, 1800, 3600}

const (
	maxLatencySamples   = 500
	maxClosedDurations  = 500
	maxStabilitySamples = 200
	maxSamplePaths      = 10
	maxAuthPerKey       = 64
	maxTrackedHeaders   = 32
	maxHeaderBaseKeys   = 32
	maxHeaderDistinct   = 24
	authShortWindow     = 15 * time.Second
	authFallbackWindow  = 60 * time.Second
)

// AutoShadowHook is invoked when analyzer.auto_shadow is enabled and a new suggestion is created.
type AutoShadowHook func(ctx context.Context, suggestion schemas.Suggestion)

// Analyzer ingests TrafficEvents, normalizes routes, tracks concrete-key hash stability,
// classifies auth safety, simulates TTL impact, and persists EndpointProfiles + Suggestions.
type Analyzer struct {
	cfg          config.AnalyzerConfig
	repo         store.Repository
	normalizer   *normalize.Normalizer
	onAutoShadow AutoShadowHook

	mu        sync.RWMutex
	endpoints map[string]*endpointState // endpointID -> state
}

type authObs struct {
	hash string
	ts   time.Time
}

type keyStabilityState struct {
	lastHash            string
	runStart            time.Time
	runLast             time.Time
	runCount            int
	lastCheckpointCount int
	authHashes          map[string]authObs
}

type compactEvent struct {
	timestamp       time.Time
	path            string
	query           string
	rawBody         []byte
	bodyHash        string
	candHeaders     map[string]string
	concreteKey     string
	responseHash    string
	latencyMS       int64
	statusCode      int
	responseSize    int
	authFingerprint string
	hasAuth         bool
	cacheControl    string
	hasSetCookie    bool
	hashChanged     bool
}

type headerVarianceTracker struct {
	canonicalName   string
	highCardinality bool
	byBaseKey       map[string]map[string]string // baseKey -> headerVal -> lastResponseHash
	sameValMatches  int64
	sameValTotal    int64
	diffValMismatch int64
	diffValTotal    int64
}

type lastBodyHeaders struct {
	bodyHash string
	headers  map[string]string
}

type respHeaderStat struct {
	canonicalName       string
	observations        int64
	lastValue           string
	overallChanges      int64
	sameBodyComparisons int64
	sameBodyChanges     int64
	distinctValues      map[string]struct{}
}

type endpointState struct {
	id            string
	serviceID     string
	method        string
	routeTemplate string

	firstSeen time.Time
	lastSeen  time.Time

	totalRequests        int64
	cacheableStatusCount int64
	errorCount           int64
	totalResponseBytes   int64
	hashChangesObserved  int64
	statusCounts         map[int]int64
	proxyIDsSet          map[string]struct{}

	latencies       []int64
	proxyOverheads  []float64
	samplePathsSet  map[string]struct{}
	samplePaths     []string
	concreteKeys    map[string]*keyStabilityState
	closedDurations []float64
	stabilityRing   []schemas.StabilitySample
	eventRing       []compactEvent

	// Auth safety tracking
	sawExplicitNoCache   bool
	sawAuth              bool
	distinctAuth         map[string]struct{}
	maxDistinctAuthOnKey int
	authCrossPairs       int64
	authCrossMatches     int64
	authCrossMismatches  int64

	// Request body & header variance detection
	hasRequestBody         bool
	explicitVaryHeaders    map[string]string // lower -> canonical header name
	headerStats            map[string]*headerVarianceTracker
	detectedVaryHeaders    []string
	allBodyFields          map[string]struct{}
	bodyRespFields         map[string]map[string]string // responseHash -> fieldPath -> firstSeenVal
	nonEffectiveBodyFields map[string]int               // fieldPath -> count of same-response diffs
	detectedBodyFields     []string

	// Volatile response header detection (headers changing across identical response bodies)
	lastRespByConcreteKey   map[string]lastBodyHeaders // concreteKey -> last (bodyHash, headers)
	respHeaderCanonicalName map[string]string          // lowerHeader -> canonical name
	respHeaderStats         map[string]*respHeaderStat // lowerHeader -> aggregated stats
	volatileRespHeaders     map[string]int             // lowerHeader -> diff count on same body
	suggestedIgnoredRespHdr []string

	// Auto-shadow dedup
	autoShadowTriggered bool
}

// New creates an Analyzer backed by the given Repository.
func New(cfg config.AnalyzerConfig, repo store.Repository) *Analyzer {
	if cfg.MinRequests <= 0 {
		cfg.MinRequests = 15
	}
	if cfg.MinObservationSeconds <= 0 {
		cfg.MinObservationSeconds = 15
	}
	if cfg.MinDistinctAuth <= 0 {
		cfg.MinDistinctAuth = 2
	}
	if cfg.SafetyFactor <= 0 || cfg.SafetyFactor > 1 {
		cfg.SafetyFactor = 0.7
	}
	if cfg.CardinalityThreshold <= 0 {
		cfg.CardinalityThreshold = 25
	}
	if cfg.CheckpointIntervalSeconds <= 0 {
		cfg.CheckpointIntervalSeconds = 10
	}
	if cfg.EventRingSize <= 0 {
		cfg.EventRingSize = 500
	}
	if cfg.MaxConcreteKeys <= 0 {
		cfg.MaxConcreteKeys = 5000
	}

	return &Analyzer{
		cfg:        cfg,
		repo:       repo,
		normalizer: normalize.NewNormalizer(cfg.CardinalityThreshold),
		endpoints:  make(map[string]*endpointState),
	}
}

// SetAutoShadowHook registers a callback invoked when a newly generated suggestion should auto-enter shadow mode.
func (a *Analyzer) SetAutoShadowHook(hook AutoShadowHook) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onAutoShadow = hook
}

// RegisterRouteOverride registers an explicit route template override for a service.
func (a *Analyzer) RegisterRouteOverride(serviceID, template string) {
	a.normalizer.RegisterOverride(serviceID, template)
}

// StartCheckpointLoop periodically checkpoints long-lived unchanged concrete keys and re-evaluates endpoints.
func (a *Analyzer) StartCheckpointLoop(ctx context.Context) {
	interval := time.Duration(a.cfg.CheckpointIntervalSeconds) * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := a.Checkpoint(ctx); err != nil && ctx.Err() == nil {
				log.Printf("[ANALYZER] checkpoint error: %v", err)
			}
		}
	}
}

// IngestBatch processes a batch of TrafficEvents, updates streaming statistics, and persists updated profiles & suggestions.
func (a *Analyzer) IngestBatch(ctx context.Context, events []schemas.TrafficEvent, source string) (int, error) {
	if len(events) == 0 {
		return 0, nil
	}
	if source == "" {
		source = "http"
	}

	touched := make(map[string]struct{}, len(events))

	a.mu.Lock()
	for _, ev := range events {
		epID := a.processEventLocked(ev)
		if epID != "" {
			touched[epID] = struct{}{}
		}
	}
	totalEndpoints := len(a.endpoints)
	a.mu.Unlock()

	metrics.EventsIngestedTotal.WithLabelValues(source).Add(float64(len(events)))
	metrics.DiscoveredEndpoints.Set(float64(totalEndpoints))

	for epID := range touched {
		if err := a.evaluateAndPersist(ctx, epID); err != nil {
			return len(events), err
		}
	}

	return len(events), nil
}

// Checkpoint records right-censored stability samples for long-lived unchanged keys and re-evaluates all endpoints.
func (a *Analyzer) Checkpoint(ctx context.Context) error {
	a.mu.Lock()
	ids := make([]string, 0, len(a.endpoints))
	for id, ep := range a.endpoints {
		ids = append(ids, id)
		for ck, ks := range ep.concreteKeys {
			if ks.runCount >= 2 && ks.runCount != ks.lastCheckpointCount {
				dur := ks.runLast.Sub(ks.runStart).Seconds()
				if dur >= 1.0 {
					ks.lastCheckpointCount = ks.runCount
					ep.appendStabilitySample(schemas.StabilitySample{
						ConcreteKey:   ck,
						StableSeconds: round2(dur),
						HitCount:      ks.runCount,
						HashChanged:   false,
						ObservedAt:    ks.runLast,
					})
				}
			}
		}
	}
	a.mu.Unlock()

	for _, id := range ids {
		if err := a.evaluateAndPersist(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// StabilitySamples returns the recorded stability history (including ongoing unchanged runs) for an endpoint.
func (a *Analyzer) StabilitySamples(endpointID string) []schemas.StabilitySample {
	a.mu.RLock()
	defer a.mu.RUnlock()

	ep, ok := a.endpoints[endpointID]
	if !ok {
		return []schemas.StabilitySample{}
	}

	out := make([]schemas.StabilitySample, 0, len(ep.stabilityRing)+8)
	out = append(out, ep.stabilityRing...)

	// Include current ongoing runs that haven't been checkpointed yet so detail inspection is always fresh.
	for ck, ks := range ep.concreteKeys {
		if ks.runCount >= 2 && ks.runCount != ks.lastCheckpointCount {
			dur := ks.runLast.Sub(ks.runStart).Seconds()
			if dur >= 1.0 {
				out = append(out, schemas.StabilitySample{
					ConcreteKey:   ck,
					StableSeconds: round2(dur),
					HitCount:      ks.runCount,
					HashChanged:   false,
					ObservedAt:    ks.runLast,
				})
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].ObservedAt.Before(out[j].ObservedAt)
	})
	if len(out) > maxStabilitySamples {
		out = out[len(out)-maxStabilitySamples:]
	}
	return out
}

// EndpointDiagnostics bundles deep live telemetry for an endpoint detail view.
type EndpointDiagnostics struct {
	StatusCodeCounts        map[string]int64
	AuthDiagnostics         *schemas.AuthDiagnostics
	TTLSimulations          []schemas.TTLSimulationPoint
	ConcreteKeys            []schemas.ConcreteKeySummary
	RecentEvents            []schemas.ObservedEventSample
	ObservedResponseHeaders []schemas.ObservedResponseHeader
}

// DetailDiagnostics returns rich per-endpoint diagnostics (status distribution, auth proof,
// TTL tradeoff simulations, concrete key breakdown, and recent observed requests).
func (a *Analyzer) DetailDiagnostics(endpointID string) EndpointDiagnostics {
	a.mu.RLock()
	defer a.mu.RUnlock()

	ep, ok := a.endpoints[endpointID]
	if !ok {
		return EndpointDiagnostics{}
	}

	statusMap := make(map[string]int64, len(ep.statusCounts))
	for code, count := range ep.statusCounts {
		statusMap[fmt.Sprintf("%d", code)] = count
	}

	agreement := 0.0
	if ep.authCrossPairs > 0 {
		agreement = round4(float64(ep.authCrossMatches) / float64(ep.authCrossPairs))
	}
	authDiag := &schemas.AuthDiagnostics{
		SawAuth:              ep.sawAuth,
		SawExplicitNoCache:   ep.sawExplicitNoCache,
		DistinctAuthUsers:    len(ep.distinctAuth),
		MaxDistinctAuthOnKey: ep.maxDistinctAuthOnKey,
		CrossUserPairs:       ep.authCrossPairs,
		CrossUserMatches:     ep.authCrossMatches,
		CrossUserMismatches:  ep.authCrossMismatches,
		AgreementRate:        agreement,
	}

	// Simulate hit rate & staleness across candidate TTL buckets.
	simBuckets := []int{5, 10, 15, 30, 60, 120, 300}
	ttlSims := make([]schemas.TTLSimulationPoint, 0, len(simBuckets))
	if len(ep.eventRing) > 0 {
		for _, ttl := range simBuckets {
			sim := simulateTTL(ep.eventRing, ttl)
			ttlSims = append(ttlSims, schemas.TTLSimulationPoint{
				TTLSeconds:       ttl,
				HitRate:          round4(sim.hitRate),
				StalenessRate:    round4(sim.stalenessRate),
				LoadReductionPct: round2(sim.loadReductionPct),
				LatencySavedMS:   round2(sim.latencySavedMS),
			})
		}
	}

	// Concrete keys breakdown (top 25 by hits, then recency).
	keysList := make([]schemas.ConcreteKeySummary, 0, len(ep.concreteKeys))
	for ck, ks := range ep.concreteKeys {
		dur := math.Max(0, ks.runLast.Sub(ks.runStart).Seconds())
		keysList = append(keysList, schemas.ConcreteKeySummary{
			ConcreteKey:          ck,
			CurrentHash:          ks.lastHash,
			CurrentRunHits:       ks.runCount,
			CurrentStableSeconds: round2(dur),
			DistinctAuthCount:    len(ks.authHashes),
			FirstSeen:            ks.runStart,
			LastSeen:             ks.runLast,
		})
	}
	sort.Slice(keysList, func(i, j int) bool {
		if keysList[i].CurrentRunHits != keysList[j].CurrentRunHits {
			return keysList[i].CurrentRunHits > keysList[j].CurrentRunHits
		}
		return keysList[i].LastSeen.After(keysList[j].LastSeen)
	})
	if len(keysList) > 25 {
		keysList = keysList[:25]
	}

	// Latest 30 observed events (newest first).
	const maxRecent = 30
	startIdx := 0
	if len(ep.eventRing) > maxRecent {
		startIdx = len(ep.eventRing) - maxRecent
	}
	recent := make([]schemas.ObservedEventSample, 0, len(ep.eventRing)-startIdx)
	for i := len(ep.eventRing) - 1; i >= startIdx; i-- {
		ev := ep.eventRing[i]
		recent = append(recent, schemas.ObservedEventSample{
			Timestamp:       ev.timestamp,
			ConcreteKey:     ev.concreteKey,
			StatusCode:      ev.statusCode,
			LatencyMS:       ev.latencyMS,
			ResponseSize:    ev.responseSize,
			ResponseHash:    ev.responseHash,
			HashChanged:     ev.hashChanged,
			AuthFingerprint: ev.authFingerprint,
			CacheControl:    ev.cacheControl,
			HasSetCookie:    ev.hasSetCookie,
		})
	}

	return EndpointDiagnostics{
		StatusCodeCounts:        statusMap,
		AuthDiagnostics:         authDiag,
		TTLSimulations:          ttlSims,
		ConcreteKeys:            keysList,
		RecentEvents:            recent,
		ObservedResponseHeaders: buildObservedResponseHeadersLocked(ep),
	}
}

// ObservedResponseHeadersForProxy aggregates upstream response header change statistics
// across all endpoints observed through the given proxyID.
func (a *Analyzer) ObservedResponseHeadersForProxy(proxyID string) []schemas.ObservedResponseHeader {
	proxyID = strings.TrimSpace(proxyID)
	if proxyID == "" {
		return nil
	}

	a.mu.RLock()
	defer a.mu.RUnlock()

	type agg struct {
		name                string
		observations        int64
		overallChanges      int64
		sameBodyComparisons int64
		sameBodyChanges     int64
		distinctValues      map[string]struct{}
		sampleValue         string
		suggested           bool
	}

	merged := make(map[string]*agg)
	for _, ep := range a.endpoints {
		if _, ok := ep.proxyIDsSet[proxyID]; !ok {
			continue
		}
		for lower, st := range ep.respHeaderStats {
			entry, exists := merged[lower]
			if !exists {
				entry = &agg{
					name:           st.canonicalName,
					distinctValues: make(map[string]struct{}),
					sampleValue:    st.lastValue,
				}
				merged[lower] = entry
			}
			entry.observations += st.observations
			entry.overallChanges += st.overallChanges
			entry.sameBodyComparisons += st.sameBodyComparisons
			entry.sameBodyChanges += st.sameBodyChanges
			if st.lastValue != "" {
				entry.sampleValue = st.lastValue
			}
			if ep.volatileRespHeaders[lower] >= 1 {
				entry.suggested = true
			}
			for val := range st.distinctValues {
				if len(entry.distinctValues) < 64 {
					entry.distinctValues[val] = struct{}{}
				}
			}
		}
	}

	if len(merged) == 0 {
		return nil
	}

	out := make([]schemas.ObservedResponseHeader, 0, len(merged))
	for _, entry := range merged {
		var overallRate float64
		if entry.observations > 1 {
			overallRate = round4(float64(entry.overallChanges) / float64(entry.observations-1))
		}
		changeRate := overallRate
		if entry.sameBodyComparisons > 0 {
			changeRate = round4(float64(entry.sameBodyChanges) / float64(entry.sameBodyComparisons))
		}
		out = append(out, schemas.ObservedResponseHeader{
			Name:                entry.name,
			Observations:        entry.observations,
			DistinctValues:      len(entry.distinctValues),
			SameBodyComparisons: entry.sameBodyComparisons,
			SameBodyChanges:     entry.sameBodyChanges,
			ChangeRate:          changeRate,
			OverallChangeRate:   overallRate,
			SampleValue:         truncateHeaderSample(entry.sampleValue),
			SuggestedIgnore:     entry.suggested,
		})
	}
	sortObservedResponseHeaders(out)
	return out
}

func (a *Analyzer) processEventLocked(ev schemas.TrafficEvent) string {
	serviceID := strings.TrimSpace(ev.ServiceID)
	if serviceID == "" {
		serviceID = "default"
	}
	method := strings.ToUpper(strings.TrimSpace(ev.Method))
	if method == "" {
		method = "GET"
	}
	path := ev.Path
	if path == "" {
		path = "/"
	}
	ts := ev.Timestamp.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}

	routeTemplate := a.normalizer.Normalize(serviceID, path)
	epID := EndpointID(serviceID, method, routeTemplate)

	ep, ok := a.endpoints[epID]
	if !ok {
		ep = &endpointState{
			id:             epID,
			serviceID:      serviceID,
			method:         method,
			routeTemplate:  routeTemplate,
			firstSeen:      ts,
			lastSeen:       ts,
			statusCounts:           make(map[int]int64),
			proxyIDsSet:            make(map[string]struct{}),
			samplePathsSet:         make(map[string]struct{}),
			concreteKeys:           make(map[string]*keyStabilityState),
			distinctAuth:           make(map[string]struct{}),
			explicitVaryHeaders:    make(map[string]string),
			headerStats:            make(map[string]*headerVarianceTracker),
			allBodyFields:           make(map[string]struct{}),
			bodyRespFields:          make(map[string]map[string]string),
			nonEffectiveBodyFields:  make(map[string]int),
			lastRespByConcreteKey:   make(map[string]lastBodyHeaders),
			respHeaderCanonicalName: make(map[string]string),
			respHeaderStats:         make(map[string]*respHeaderStat),
			volatileRespHeaders:     make(map[string]int),
		}
		a.endpoints[epID] = ep
	}

	if ts.Before(ep.firstSeen) {
		ep.firstSeen = ts
	}
	if pid := strings.TrimSpace(ev.ProxyID); pid != "" {
		ep.proxyIDsSet[pid] = struct{}{}
	}
	if ts.After(ep.lastSeen) {
		ep.lastSeen = ts
	}

	ep.totalRequests++
	ep.totalResponseBytes += int64(ev.ResponseSize)
	if ep.statusCounts == nil {
		ep.statusCounts = make(map[int]int64)
	}
	ep.statusCounts[ev.ResponseStatus]++
	if ev.ResponseStatus >= 200 && ev.ResponseStatus < 300 {
		ep.cacheableStatusCount++
	}
	if ev.ResponseStatus >= 500 || ev.ResponseStatus == 0 {
		ep.errorCount++
	}

	// Track latencies in a bounded ring.
	if len(ep.latencies) < maxLatencySamples {
		ep.latencies = append(ep.latencies, ev.LatencyMS)
	} else {
		ep.latencies[int(ep.totalRequests-1)%maxLatencySamples] = ev.LatencyMS
	}

	// Track proxy layer overhead in a bounded ring when reported.
	if ev.ProxyOverheadMS > 0 {
		if len(ep.proxyOverheads) < maxLatencySamples {
			ep.proxyOverheads = append(ep.proxyOverheads, ev.ProxyOverheadMS)
		} else {
			ep.proxyOverheads[int(ep.totalRequests-1)%maxLatencySamples] = ev.ProxyOverheadMS
		}
	}

	// Track sample concrete paths.
	if len(ep.samplePaths) < maxSamplePaths {
		if _, exists := ep.samplePathsSet[path]; !exists {
			ep.samplePathsSet[path] = struct{}{}
			ep.samplePaths = append(ep.samplePaths, path)
		}
	}

	// Track explicit no-cache signals.
	if ev.HasSetCookie || hasNoCacheDirective(ev.ResponseCacheCtl) {
		ep.sawExplicitNoCache = true
	}

	// Track canonical request body hash & detect non-effective volatile JSON fields.
	var rawBody []byte
	if ev.RequestBody != "" && len(ev.RequestBody) <= 64*1024 {
		rawBody = []byte(ev.RequestBody)
	}
	bodyFieldsChanged := ep.observeBodyFieldVarianceLocked(rawBody, ev.ResponseHash, ev.ResponseStatus)

	var bodyHash string
	if len(rawBody) > 0 && len(ep.detectedBodyFields) > 0 {
		bodyHash = keys.HashRequestBody(rawBody, ep.detectedBodyFields)
	} else {
		bodyHash = strings.TrimSpace(ev.RequestBodyHash)
		if bodyHash == "" && len(rawBody) > 0 {
			bodyHash = keys.HashRequestBody(rawBody, nil)
		}
	}
	if bodyHash != "" {
		ep.hasRequestBody = true
	}

	// Extract non-noisy, non-sensitive candidate request headers for variance detection.
	candHeaders := filterCandidateHeaders(ev.RequestHeaders)

	// Observe upstream Vary header and statistical header->response variance.
	baseKey := keys.GenerateConcreteKeyWithContext(method, path, ev.Query, bodyHash, nil, nil)
	varyChanged := ep.observeHeaderVarianceLocked(ev.ResponseVary, candHeaders, baseKey, ev.ResponseHash, ev.ResponseStatus)
	if bodyFieldsChanged || varyChanged {
		ep.recomputeConcreteKeysFromRingLocked(a.cfg.MaxConcreteKeys)
	}

	concreteKey := keys.GenerateConcreteKeyWithContext(method, path, ev.Query, bodyHash, candHeaders, ep.detectedVaryHeaders)

	// Detect volatile response headers that vary even when the response body is identical.
	ep.observeResponseHeaderVolatilityLocked(concreteKey, ev.ResponseBodyHash, ev.ResponseHeaders, ev.ResponseStatus)

	// Per-concrete-key hash stability tracking.
	hashChanged := ep.recordKeyObservationLocked(concreteKey, ev.ResponseHash, ev.ResponseStatus, ts, a.cfg.MaxConcreteKeys)

	hasAuth := ev.HasAuthHeader || ev.AuthFingerprint != ""

	// Record event for replay simulation & detail inspection.
	ep.appendCompactEvent(compactEvent{
		timestamp:       ts,
		path:            path,
		query:           ev.Query,
		rawBody:         rawBody,
		bodyHash:        bodyHash,
		candHeaders:     candHeaders,
		concreteKey:     concreteKey,
		responseHash:    ev.ResponseHash,
		latencyMS:       ev.LatencyMS,
		statusCode:      ev.ResponseStatus,
		responseSize:    ev.ResponseSize,
		authFingerprint: ev.AuthFingerprint,
		hasAuth:         hasAuth,
		cacheControl:    ev.ResponseCacheCtl,
		hasSetCookie:    ev.HasSetCookie,
		hashChanged:     hashChanged,
	}, a.cfg.EventRingSize)

	ks := ep.concreteKeys[concreteKey]

	// Auth-variance safety tracking.
	if hasAuth {
		ep.recordAuthObservationLocked(ks, ev.AuthFingerprint, ev.ResponseHash, ev.ResponseStatus, ts)
	}

	return epID
}

func (a *Analyzer) evaluateAndPersist(ctx context.Context, epID string) error {
	a.mu.Lock()
	ep, ok := a.endpoints[epID]
	if !ok {
		a.mu.Unlock()
		return nil
	}
	profile, suggestion, triggerAutoShadow := a.buildProfileAndSuggestionLocked(ep)
	hook := a.onAutoShadow
	a.mu.Unlock()

	if err := a.repo.UpsertEndpoint(ctx, profile); err != nil {
		return fmt.Errorf("upsert endpoint %s: %w", epID, err)
	}

	// Keep hidden endpoints in proxy-only mode: do not generate suggestions or trigger auto-shadow.
	if stored, err := a.repo.GetEndpoint(ctx, epID); err == nil && stored != nil && stored.Hidden {
		return nil
	}

	if suggestion != nil {
		if err := a.repo.UpsertSuggestion(ctx, *suggestion); err != nil {
			return fmt.Errorf("upsert suggestion %s: %w", suggestion.ID, err)
		}
		if triggerAutoShadow && hook != nil {
			hook(ctx, *suggestion)
		}
	}

	return nil
}

func (a *Analyzer) buildProfileAndSuggestionLocked(ep *endpointState) (schemas.EndpointProfile, *schemas.Suggestion, bool) {
	obsSpanSec := math.Max(0, ep.lastSeen.Sub(ep.firstSeen).Seconds())
	var rpm float64
	if obsSpanSec > 0 {
		rpm = float64(ep.totalRequests) / (obsSpanSec / 60.0)
	} else {
		rpm = float64(ep.totalRequests)
	}

	var cacheableRatio, errorRate float64
	var avgBytes int64
	if ep.totalRequests > 0 {
		cacheableRatio = float64(ep.cacheableStatusCount) / float64(ep.totalRequests)
		errorRate = float64(ep.errorCount) / float64(ep.totalRequests)
		avgBytes = ep.totalResponseBytes / ep.totalRequests
	}

	latP50, latP95 := latencyPercentiles(ep.latencies)
	overheadP50, overheadP95 := floatPercentiles(ep.proxyOverheads)
	stabP10, stabP50, stabP90, hasClosed := computeStabilityQuantiles(ep)
	authSafety, authNote, authBlockReason := classifyAuthSafety(ep, a.cfg.MinDistinctAuth)

	samplePaths := make([]string, len(ep.samplePaths))
	copy(samplePaths, ep.samplePaths)
	detectedVary := make([]string, len(ep.detectedVaryHeaders))
	copy(detectedVary, ep.detectedVaryHeaders)
	suggestedIgnored := make([]string, len(ep.suggestedIgnoredRespHdr))
	copy(suggestedIgnored, ep.suggestedIgnoredRespHdr)
	proxyIDs := make([]string, 0, len(ep.proxyIDsSet))
	for pid := range ep.proxyIDsSet {
		proxyIDs = append(proxyIDs, pid)
	}
	sort.Strings(proxyIDs)

	profile := schemas.EndpointProfile{
		ID:                     ep.id,
		ServiceID:              ep.serviceID,
		Method:                 ep.method,
		RouteTemplate:          ep.routeTemplate,
		TotalRequests:          ep.totalRequests,
		DistinctKeys:           len(ep.concreteKeys),
		DistinctAuthIdentities: len(ep.distinctAuth),
		AuthSafety:             authSafety,
		AuthSafetyNote:         authNote,
		HashChangesObserved:    ep.hashChangesObserved,
		StabilityP10Seconds:    round2(stabP10),
		StabilityP50Seconds:    round2(stabP50),
		StabilityP90Seconds:    round2(stabP90),
		LatencyP50MS:           round2(latP50),
		LatencyP95MS:           round2(latP95),
		ProxyOverheadP50MS:     round2(overheadP50),
		ProxyOverheadP95MS:     round2(overheadP95),
		RequestsPerMinute:      round2(rpm),
		CacheableStatusRatio:   round4(cacheableRatio),
		ErrorRate:              round4(errorRate),
		AvgResponseBytes:       avgBytes,
		FirstSeen:              ep.firstSeen,
		LastSeen:               ep.lastSeen,
		SamplePaths:                     samplePaths,
		DetectedVaryHeaders:             detectedVary,
		SuggestedIgnoredResponseHeaders: suggestedIgnored,
		HasRequestBody:                  ep.hasRequestBody,
		ProxyIDs:               proxyIDs,
		BlockReason:            authBlockReason,
	}

	// Gate 1: Auth-safety policy (never suggest personalized, explicit no-cache, or unverified auth).
	// Any HTTP method (GET, HEAD, POST, etc.) is eligible as a caching candidate.
	if authSafety != schemas.AuthSafetyPublic && authSafety != schemas.AuthSafetySharedBehindAuth {
		return profile, nil, false
	}

	// Gate 3: Minimum observation thresholds.
	if ep.totalRequests < int64(a.cfg.MinRequests) || obsSpanSec < float64(a.cfg.MinObservationSeconds) {
		return profile, nil, false
	}

	// Gate 4: Error rate and cacheable status ratio.
	if errorRate >= 0.05 {
		profile.BlockReason = fmt.Sprintf("High upstream error rate (%.1f%%)", errorRate*100)
		return profile, nil, false
	}
	if cacheableRatio < 0.80 {
		profile.BlockReason = fmt.Sprintf("Low cacheable 2xx status ratio (%.1f%%)", cacheableRatio*100)
		return profile, nil, false
	}

	// Compute suggested TTL.
	var rawTTL float64
	var suggestedTTL int
	var stabilityNote string

	if hasClosed {
		rawTTL = stabP10 * a.cfg.SafetyFactor
		suggestedTTL = roundDownTTLBucket(rawTTL)
		if suggestedTTL < 5 {
			profile.BlockReason = "Response changes too frequently (volatile)"
			return profile, nil, false
		}
		stabilityNote = fmt.Sprintf("Observed stability p10=%.0fs / p50=%.0fs across %d changes", stabP10, stabP50, ep.hashChangesObserved)
	} else {
		rawTTL = math.Min(obsSpanSec*0.5, 3600.0)
		suggestedTTL = roundDownTTLBucket(rawTTL)
		if suggestedTTL < 5 {
			return profile, nil, false
		}
		stabilityNote = fmt.Sprintf("No response changes observed over %.0fs window", obsSpanSec)
	}

	// Replay simulation against recent event ring.
	sim := simulateTTL(ep.eventRing, suggestedTTL)

	// If replay reveals excessive staleness (>25%), step down TTL bucket while preserving meaningful hit rate.
	for sim.stalenessRate > 0.25 {
		next := prevTTLBucket(suggestedTTL)
		if next < 5 {
			if sim.stalenessRate > 0.35 {
				profile.BlockReason = fmt.Sprintf("Response too volatile (simulated staleness %.1f%% even at 5s TTL)", sim.stalenessRate*100)
				return profile, nil, false
			}
			break
		}
		nextSim := simulateTTL(ep.eventRing, next)
		if nextSim.hitRate < 0.10 && sim.hitRate >= 0.20 {
			break
		}
		suggestedTTL = next
		sim = nextSim
	}

	// Proactive Background Refresh (SWR) recommendation.
	requestsPerTTL := (rpm / 60.0) * float64(suggestedTTL)
	enableSWR := latP95 >= 80.0 && requestsPerTTL >= 5.0
	refreshInterval := 0
	if enableSWR {
		refreshInterval = int(math.Floor(float64(suggestedTTL) * 0.8))
		if refreshInterval < 1 {
			refreshInterval = 1
		}
		if refreshInterval >= suggestedTTL && suggestedTTL > 1 {
			refreshInterval = suggestedTTL - 1
		}
	}

	confidence := computeConfidence(
		ep.totalRequests,
		int64(a.cfg.MinRequests),
		obsSpanSec,
		suggestedTTL,
		sim.hitRate,
		sim.stalenessRate,
		authSafety,
		len(ep.distinctAuth),
	)

	detectedBodyFields := make([]string, len(ep.detectedBodyFields))
	copy(detectedBodyFields, ep.detectedBodyFields)

	var keyNotes []string
	if ep.hasRequestBody {
		if len(detectedBodyFields) > 0 {
			keyNotes = append(keyNotes, fmt.Sprintf("request body fields [%s]", strings.Join(detectedBodyFields, ", ")))
		} else {
			keyNotes = append(keyNotes, "request body hash included in cache key")
		}
	}
	if len(detectedVary) > 0 {
		keyNotes = append(keyNotes, fmt.Sprintf("varies by headers [%s]", strings.Join(detectedVary, ", ")))
	}
	if len(suggestedIgnored) > 0 {
		keyNotes = append(keyNotes, fmt.Sprintf("ignore volatile response headers [%s]", strings.Join(suggestedIgnored, ", ")))
	}
	keySuffix := ""
	if len(keyNotes) > 0 {
		keySuffix = " Cache key: " + strings.Join(keyNotes, "; ") + "."
	}

	rationale := fmt.Sprintf(
		"%s. Recommending %ds TTL (projected %.0f%% hit rate, %.1f%% staleness, saving ~%.0fms/req). %s.%s",
		stabilityNote,
		suggestedTTL,
		sim.hitRate*100,
		sim.stalenessRate*100,
		sim.latencySavedMS,
		authNote,
		keySuffix,
	)

	now := time.Now().UTC()
	includeBody := true
	sug := &schemas.Suggestion{
		ID:                        SuggestionID(ep.id),
		EndpointID:                ep.id,
		ServiceID:                 ep.serviceID,
		Method:                    ep.method,
		RouteTemplate:             ep.routeTemplate,
		PathPattern:               normalize.TemplateToPathPattern(ep.routeTemplate),
		CacheKeyHeaders:           detectedVary,
		IncludeRequestBody:        &includeBody,
		CacheKeyBodyFields:        detectedBodyFields,
		IgnoredResponseHeaders:    suggestedIgnored,
		SuggestedTTLSeconds:       suggestedTTL,
		EnableBackgroundRefresh:   enableSWR,
		RefreshIntervalSeconds:    refreshInterval,
		SimulatedHitRate:          round4(sim.hitRate),
		SimulatedStalenessRate:    round4(sim.stalenessRate),
		EstimatedLoadReductionPct: round2(sim.loadReductionPct),
		EstimatedLatencySavedMS:   round2(sim.latencySavedMS),
		ConfidenceScore:           confidence,
		AuthSafety:                authSafety,
		AuthSafetyNote:            authNote,
		Rationale:                 rationale,
		Status:                    schemas.SuggestionPending,
		CreatedAt:                 now,
		UpdatedAt:                 now,
	}

	triggerAutoShadow := false
	if a.cfg.AutoShadow && !ep.autoShadowTriggered {
		ep.autoShadowTriggered = true
		triggerAutoShadow = true
	}

	return profile, sug, triggerAutoShadow
}

// ResetEndpointStability clears historical hash-change and stability samples for an endpoint
// after its ignored response headers change so stability is cleanly re-measured under the new hash.
func (a *Analyzer) ResetEndpointStability(ctx context.Context, endpointID string) {
	a.mu.Lock()
	ep, ok := a.endpoints[endpointID]
	if ok {
		resetEndpointStabilityLocked(ep)
	}
	a.mu.Unlock()
	if ok {
		_ = a.evaluateAndPersist(ctx, endpointID)
	}
}

// ResetProxyStability clears historical hash-change and stability samples for all endpoints
// served by proxyID after proxy-level ignored response headers change.
func (a *Analyzer) ResetProxyStability(ctx context.Context, proxyID string) {
	proxyID = strings.TrimSpace(proxyID)
	if proxyID == "" {
		return
	}
	a.mu.Lock()
	var affected []string
	for epID, ep := range a.endpoints {
		if _, ok := ep.proxyIDsSet[proxyID]; ok {
			resetEndpointStabilityLocked(ep)
			affected = append(affected, epID)
		}
	}
	a.mu.Unlock()
	for _, epID := range affected {
		_ = a.evaluateAndPersist(ctx, epID)
	}
}

func resetEndpointStabilityLocked(ep *endpointState) {
	ep.hashChangesObserved = 0
	ep.closedDurations = nil
	ep.stabilityRing = nil
	ep.eventRing = nil
	ep.concreteKeys = make(map[string]*keyStabilityState)
}

func (ep *endpointState) observeResponseHeaderVolatilityLocked(
	concreteKey string,
	respBodyHash string,
	respHeaders map[string]string,
	status int,
) {
	if status < 200 || status >= 300 || len(respHeaders) == 0 {
		return
	}
	if ep.lastRespByConcreteKey == nil {
		ep.lastRespByConcreteKey = make(map[string]lastBodyHeaders)
	}
	if ep.respHeaderCanonicalName == nil {
		ep.respHeaderCanonicalName = make(map[string]string)
	}
	if ep.respHeaderStats == nil {
		ep.respHeaderStats = make(map[string]*respHeaderStat)
	}
	if ep.volatileRespHeaders == nil {
		ep.volatileRespHeaders = make(map[string]int)
	}

	prevState, hasPrev := ep.lastRespByConcreteKey[concreteKey]
	sameBody := hasPrev && respBodyHash != "" && prevState.bodyHash == respBodyHash
	nextHeaders := make(map[string]string, len(respHeaders))

	changed := false
	for k, v := range respHeaders {
		trimmed := strings.TrimSpace(k)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		if isResponseHeaderSkippedForVolatility(lower) {
			continue
		}
		if _, hasCanon := ep.respHeaderCanonicalName[lower]; !hasCanon {
			ep.respHeaderCanonicalName[lower] = trimmed
		}

		st, exists := ep.respHeaderStats[lower]
		if !exists {
			if len(ep.respHeaderStats) >= maxTrackedHeaders {
				continue
			}
			st = &respHeaderStat{
				canonicalName:  ep.respHeaderCanonicalName[lower],
				distinctValues: make(map[string]struct{}),
			}
			ep.respHeaderStats[lower] = st
		}
		if st.observations > 0 && st.lastValue != v {
			st.overallChanges++
		}
		st.observations++
		st.lastValue = v
		if len(st.distinctValues) < 64 {
			st.distinctValues[v] = struct{}{}
		}
		if len(nextHeaders) < maxTrackedHeaders {
			nextHeaders[lower] = v
		}

		if sameBody {
			if prevVal, seen := prevState.headers[lower]; seen {
				st.sameBodyComparisons++
				if prevVal != v {
					st.sameBodyChanges++
					ep.volatileRespHeaders[lower]++
					changed = true
				}
			}
		}
	}

	if respBodyHash != "" {
		if hasPrev || len(ep.lastRespByConcreteKey) < 64 {
			ep.lastRespByConcreteKey[concreteKey] = lastBodyHeaders{
				bodyHash: respBodyHash,
				headers:  nextHeaders,
			}
		}
	}

	if !changed {
		return
	}

	candidates := make([]string, 0, len(ep.volatileRespHeaders))
	for lower, count := range ep.volatileRespHeaders {
		if count >= 1 {
			if canon, ok := ep.respHeaderCanonicalName[lower]; ok && canon != "" {
				candidates = append(candidates, canon)
			} else {
				candidates = append(candidates, lower)
			}
		}
	}
	ep.suggestedIgnoredRespHdr = keys.NormalizeHeaderList(candidates)
}

func buildObservedResponseHeadersLocked(ep *endpointState) []schemas.ObservedResponseHeader {
	if len(ep.respHeaderStats) == 0 {
		return nil
	}
	out := make([]schemas.ObservedResponseHeader, 0, len(ep.respHeaderStats))
	for lower, st := range ep.respHeaderStats {
		var overallRate float64
		if st.observations > 1 {
			overallRate = round4(float64(st.overallChanges) / float64(st.observations-1))
		}
		changeRate := overallRate
		if st.sameBodyComparisons > 0 {
			changeRate = round4(float64(st.sameBodyChanges) / float64(st.sameBodyComparisons))
		}
		out = append(out, schemas.ObservedResponseHeader{
			Name:                st.canonicalName,
			Observations:        st.observations,
			DistinctValues:      len(st.distinctValues),
			SameBodyComparisons: st.sameBodyComparisons,
			SameBodyChanges:     st.sameBodyChanges,
			ChangeRate:          changeRate,
			OverallChangeRate:   overallRate,
			SampleValue:         truncateHeaderSample(st.lastValue),
			SuggestedIgnore:     ep.volatileRespHeaders[lower] >= 1,
		})
	}
	sortObservedResponseHeaders(out)
	return out
}

func sortObservedResponseHeaders(list []schemas.ObservedResponseHeader) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].ChangeRate != list[j].ChangeRate {
			return list[i].ChangeRate > list[j].ChangeRate
		}
		if list[i].SuggestedIgnore != list[j].SuggestedIgnore {
			return list[i].SuggestedIgnore
		}
		return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
	})
}

func truncateHeaderSample(val string) string {
	const maxLen = 80
	if len(val) <= maxLen {
		return val
	}
	return val[:maxLen-1] + "…"
}

func isResponseHeaderSkippedForVolatility(lower string) bool {
	switch lower {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
		"te", "trailers", "transfer-encoding", "upgrade", "content-length",
		"set-cookie", "authorization", "cookie", "x-api-key":
		return true
	default:
		return false
	}
}

// --- Statistical Helpers ---

func classifyAuthSafety(ep *endpointState, minDistinctAuth int) (safety, note, blockReason string) {
	if ep.sawExplicitNoCache {
		msg := "Upstream sends Set-Cookie or Cache-Control: private/no-store"
		return schemas.AuthSafetyExplicitNoCache, msg, msg
	}
	if !ep.sawAuth {
		return schemas.AuthSafetyPublic, "Public endpoint (no auth headers observed)", ""
	}

	if ep.authCrossPairs > 0 {
		agreement := float64(ep.authCrossMatches) / float64(ep.authCrossPairs)
		if ep.authCrossMismatches > 0 && agreement < 0.99 {
			note := fmt.Sprintf("User-specific response detected across %d distinct auth identities (%.1f%% hash agreement)", len(ep.distinctAuth), agreement*100)
			return schemas.AuthSafetyPersonalized, note, "User-specific response detected"
		}
		if ep.maxDistinctAuthOnKey >= minDistinctAuth && agreement >= 0.99 {
			note := fmt.Sprintf("Verified shared across %d distinct auth identities (%.1f%% agreement)", len(ep.distinctAuth), agreement*100)
			return schemas.AuthSafetySharedBehindAuth, note, ""
		}
	}

	note = fmt.Sprintf("Needs at least %d distinct auth users on the same resource to verify safety (seen %d)", minDistinctAuth, ep.maxDistinctAuthOnKey)
	return schemas.AuthSafetyUnverified, note, "Needs more distinct users to verify auth safety"
}

func computeStabilityQuantiles(ep *endpointState) (p10, p50, p90 float64, hasClosed bool) {
	if len(ep.closedDurations) > 0 {
		durs := make([]float64, len(ep.closedDurations))
		copy(durs, ep.closedDurations)
		sort.Float64s(durs)
		closedMedian := percentileFloat(durs, 0.50)

		// Include right-censored ongoing runs only when they exceed the observed closed median,
		// so freshly-started runs never artificially depress stability estimates.
		for _, ks := range ep.concreteKeys {
			if ks.runCount >= 2 {
				ongoing := ks.runLast.Sub(ks.runStart).Seconds()
				if ongoing > closedMedian {
					durs = append(durs, ongoing)
				}
			}
		}
		sort.Float64s(durs)
		return percentileFloat(durs, 0.10), percentileFloat(durs, 0.50), percentileFloat(durs, 0.90), true
	}

	// Zero hash changes observed: use ongoing unchanged runs as right-censored stability observations.
	ongoing := make([]float64, 0, len(ep.concreteKeys))
	for _, ks := range ep.concreteKeys {
		if ks.runCount >= 2 {
			dur := ks.runLast.Sub(ks.runStart).Seconds()
			if dur > 0 {
				ongoing = append(ongoing, dur)
			}
		}
	}
	if len(ongoing) == 0 {
		span := math.Max(0, ep.lastSeen.Sub(ep.firstSeen).Seconds())
		return span, span, span, false
	}
	sort.Float64s(ongoing)
	return percentileFloat(ongoing, 0.10), percentileFloat(ongoing, 0.50), percentileFloat(ongoing, 0.90), false
}

type simResult struct {
	hitRate          float64
	stalenessRate    float64
	loadReductionPct float64
	latencySavedMS   float64
}

type simCacheEntry struct {
	hash      string
	expiresAt time.Time
}

func simulateTTL(events []compactEvent, ttlSeconds int) simResult {
	if len(events) == 0 || ttlSeconds <= 0 {
		return simResult{}
	}

	ordered := make([]compactEvent, len(events))
	copy(ordered, events)
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].timestamp.Before(ordered[j].timestamp)
	})

	ttl := time.Duration(ttlSeconds) * time.Second
	cache := make(map[string]simCacheEntry)

	var total, hits, staleHits int
	var totalBeforeMS, totalAfterMS float64

	for _, ev := range ordered {
		total++
		lat := float64(ev.latencyMS)
		if lat < 0 {
			lat = 0
		}
		totalBeforeMS += lat

		if entry, ok := cache[ev.concreteKey]; ok && ev.timestamp.Before(entry.expiresAt) {
			hits++
			if ev.responseHash != "" && entry.hash != "" && ev.responseHash != entry.hash {
				staleHits++
			}
			// Projected L1 hit latency ~1ms (capped at actual latency).
			totalAfterMS += math.Min(lat, 1.0)
			continue
		}

		// Cache miss -> upstream request.
		totalAfterMS += lat
		if ev.statusCode >= 200 && ev.statusCode < 300 && ev.responseHash != "" {
			cache[ev.concreteKey] = simCacheEntry{
				hash:      ev.responseHash,
				expiresAt: ev.timestamp.Add(ttl),
			}
		}
	}

	if total == 0 {
		return simResult{}
	}
	hitRate := float64(hits) / float64(total)
	stalenessRate := 0.0
	if hits > 0 {
		stalenessRate = float64(staleHits) / float64(hits)
	}
	savedPerReq := math.Max(0, (totalBeforeMS-totalAfterMS)/float64(total))

	return simResult{
		hitRate:          hitRate,
		stalenessRate:    stalenessRate,
		loadReductionPct: hitRate * 100.0,
		latencySavedMS:   savedPerReq,
	}
}

func computeConfidence(totalReq, minReq int64, obsSpanSec float64, ttl int, hitRate, staleness float64, authSafety string, distinctAuth int) int {
	targetReq := float64(minReq * 3)
	if targetReq < 50 {
		targetReq = 50
	}
	sampleScore := math.Min(25.0, 25.0*float64(totalReq)/targetReq)

	targetSpan := math.Max(30.0, float64(ttl)*2.0)
	spanScore := math.Min(25.0, 25.0*(obsSpanSec/targetSpan))

	freshScore := math.Max(0.0, 25.0*(1.0-staleness*5.0))

	authScore := 15.0
	if authSafety == schemas.AuthSafetySharedBehindAuth && distinctAuth < 3 {
		authScore = 12.0
	}

	hitScore := math.Min(10.0, 10.0*hitRate)

	score := int(math.Round(sampleScore + spanScore + freshScore + authScore + hitScore))
	if score < 0 {
		return 0
	}
	if score > 100 {
		return 100
	}
	return score
}

func roundDownTTLBucket(rawSeconds float64) int {
	if rawSeconds < float64(ttlBuckets[0]) {
		return 0
	}
	best := ttlBuckets[0]
	for _, b := range ttlBuckets {
		if float64(b) <= rawSeconds {
			best = b
		} else {
			break
		}
	}
	return best
}

func prevTTLBucket(current int) int {
	prev := 0
	for _, b := range ttlBuckets {
		if b >= current {
			return prev
		}
		prev = b
	}
	return prev
}

func latencyPercentiles(samples []int64) (p50, p95 float64) {
	if len(samples) == 0 {
		return 0, 0
	}
	vals := make([]float64, len(samples))
	for i, v := range samples {
		vals[i] = float64(v)
	}
	sort.Float64s(vals)
	return percentileFloat(vals, 0.50), percentileFloat(vals, 0.95)
}

func floatPercentiles(samples []float64) (p50, p95 float64) {
	if len(samples) == 0 {
		return 0, 0
	}
	vals := make([]float64, len(samples))
	copy(vals, samples)
	sort.Float64s(vals)
	return percentileFloat(vals, 0.50), percentileFloat(vals, 0.95)
}

func percentileFloat(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	if q <= 0 {
		return sorted[0]
	}
	if q >= 1 {
		return sorted[len(sorted)-1]
	}
	pos := q * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

func hasNoCacheDirective(cacheControl string) bool {
	if cacheControl == "" {
		return false
	}
	for _, part := range strings.Split(cacheControl, ",") {
		tok := strings.ToLower(strings.TrimSpace(part))
		if eq := strings.IndexByte(tok, '='); eq >= 0 {
			tok = strings.TrimSpace(tok[:eq])
		}
		if tok == "private" || tok == "no-store" {
			return true
		}
	}
	return false
}

var noisyRequestHeaders = map[string]bool{
	"host":                      true,
	"content-length":            true,
	"content-type":              true,
	"content-encoding":          true,
	"user-agent":                true,
	"date":                      true,
	"connection":                true,
	"keep-alive":                true,
	"transfer-encoding":         true,
	"upgrade":                   true,
	"te":                        true,
	"via":                       true,
	"accept-encoding":           true,
	"cache-control":             true,
	"pragma":                    true,
	"referer":                   true,
	"origin":                    true,
	"x-request-id":              true,
	"x-trace-id":                true,
	"x-correlation-id":          true,
	"traceparent":               true,
	"tracestate":                true,
	"x-forwarded-for":           true,
	"x-forwarded-host":          true,
	"x-forwarded-proto":         true,
	"x-forwarded-port":          true,
	"x-real-ip":                 true,
	"forwarded":                 true,
	"if-none-match":             true,
	"if-modified-since":         true,
	"dnt":                       true,
	"upgrade-insecure-requests": true,
}

func isNoisyHeader(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" || lower == "*" {
		return true
	}
	if keys.IsForbiddenCacheKeyHeader(lower) {
		return true
	}
	if noisyRequestHeaders[lower] {
		return true
	}
	if strings.HasPrefix(lower, "sec-") ||
		strings.HasPrefix(lower, "access-control-request-") ||
		strings.HasPrefix(lower, "x-caas-") ||
		strings.HasPrefix(lower, "x-b3-") ||
		strings.HasPrefix(lower, "cf-") {
		return true
	}
	return false
}

func filterCandidateHeaders(headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	var out map[string]string
	for k, v := range headers {
		if isNoisyHeader(k) {
			continue
		}
		if out == nil {
			out = make(map[string]string, 4)
		}
		out[k] = v
	}
	return out
}

func (ep *endpointState) recordKeyObservationLocked(concreteKey, responseHash string, status int, ts time.Time, maxKeys int) bool {
	hashChanged := false
	ks, exists := ep.concreteKeys[concreteKey]
	if !exists {
		if len(ep.concreteKeys) >= maxKeys {
			evictOldestKey(ep.concreteKeys)
		}
		ks = &keyStabilityState{
			lastHash:   responseHash,
			runStart:   ts,
			runLast:    ts,
			runCount:   1,
			authHashes: make(map[string]authObs),
		}
		ep.concreteKeys[concreteKey] = ks
		return false
	}

	if responseHash != "" && status >= 200 && status < 300 {
		if ks.lastHash == "" {
			ks.lastHash = responseHash
			ks.runStart = ts
			ks.runLast = ts
			ks.runCount = 1
		} else if responseHash == ks.lastHash {
			if ts.After(ks.runLast) {
				ks.runLast = ts
			}
			ks.runCount++
		} else {
			hashChanged = true
			stableSec := 0.0
			if ks.runCount >= 2 {
				stableSec = math.Max(0, ks.runLast.Sub(ks.runStart).Seconds())
			}
			ep.appendClosedDuration(stableSec)
			ep.appendStabilitySample(schemas.StabilitySample{
				ConcreteKey:   concreteKey,
				StableSeconds: round2(stableSec),
				HitCount:      ks.runCount,
				HashChanged:   true,
				ObservedAt:    ts,
			})
			ep.hashChangesObserved++

			ks.lastHash = responseHash
			ks.runStart = ts
			ks.runLast = ts
			ks.runCount = 1
			ks.lastCheckpointCount = 0
		}
	}
	return hashChanged
}

// observeHeaderVarianceLocked inspects upstream Vary headers and statistical correlation
// across sanitized request headers. Returns true if ep.detectedVaryHeaders changed.
func (ep *endpointState) observeHeaderVarianceLocked(
	responseVary string,
	candHeaders map[string]string,
	baseKey string,
	responseHash string,
	status int,
) bool {
	if ep.explicitVaryHeaders == nil {
		ep.explicitVaryHeaders = make(map[string]string)
	}
	if ep.headerStats == nil {
		ep.headerStats = make(map[string]*headerVarianceTracker)
	}

	// Signal 1: Explicit upstream Vary response header.
	if responseVary != "" {
		for _, part := range strings.Split(responseVary, ",") {
			trimmed := strings.TrimSpace(part)
			if isNoisyHeader(trimmed) {
				continue
			}
			lower := strings.ToLower(trimmed)
			if _, exists := ep.explicitVaryHeaders[lower]; !exists {
				ep.explicitVaryHeaders[lower] = trimmed
			}
		}
	}

	// Signal 2: Statistical correlation on 2xx responses with a response hash.
	if responseHash != "" && status >= 200 && status < 300 && len(candHeaders) > 0 {
		for origName, val := range candHeaders {
			lower := strings.ToLower(strings.TrimSpace(origName))
			if lower == "" {
				continue
			}
			tracker, ok := ep.headerStats[lower]
			if !ok {
				if len(ep.headerStats) >= maxTrackedHeaders {
					continue
				}
				tracker = &headerVarianceTracker{
					canonicalName: origName,
					byBaseKey:     make(map[string]map[string]string),
				}
				ep.headerStats[lower] = tracker
			}
			if tracker.highCardinality {
				continue
			}
			valMap, ok := tracker.byBaseKey[baseKey]
			if !ok {
				if len(tracker.byBaseKey) >= maxHeaderBaseKeys {
					continue
				}
				valMap = make(map[string]string)
				tracker.byBaseKey[baseKey] = valMap
			}

			// Compare against previously seen values on this same baseKey.
			if prevHash, seenSame := valMap[val]; seenSame {
				tracker.sameValTotal++
				if prevHash == responseHash {
					tracker.sameValMatches++
				}
			}
			for otherVal, otherHash := range valMap {
				if otherVal == val {
					continue
				}
				tracker.diffValTotal++
				if otherHash != responseHash {
					tracker.diffValMismatch++
				}
			}

			if _, seenSame := valMap[val]; !seenSame {
				if len(valMap) >= maxHeaderDistinct {
					tracker.highCardinality = true
					continue
				}
			}
			valMap[val] = responseHash
		}
	}

	// Build updated set of detected variance headers.
	combined := make([]string, 0, len(ep.explicitVaryHeaders)+4)
	for _, name := range ep.explicitVaryHeaders {
		combined = append(combined, name)
	}
	for lower, tracker := range ep.headerStats {
		if _, explicit := ep.explicitVaryHeaders[lower]; explicit {
			continue
		}
		if tracker.highCardinality || tracker.diffValTotal < 2 {
			continue
		}
		diffRatio := float64(tracker.diffValMismatch) / float64(tracker.diffValTotal)
		if diffRatio < 0.50 {
			continue
		}
		if tracker.sameValTotal >= 2 {
			sameRatio := float64(tracker.sameValMatches) / float64(tracker.sameValTotal)
			if sameRatio < 0.70 {
				continue
			}
		}
		combined = append(combined, tracker.canonicalName)
	}

	next := keys.NormalizeHeaderList(combined)
	if equalStringSlices(ep.detectedVaryHeaders, next) {
		return false
	}
	ep.detectedVaryHeaders = next
	return true
}

// observeBodyFieldVarianceLocked inspects JSON request body fields across identical
// 2xx responses to identify non-effective/volatile fields (e.g. request_id, timestamp).
// When non-effective fields are proven, ep.detectedBodyFields is set to the remaining
// effective fields (formatted as "$.field") and returns true.
func (ep *endpointState) observeBodyFieldVarianceLocked(rawBody []byte, responseHash string, status int) bool {
	if len(rawBody) == 0 || responseHash == "" || status < 200 || status >= 300 {
		return false
	}
	flat := flattenJSONFields(rawBody)
	if len(flat) == 0 {
		return false
	}
	if ep.allBodyFields == nil {
		ep.allBodyFields = make(map[string]struct{})
	}
	if ep.bodyRespFields == nil {
		ep.bodyRespFields = make(map[string]map[string]string)
	}
	if ep.nonEffectiveBodyFields == nil {
		ep.nonEffectiveBodyFields = make(map[string]int)
	}

	for f := range flat {
		if len(ep.allBodyFields) < 64 {
			ep.allBodyFields[f] = struct{}{}
		}
	}

	prev, seen := ep.bodyRespFields[responseHash]
	if !seen {
		if len(ep.bodyRespFields) < 64 {
			ep.bodyRespFields[responseHash] = flat
		}
		return false
	}

	for f, val := range flat {
		if prevVal, ok := prev[f]; ok && prevVal != val {
			ep.nonEffectiveBodyFields[f]++
		}
	}

	// Build effective field set: keep fields that have not been proven non-effective (>= 2 diffs on same response).
	var effective []string
	var excluded int
	for f := range ep.allBodyFields {
		if ep.nonEffectiveBodyFields[f] >= 2 {
			excluded++
			continue
		}
		effective = append(effective, "$."+f)
	}
	if excluded == 0 || len(effective) == 0 {
		return false
	}
	sort.Strings(effective)
	if equalStringSlices(ep.detectedBodyFields, effective) {
		return false
	}
	ep.detectedBodyFields = effective
	return true
}

func flattenJSONFields(raw []byte) map[string]string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || len(obj) == 0 {
		return nil
	}
	out := make(map[string]string, len(obj))
	flattenJSONMap("", obj, 0, out)
	return out
}

func flattenJSONMap(prefix string, m map[string]any, depth int, out map[string]string) {
	if depth > 2 || len(out) >= 32 {
		return
	}
	for k, v := range m {
		if len(out) >= 32 {
			return
		}
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		if sub, ok := v.(map[string]any); ok && depth < 2 && len(sub) > 0 {
			flattenJSONMap(key, sub, depth+1, out)
			continue
		}
		if encoded, err := json.Marshal(v); err == nil {
			out[key] = string(encoded)
		}
	}
}

func (ep *endpointState) recordAuthObservationLocked(ks *keyStabilityState, authFingerprint, responseHash string, status int, ts time.Time) {
	ep.sawAuth = true
	if ks == nil || authFingerprint == "" || responseHash == "" || status < 200 || status >= 300 {
		return
	}
	ep.distinctAuth[authFingerprint] = struct{}{}

	compared := false
	for otherAuth, obs := range ks.authHashes {
		if otherAuth == authFingerprint {
			continue
		}
		diff := ts.Sub(obs.ts)
		if diff < 0 {
			diff = -diff
		}
		if diff <= authShortWindow {
			compared = true
			ep.authCrossPairs++
			if obs.hash == responseHash {
				ep.authCrossMatches++
			} else {
				ep.authCrossMismatches++
			}
		}
	}
	// Fallback comparison window for sparser traffic if no short-window peer existed.
	if !compared {
		for otherAuth, obs := range ks.authHashes {
			if otherAuth == authFingerprint {
				continue
			}
			diff := ts.Sub(obs.ts)
			if diff < 0 {
				diff = -diff
			}
			if diff <= authFallbackWindow {
				ep.authCrossPairs++
				if obs.hash == responseHash {
					ep.authCrossMatches++
				} else {
					ep.authCrossMismatches++
				}
				break
			}
		}
	}

	if len(ks.authHashes) >= maxAuthPerKey {
		if _, ok := ks.authHashes[authFingerprint]; !ok {
			evictOldestAuth(ks.authHashes)
		}
	}
	ks.authHashes[authFingerprint] = authObs{hash: responseHash, ts: ts}
	if len(ks.authHashes) > ep.maxDistinctAuthOnKey {
		ep.maxDistinctAuthOnKey = len(ks.authHashes)
	}
}

// recomputeConcreteKeysFromRingLocked rebuilds concrete-key stability and auth-safety state
// from ep.eventRing whenever a new variance header or effective body field subset is discovered
// mid-stream, preventing earlier observations from fragmenting keys or skewing volatility/auth checks.
func (ep *endpointState) recomputeConcreteKeysFromRingLocked(maxKeys int) {
	ep.concreteKeys = make(map[string]*keyStabilityState)
	ep.closedDurations = nil
	ep.stabilityRing = nil
	ep.hashChangesObserved = 0
	ep.maxDistinctAuthOnKey = 0
	ep.authCrossPairs = 0
	ep.authCrossMatches = 0
	ep.authCrossMismatches = 0

	for i := range ep.eventRing {
		ev := &ep.eventRing[i]
		if len(ev.rawBody) > 0 && len(ep.detectedBodyFields) > 0 {
			ev.bodyHash = keys.HashRequestBody(ev.rawBody, ep.detectedBodyFields)
		}
		ck := keys.GenerateConcreteKeyWithContext(ep.method, ev.path, ev.query, ev.bodyHash, ev.candHeaders, ep.detectedVaryHeaders)
		ev.concreteKey = ck
		ev.hashChanged = ep.recordKeyObservationLocked(ck, ev.responseHash, ev.statusCode, ev.timestamp, maxKeys)
		if ev.hasAuth {
			ep.recordAuthObservationLocked(ep.concreteKeys[ck], ev.authFingerprint, ev.responseHash, ev.statusCode, ev.timestamp)
		}
	}
}

func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (ep *endpointState) appendClosedDuration(d float64) {
	if len(ep.closedDurations) < maxClosedDurations {
		ep.closedDurations = append(ep.closedDurations, d)
		return
	}
	copy(ep.closedDurations, ep.closedDurations[1:])
	ep.closedDurations[len(ep.closedDurations)-1] = d
}

func (ep *endpointState) appendStabilitySample(s schemas.StabilitySample) {
	if len(ep.stabilityRing) < maxStabilitySamples {
		ep.stabilityRing = append(ep.stabilityRing, s)
		return
	}
	copy(ep.stabilityRing, ep.stabilityRing[1:])
	ep.stabilityRing[len(ep.stabilityRing)-1] = s
}

func (ep *endpointState) appendCompactEvent(ev compactEvent, maxSize int) {
	if len(ep.eventRing) < maxSize {
		ep.eventRing = append(ep.eventRing, ev)
		return
	}
	copy(ep.eventRing, ep.eventRing[1:])
	ep.eventRing[len(ep.eventRing)-1] = ev
}

func evictOldestKey(m map[string]*keyStabilityState) {
	var oldestKey string
	var oldestTime time.Time
	for k, v := range m {
		if oldestKey == "" || v.runLast.Before(oldestTime) {
			oldestKey = k
			oldestTime = v.runLast
		}
	}
	if oldestKey != "" {
		delete(m, oldestKey)
	}
}

func evictOldestAuth(m map[string]authObs) {
	var oldestKey string
	var oldestTime time.Time
	for k, v := range m {
		if oldestKey == "" || v.ts.Before(oldestTime) {
			oldestKey = k
			oldestTime = v.ts
		}
	}
	if oldestKey != "" {
		delete(m, oldestKey)
	}
}

// EndpointID computes a deterministic URL-safe ID for (serviceID, method, routeTemplate).
func EndpointID(serviceID, method, routeTemplate string) string {
	h := sha256.Sum256([]byte(serviceID + "|" + strings.ToUpper(method) + "|" + routeTemplate))
	return "ep_" + hex.EncodeToString(h[:8])
}

// SuggestionID computes a deterministic URL-safe ID for an endpoint's suggestion.
func SuggestionID(endpointID string) string {
	h := sha256.Sum256([]byte("sug|" + endpointID))
	return "sug_" + hex.EncodeToString(h[:8])
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
