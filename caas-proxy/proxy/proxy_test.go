package proxy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"caas-proxy/cache"
	"caas-proxy/events"
	"caas-proxy/router"
	"caas-proxy/telemetry"
	"caas-shared/rules"
	"caas-shared/schemas"
)

type captureSink struct {
	mu     sync.Mutex
	events []schemas.TrafficEvent
}

func (s *captureSink) SendBatch(_ context.Context, batch schemas.TrafficEventBatch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, batch.Events...)
	return nil
}

func (s *captureSink) Close() error { return nil }

func (s *captureSink) snapshot() []schemas.TrafficEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]schemas.TrafficEvent, len(s.events))
	copy(out, s.events)
	return out
}

type stubL2 struct {
	mu   sync.Mutex
	data map[string]cache.CachedResponse
}

func (s *stubL2) Get(_ context.Context, key string) (*cache.CachedResponse, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.data[key]
	if !ok {
		return nil, false
	}
	copyE := e
	return &copyE, true
}

func (s *stubL2) Set(_ context.Context, key string, entry cache.CachedResponse, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[key] = entry
	return nil
}

func (s *stubL2) Flush(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data = make(map[string]cache.CachedResponse)
	return nil
}

func (s *stubL2) Close() error { return nil }

func TestProxyLiveCacheSingleflightCanaryAndStaleIfError(t *testing.T) {
	var upstreamCalls atomic.Int32
	var failUpstream atomic.Bool
	var bodyVersion atomic.Int32
	var canaryHeaderSeen atomic.Int32
	bodyVersion.Store(1)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(schemas.InternalHeader) == schemas.InternalHeaderCanary {
			canaryHeaderSeen.Add(1)
		}
		upstreamCalls.Add(1)
		time.Sleep(25 * time.Millisecond)
		if failUpstream.Load() {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if bodyVersion.Load() == 1 {
			_, _ = w.Write([]byte(`{"v":1}`))
		} else {
			_, _ = w.Write([]byte(`{"v":2}`))
		}
	}))
	defer upstream.Close()

	rtr, err := router.NewRouter("catalog", upstream.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	matcher, err := rules.NewMatcher(nil, []schemas.CacheRule{
		{
			RuleID:              "r-live",
			Version:             1,
			ServiceID:           "catalog",
			Method:              "GET",
			PathPattern:         "/catalog/config",
			RouteTemplate:       "/catalog/config",
			TTLSeconds:          1,
			StaleIfErrorSeconds: 30,
			CanarySampleRate:    1.0, // force canary on hits for testing
			Phase:               schemas.PhaseLive,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	sink := &captureSink{}
	disp := events.NewDispatcher(events.DispatcherOptions{
		ProxyID:       "p1",
		Sink:          sink,
		BatchSize:     10,
		FlushInterval: 50 * time.Millisecond,
	})
	defer disp.Close()

	tracker := telemetry.NewTracker()
	p := NewProxy(Options{
		ProxyID:     "p1",
		Router:      rtr,
		Cache:       cache.NewCache(16, nil),
		Matcher:     matcher,
		Dispatcher:  disp,
		Tracker:     tracker,
		AuthSalt:    "salt",
		RandFloat64: func() float64 { return 0.0 }, // always trigger canary
	})

	// 1. Concurrent misses should coalesce via singleflight into 1 upstream call.
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/catalog/config", nil)
			p.ServeHTTP(rec, req)
			if rec.Code != 200 || rec.Body.String() != `{"v":1}` {
				t.Errorf("unexpected response: %d %s", rec.Code, rec.Body.String())
			}
		}()
	}
	wg.Wait()
	if got := upstreamCalls.Load(); got != 1 {
		t.Fatalf("expected singleflight to coalesce 5 concurrent misses into 1 call, got %d", got)
	}

	// 2. Hit with canary drift (flip upstream response to v2).
	bodyVersion.Store(2)
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/catalog/config", nil))
	if rec.Header().Get("X-CaaS-Cache") != "HIT-L1" {
		t.Fatalf("expected HIT-L1, got %q", rec.Header().Get("X-CaaS-Cache"))
	}
	// Wait briefly for async canary goroutine to complete.
	deadline := time.Now().Add(time.Second)
	var deltas []schemas.RuleTelemetryDelta
	for time.Now().Before(deadline) {
		deltas = tracker.FlushDeltas()
		if len(deltas) == 1 && deltas[0].CanaryMismatch == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(deltas) != 1 || deltas[0].CanaryMismatch != 1 {
		t.Fatalf("expected 1 canary mismatch recorded, got %+v", deltas)
	}
	if canaryHeaderSeen.Load() != 1 {
		t.Fatalf("expected upstream to receive X-CaaS-Internal: canary, got %d", canaryHeaderSeen.Load())
	}

	// 3. Wait for TTL expiry (1s) and fail upstream -> should serve STALE!
	time.Sleep(1100 * time.Millisecond)
	failUpstream.Store(true)
	recStale := httptest.NewRecorder()
	p.ServeHTTP(recStale, httptest.NewRequest(http.MethodGet, "/catalog/config", nil))
	if recStale.Code != 200 || recStale.Header().Get("X-CaaS-Cache") != "STALE" {
		t.Fatalf("expected 200 STALE fallback, got %d %q", recStale.Code, recStale.Header().Get("X-CaaS-Cache"))
	}
}

func TestProxyShadowModeMatchMismatchAndRefresh(t *testing.T) {
	var bodyVer atomic.Int32
	bodyVer.Store(1)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if bodyVer.Load() == 1 {
			_, _ = w.Write([]byte(`{"rate":100}`))
		} else {
			_, _ = w.Write([]byte(`{"rate":200}`))
		}
	}))
	defer upstream.Close()

	rtr, _ := router.NewRouter("catalog", upstream.URL, nil)
	matcher, _ := rules.NewMatcher(nil, []schemas.CacheRule{
		{
			RuleID:        "r-shadow",
			Version:       1,
			ServiceID:     "catalog",
			Method:        "GET",
			PathPattern:   "/catalog/rates",
			RouteTemplate: "/catalog/rates",
			TTLSeconds:    60,
			Phase:         schemas.PhaseShadow,
		},
	})
	tracker := telemetry.NewTracker()
	p := NewProxy(Options{
		ProxyID: "p-shadow",
		Router:  rtr,
		Cache:   cache.NewCache(16, nil),
		Matcher: matcher,
		Tracker: tracker,
	})

	// 1st request: populates shadow cache (no comparison yet).
	rec1 := httptest.NewRecorder()
	p.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/catalog/rates", nil))
	if rec1.Code != 200 || rec1.Header().Get("X-CaaS-Cache") != "SHADOW" || rec1.Body.String() != `{"rate":100}` {
		t.Fatalf("unexpected 1st shadow response: %d %q %s", rec1.Code, rec1.Header().Get("X-CaaS-Cache"), rec1.Body.String())
	}

	// 2nd request: identical upstream response -> shadow_match = 1.
	rec2 := httptest.NewRecorder()
	p.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/catalog/rates", nil))
	if rec2.Body.String() != `{"rate":100}` {
		t.Fatalf("unexpected 2nd shadow body: %s", rec2.Body.String())
	}

	// 3rd request: upstream changes -> shadow_mismatch = 1 AND shadow cache refreshed to {"rate":200}.
	bodyVer.Store(2)
	rec3 := httptest.NewRecorder()
	p.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/catalog/rates", nil))
	if rec3.Body.String() != `{"rate":200}` {
		t.Fatalf("shadow must always return untouched upstream response, got %s", rec3.Body.String())
	}

	// 4th request: upstream stays {"rate":200} -> matches refreshed shadow cache (shadow_match = 2).
	rec4 := httptest.NewRecorder()
	p.ServeHTTP(rec4, httptest.NewRequest(http.MethodGet, "/catalog/rates", nil))
	if rec4.Body.String() != `{"rate":200}` {
		t.Fatalf("unexpected 4th shadow body: %s", rec4.Body.String())
	}

	deltas := tracker.FlushDeltas()
	if len(deltas) != 1 || deltas[0].ShadowMatch != 2 || deltas[0].ShadowMismatch != 1 {
		t.Fatalf("expected ShadowMatch=2 ShadowMismatch=1, got %+v", deltas)
	}
}

func TestProxyProactiveBackgroundRefreshDeduplication(t *testing.T) {
	var bodyVer atomic.Int32
	bodyVer.Store(1)
	var refreshCalls atomic.Int32
	refreshDone := make(chan struct{}, 4)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(schemas.InternalHeader) == schemas.InternalHeaderRefresh {
			refreshCalls.Add(1)
			time.Sleep(60 * time.Millisecond) // hold in-flight so concurrent hits hit sync.Map dedup
			defer func() {
				select {
				case refreshDone <- struct{}{}:
				default:
				}
			}()
		}
		if bodyVer.Load() == 1 {
			_, _ = w.Write([]byte(`{"v":1}`))
		} else {
			_, _ = w.Write([]byte(`{"v":2}`))
		}
	}))
	defer upstream.Close()

	var nowMu sync.Mutex
	curTime := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curTime
	}

	c := cache.NewCache(16, nil)
	c.SetNowFn(nowFn)

	rtr, _ := router.NewRouter("catalog", upstream.URL, nil)
	matcher, _ := rules.NewMatcher(nil, []schemas.CacheRule{
		{
			RuleID:                  "r-swr",
			Version:                 1,
			ServiceID:               "catalog",
			Method:                  "GET",
			PathPattern:             "/catalog/config",
			RouteTemplate:           "/catalog/config",
			TTLSeconds:              1, // tests 0.8s default refresh threshold (float truncation fix)
			EnableBackgroundRefresh: true,
			Phase:                   schemas.PhaseLive,
		},
	})
	tracker := telemetry.NewTracker()
	p := NewProxy(Options{
		ProxyID: "p-swr",
		Router:  rtr,
		Cache:   c,
		Matcher: matcher,
		Tracker: tracker,
		NowFn:   nowFn,
	})

	// Initial miss populates cache with v1 at t=0.
	rec1 := httptest.NewRecorder()
	p.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/catalog/config", nil))
	if rec1.Header().Get("X-CaaS-Cache") != "MISS" || rec1.Body.String() != `{"v":1}` {
		t.Fatalf("expected MISS with v1, got %q %s", rec1.Header().Get("X-CaaS-Cache"), rec1.Body.String())
	}

	// Advance clock to t+850ms (>= 80% of 1s TTL, still < 1s ExpiresAt).
	nowMu.Lock()
	curTime = curTime.Add(850 * time.Millisecond)
	nowMu.Unlock()
	bodyVer.Store(2)

	// Fire 5 concurrent hits -> all get instant HIT-L1 (v1), and ONLY ONE background refresh runs!
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/catalog/config", nil))
			if rec.Header().Get("X-CaaS-Cache") != "HIT-L1" {
				t.Errorf("expected HIT-L1 during SWR window, got %q", rec.Header().Get("X-CaaS-Cache"))
			}
		}()
	}
	wg.Wait()

	select {
	case <-refreshDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for background refresh")
	}
	// Allow goroutine to finish storing refreshed cache entry & tracker update.
	time.Sleep(30 * time.Millisecond)

	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 deduplicated background refresh, got %d", got)
	}

	// Next hit should now serve refreshed v2 from L1!
	recAfter := httptest.NewRecorder()
	p.ServeHTTP(recAfter, httptest.NewRequest(http.MethodGet, "/catalog/config", nil))
	if recAfter.Header().Get("X-CaaS-Cache") != "HIT-L1" || recAfter.Body.String() != `{"v":2}` {
		t.Fatalf("expected refreshed v2 from HIT-L1, got %q %s", recAfter.Header().Get("X-CaaS-Cache"), recAfter.Body.String())
	}

	// Because upstream changed before TTL elapsed, background refresh also records a canary mismatch drift signal.
	deltas := tracker.FlushDeltas()
	if len(deltas) != 1 || deltas[0].CanaryMismatch != 1 {
		t.Fatalf("expected 1 drift mismatch from early-changed background refresh, got %+v", deltas)
	}
}

func TestProxyExclusionsNoStoreInternalLoopAndPurgeEpoch(t *testing.T) {
	var upstreamCalls atomic.Int32
	var bodyVer atomic.Int32
	bodyVer.Store(1)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		if bodyVer.Load() == 1 {
			_, _ = w.Write([]byte("v1"))
		} else {
			_, _ = w.Write([]byte("v2"))
		}
	}))
	defer upstream.Close()

	rtr, _ := router.NewRouter("svc", upstream.URL, nil)
	matcher, _ := rules.NewMatcher(
		[]schemas.ExclusionRule{
			{Method: "*", PathPattern: "/auth/*"},
		},
		nil,
	)
	_ = matcher.UpdateDynamicRules([]schemas.CacheRule{
		{
			RuleID:        "r-purge",
			Version:       1,
			PurgeEpoch:    1,
			ServiceID:     "svc",
			Method:        "GET",
			PathPattern:   "/*",
			RouteTemplate: "/*",
			TTLSeconds:    60,
			Phase:         schemas.PhaseLive,
		},
	})

	sink := &captureSink{}
	disp := events.NewDispatcher(events.DispatcherOptions{
		ProxyID:       "p1",
		Sink:          sink,
		BatchSize:     1,
		FlushInterval: 20 * time.Millisecond,
	})
	defer disp.Close()

	p := NewProxy(Options{
		ProxyID:    "p1",
		Router:     rtr,
		Cache:      cache.NewCache(16, nil),
		Matcher:    matcher,
		Dispatcher: disp,
	})

	// 1. Excluded path bypasses cache and does NOT emit TrafficEvent.
	recEx := httptest.NewRecorder()
	p.ServeHTTP(recEx, httptest.NewRequest(http.MethodGet, "/auth/login", nil))
	if recEx.Header().Get("X-CaaS-Cache") != "EXCLUDED" {
		t.Fatalf("expected EXCLUDED header, got %q", recEx.Header().Get("X-CaaS-Cache"))
	}

	// 2. Live route caches v1 on 1st call, hits L1 on 2nd call.
	recMiss := httptest.NewRecorder()
	p.ServeHTTP(recMiss, httptest.NewRequest(http.MethodGet, "/items", nil))
	if recMiss.Header().Get("X-CaaS-Cache") != "MISS" || recMiss.Body.String() != "v1" {
		t.Fatalf("expected MISS v1, got %q %s", recMiss.Header().Get("X-CaaS-Cache"), recMiss.Body.String())
	}
	recHit := httptest.NewRecorder()
	p.ServeHTTP(recHit, httptest.NewRequest(http.MethodGet, "/items", nil))
	if recHit.Header().Get("X-CaaS-Cache") != "HIT-L1" || recHit.Body.String() != "v1" {
		t.Fatalf("expected HIT-L1 v1, got %q %s", recHit.Header().Get("X-CaaS-Cache"), recHit.Body.String())
	}

	// 3. Request with Cache-Control: no-store bypasses cache even when entry exists.
	bodyVer.Store(2)
	reqNoStore := httptest.NewRequest(http.MethodGet, "/items", nil)
	reqNoStore.Header.Add("Cache-Control", "max-age=0")
	reqNoStore.Header.Add("Cache-Control", "no-store")
	recNoStore := httptest.NewRecorder()
	p.ServeHTTP(recNoStore, reqNoStore)
	if recNoStore.Header().Get("X-CaaS-Cache") != "BYPASS" || recNoStore.Body.String() != "v2" {
		t.Fatalf("expected BYPASS v2 for Cache-Control: no-store, got %q %s", recNoStore.Header().Get("X-CaaS-Cache"), recNoStore.Body.String())
	}

	// 4. Incoming X-CaaS-Internal request bypasses Live cache (loop prevention) and emits NO event.
	reqInternal := httptest.NewRequest(http.MethodGet, "/items", nil)
	reqInternal.Header.Set(schemas.InternalHeader, schemas.InternalHeaderCanary)
	recInternal := httptest.NewRecorder()
	p.ServeHTTP(recInternal, reqInternal)
	if recInternal.Header().Get("X-CaaS-Cache") != "BYPASS" || recInternal.Body.String() != "v2" {
		t.Fatalf("expected X-CaaS-Internal to bypass cache and reach upstream, got %q %s", recInternal.Header().Get("X-CaaS-Cache"), recInternal.Body.String())
	}

	// Cached entry is still v1 before purge_epoch bump.
	recStillV1 := httptest.NewRecorder()
	p.ServeHTTP(recStillV1, httptest.NewRequest(http.MethodGet, "/items", nil))
	if recStillV1.Header().Get("X-CaaS-Cache") != "HIT-L1" || recStillV1.Body.String() != "v1" {
		t.Fatalf("expected cached v1 before purge, got %q %s", recStillV1.Header().Get("X-CaaS-Cache"), recStillV1.Body.String())
	}

	// 5. Increment purge_epoch -> instant O(1) cache invalidation!
	_ = matcher.UpdateDynamicRules([]schemas.CacheRule{
		{
			RuleID:        "r-purge",
			Version:       1,
			PurgeEpoch:    2,
			ServiceID:     "svc",
			Method:        "GET",
			PathPattern:   "/*",
			RouteTemplate: "/*",
			TTLSeconds:    60,
			Phase:         schemas.PhaseLive,
		},
	})
	recPurged := httptest.NewRecorder()
	p.ServeHTTP(recPurged, httptest.NewRequest(http.MethodGet, "/items", nil))
	if recPurged.Header().Get("X-CaaS-Cache") != "MISS" || recPurged.Body.String() != "v2" {
		t.Fatalf("expected MISS v2 after purge_epoch increment, got %q %s", recPurged.Header().Get("X-CaaS-Cache"), recPurged.Body.String())
	}

	_ = disp.Close()
	for _, ev := range sink.snapshot() {
		if ev.Path == "/auth/login" {
			t.Fatalf("excluded path must not emit TrafficEvent")
		}
	}
	// Events emitted: /items (miss v1), /items (no-store bypass), /items (miss v2 after purge) = 3.
	// Excluded (/auth/login) and X-CaaS-Internal must NOT emit events!
	if got := len(sink.snapshot()); got != 3 {
		t.Fatalf("expected exactly 3 TrafficEvents (excluding excluded & internal requests), got %d", got)
	}
}

func TestProxyNeverCachesSetCookiePrivateNoStoreOrOversized(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/cookie":
			w.Header().Set("Set-Cookie", "sid=123")
		case "/private":
			w.Header().Add("Cache-Control", "max-age=60")
			w.Header().Add("Cache-Control", "private")
		case "/nostore":
			w.Header().Set("Cache-Control", "no-store")
		case "/created":
			w.WriteHeader(http.StatusCreated)
		case "/large":
			_, _ = w.Write(bytes.Repeat([]byte("a"), 200))
			return
		}
		_, _ = w.Write([]byte("sensitive"))
	}))
	defer upstream.Close()

	rtr, _ := router.NewRouter("svc", upstream.URL, nil)
	matcher, _ := rules.NewMatcher(nil, []schemas.CacheRule{
		{RuleID: "r1", ServiceID: "svc", Method: "GET", PathPattern: "/*", TTLSeconds: 60, Phase: schemas.PhaseLive},
	})
	p := NewProxy(Options{
		ProxyID:      "p1",
		Router:       rtr,
		Cache:        cache.NewCache(16, nil),
		Matcher:      matcher,
		MaxBodyBytes: 100,
	})

	paths := []string{"/cookie", "/cookie", "/private", "/private", "/nostore", "/nostore", "/created", "/created", "/large", "/large"}
	for _, path := range paths {
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	}
	if calls.Load() != int32(len(paths)) {
		t.Fatalf("expected %d upstream calls (none cached), got %d", len(paths), calls.Load())
	}
}

func TestProxyListenPrivacyAndL2HitAndCacheKeyHeaders(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"locale":"` + r.Header.Get("Accept-Language") + `"}`))
	}))
	defer upstream.Close()

	rtr, _ := router.NewRouter("svc", upstream.URL, nil)
	matcher, _ := rules.NewMatcher(nil, []schemas.CacheRule{
		{
			RuleID:          "r-hdr",
			Version:         1,
			ServiceID:       "svc",
			Method:          "GET",
			PathPattern:     "/catalog/localized",
			RouteTemplate:   "/catalog/localized",
			CacheKeyHeaders: []string{"Accept-Language"},
			TTLSeconds:      60,
			Phase:           schemas.PhaseLive,
		},
	})

	sink := &captureSink{}
	disp := events.NewDispatcher(events.DispatcherOptions{
		ProxyID:       "p-priv",
		Sink:          sink,
		BatchSize:     1,
		FlushInterval: 20 * time.Millisecond,
	})
	defer disp.Close()

	l2 := &stubL2{data: make(map[string]cache.CachedResponse)}
	c1 := cache.NewCache(16, l2)
	c2 := cache.NewCache(16, l2) // second proxy instance sharing L2

	tracker := telemetry.NewTracker()
	p1 := NewProxy(Options{
		ProxyID:         "p-1",
		Router:          rtr,
		Cache:           c1,
		Matcher:         matcher,
		Dispatcher:      disp,
		Tracker:         tracker,
		AuthSalt:        "top-secret-salt",
		SensitiveFields: []string{"$.password"},
	})
	p2 := NewProxy(Options{
		ProxyID: "p-2",
		Router:  rtr,
		Cache:   c2,
		Matcher: matcher,
		Tracker: tracker,
	})

	// 1. Listen mode POST with sensitive JSON & auth headers -> stripped & hashed in TrafficEvent.
	reqPost := httptest.NewRequest(http.MethodPost, "/unmatched/login", strings.NewReader(`{"user":"bob","password":"secret-pw"}`))
	reqPost.Header.Set("Authorization", "Bearer raw-token")
	reqPost.Header.Set("X-Api-Key", "raw-key")
	reqPost.Header.Set("X-Custom", "visible")
	recPost := httptest.NewRecorder()
	p1.ServeHTTP(recPost, reqPost)
	if recPost.Header().Get("X-CaaS-Cache") != "BYPASS" {
		t.Fatalf("expected BYPASS in Listen mode, got %q", recPost.Header().Get("X-CaaS-Cache"))
	}

	// 2. CacheKeyHeaders variance: en-US vs tr-TR cached independently, and p2 hits L2!
	reqEN := httptest.NewRequest(http.MethodGet, "/catalog/localized", nil)
	reqEN.Header.Set("Accept-Language", "en-US")
	recEN := httptest.NewRecorder()
	p1.ServeHTTP(recEN, reqEN)
	if recEN.Header().Get("X-CaaS-Cache") != "MISS" || recEN.Body.String() != `{"locale":"en-US"}` {
		t.Fatalf("unexpected EN miss: %q %s", recEN.Header().Get("X-CaaS-Cache"), recEN.Body.String())
	}

	reqTR := httptest.NewRequest(http.MethodGet, "/catalog/localized", nil)
	reqTR.Header.Set("Accept-Language", "tr-TR")
	recTR := httptest.NewRecorder()
	p1.ServeHTTP(recTR, reqTR)
	if recTR.Header().Get("X-CaaS-Cache") != "MISS" || recTR.Body.String() != `{"locale":"tr-TR"}` {
		t.Fatalf("unexpected TR miss: %q %s", recTR.Header().Get("X-CaaS-Cache"), recTR.Body.String())
	}

	// Proxy 2 (empty L1, shared L2) gets HIT-L2 for en-US without calling upstream!
	reqEN2 := httptest.NewRequest(http.MethodGet, "/catalog/localized", nil)
	reqEN2.Header.Set("Accept-Language", "en-US")
	recEN2 := httptest.NewRecorder()
	p2.ServeHTTP(recEN2, reqEN2)
	if recEN2.Header().Get("X-CaaS-Cache") != "HIT-L2" || recEN2.Body.String() != `{"locale":"en-US"}` {
		t.Fatalf("expected HIT-L2 from shared L2, got %q %s", recEN2.Header().Get("X-CaaS-Cache"), recEN2.Body.String())
	}

	// Next call on p2 is now promoted to L1 -> HIT-L1.
	recEN3 := httptest.NewRecorder()
	p2.ServeHTTP(recEN3, reqEN2)
	if recEN3.Header().Get("X-CaaS-Cache") != "HIT-L1" {
		t.Fatalf("expected HIT-L1 after L2 promotion, got %q", recEN3.Header().Get("X-CaaS-Cache"))
	}

	_ = disp.Close()
	evs := sink.snapshot()
	if len(evs) < 1 {
		t.Fatalf("expected Listen TrafficEvent")
	}
	postEv := evs[0]
	if !postEv.HasAuthHeader || postEv.AuthFingerprint == "" {
		t.Fatalf("expected auth fingerprint on Listen event: %+v", postEv)
	}
	if _, ok := postEv.RequestHeaders["Authorization"]; ok {
		t.Fatalf("Authorization leaked into RequestHeaders")
	}
	if _, ok := postEv.RequestHeaders["X-Api-Key"]; ok {
		t.Fatalf("X-Api-Key leaked into RequestHeaders")
	}
	if strings.Contains(postEv.RequestBody, "secret-pw") {
		t.Fatalf("raw password leaked into RequestBody: %s", postEv.RequestBody)
	}

	deltas := tracker.FlushDeltas()
	expectedSaved := int64(2 * len(`{"locale":"en-US"}`))
	if len(deltas) != 1 || deltas[0].HitL2 != 1 || deltas[0].HitL1 != 1 || deltas[0].Miss != 2 ||
		deltas[0].BytesSaved != expectedSaved ||
		deltas[0].HitLatencyMS+deltas[0].MissLatencyMS != deltas[0].TotalLatencyMS ||
		deltas[0].RequestCount != 4 {
		t.Fatalf("expected HitL2=1 HitL1=1 Miss=2 BytesSaved=%d, got %+v", expectedSaved, deltas)
	}
}

func TestProxyLiveTelemetryHitMissLatencyAndBytesSaved(t *testing.T) {
	payload := strings.Repeat("x", 256)
	var return500 atomic.Bool

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(25 * time.Millisecond)
		if return500.Load() {
			http.Error(w, "upstream down", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(payload))
	}))
	defer upstream.Close()

	var nowMu sync.Mutex
	curTime := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curTime
	}

	l2 := &stubL2{data: make(map[string]cache.CachedResponse)}
	c1 := cache.NewCache(16, l2)
	c1.SetNowFn(nowFn)
	c2 := cache.NewCache(16, l2)
	c2.SetNowFn(nowFn)

	rtr, err := router.NewRouter("catalog", upstream.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	matcher, err := rules.NewMatcher(nil, []schemas.CacheRule{
		{
			RuleID:              "r-telemetry",
			Version:             1,
			ServiceID:           "catalog",
			Method:              "GET",
			PathPattern:         "/catalog/items",
			RouteTemplate:       "/catalog/items",
			TTLSeconds:          10,
			StaleIfErrorSeconds: 60,
			Phase:               schemas.PhaseLive,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	tracker := telemetry.NewTracker()
	p1 := NewProxy(Options{
		ProxyID: "p-1",
		Router:  rtr,
		Cache:   c1,
		Matcher: matcher,
		Tracker: tracker,
		NowFn:   nowFn,
	})
	p2 := NewProxy(Options{
		ProxyID: "p-2",
		Router:  rtr,
		Cache:   c2,
		Matcher: matcher,
		Tracker: tracker,
		NowFn:   nowFn,
	})

	// 1. Miss on p1 -> MissLatencyMS >= 20ms, BytesSaved == 0.
	recMiss := httptest.NewRecorder()
	p1.ServeHTTP(recMiss, httptest.NewRequest(http.MethodGet, "/catalog/items", nil))
	if recMiss.Code != 200 || recMiss.Header().Get("X-CaaS-Cache") != "MISS" {
		t.Fatalf("expected 200 MISS, got %d %q", recMiss.Code, recMiss.Header().Get("X-CaaS-Cache"))
	}
	missDeltas := tracker.FlushDeltas()
	if len(missDeltas) != 1 || missDeltas[0].Miss != 1 || missDeltas[0].MissLatencyMS < 20 ||
		missDeltas[0].HitLatencyMS != 0 || missDeltas[0].BytesSaved != 0 ||
		missDeltas[0].TotalLatencyMS != missDeltas[0].MissLatencyMS || missDeltas[0].RequestCount != 1 {
		t.Fatalf("unexpected miss telemetry delta: %+v", missDeltas)
	}

	// 2. Hit L2 on p2, then Hit L1 on p2 -> BytesSaved = 2 * len(payload), MissLatencyMS == 0.
	recL2 := httptest.NewRecorder()
	p2.ServeHTTP(recL2, httptest.NewRequest(http.MethodGet, "/catalog/items", nil))
	if recL2.Header().Get("X-CaaS-Cache") != "HIT-L2" {
		t.Fatalf("expected HIT-L2, got %q", recL2.Header().Get("X-CaaS-Cache"))
	}
	recL1 := httptest.NewRecorder()
	p2.ServeHTTP(recL1, httptest.NewRequest(http.MethodGet, "/catalog/items", nil))
	if recL1.Header().Get("X-CaaS-Cache") != "HIT-L1" {
		t.Fatalf("expected HIT-L1, got %q", recL1.Header().Get("X-CaaS-Cache"))
	}
	hitDeltas := tracker.FlushDeltas()
	if len(hitDeltas) != 1 || hitDeltas[0].HitL2 != 1 || hitDeltas[0].HitL1 != 1 ||
		hitDeltas[0].MissLatencyMS != 0 ||
		hitDeltas[0].BytesSaved != int64(2*len(payload)) ||
		hitDeltas[0].TotalLatencyMS != hitDeltas[0].HitLatencyMS || hitDeltas[0].RequestCount != 2 {
		t.Fatalf("unexpected hit telemetry delta: %+v", hitDeltas)
	}

	// 3. Advance clock past TTL (within StaleIfErrorSeconds) and fail upstream with 500 -> STALE.
	nowMu.Lock()
	curTime = curTime.Add(15 * time.Second)
	nowMu.Unlock()
	return500.Store(true)

	recStale500 := httptest.NewRecorder()
	p1.ServeHTTP(recStale500, httptest.NewRequest(http.MethodGet, "/catalog/items", nil))
	if recStale500.Code != 200 || recStale500.Header().Get("X-CaaS-Cache") != "STALE" {
		t.Fatalf("expected 200 STALE on 500, got %d %q", recStale500.Code, recStale500.Header().Get("X-CaaS-Cache"))
	}

	// 4. Close upstream (transport error) -> STALE fallback via err != nil path.
	upstream.Close()
	recStaleErr := httptest.NewRecorder()
	p1.ServeHTTP(recStaleErr, httptest.NewRequest(http.MethodGet, "/catalog/items", nil))
	if recStaleErr.Code != 200 || recStaleErr.Header().Get("X-CaaS-Cache") != "STALE" {
		t.Fatalf("expected 200 STALE on transport error, got %d %q", recStaleErr.Code, recStaleErr.Header().Get("X-CaaS-Cache"))
	}

	staleDeltas := tracker.FlushDeltas()
	if len(staleDeltas) != 1 || staleDeltas[0].Stale != 2 ||
		staleDeltas[0].MissLatencyMS != 0 ||
		staleDeltas[0].HitLatencyMS < 20 ||
		staleDeltas[0].BytesSaved != int64(2*len(payload)) ||
		staleDeltas[0].TotalLatencyMS != staleDeltas[0].HitLatencyMS || staleDeltas[0].RequestCount != 2 {
		t.Fatalf("unexpected stale telemetry delta: %+v", staleDeltas)
	}
}

func TestProxyPOSTBodyAndHeaderCaching(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		body, _ := io.ReadAll(r.Body)
		lang := r.Header.Get("Accept-Language")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Vary", "Accept-Language")
		_, _ = w.Write([]byte(fmt.Sprintf(`{"lang":%q,"echo":%q}`, lang, string(body))))
	}))
	defer upstream.Close()

	rtr, _ := router.NewRouter("catalog", upstream.URL, nil)
	matcher, _ := rules.NewMatcher(nil, []schemas.CacheRule{
		{
			RuleID:             "r-post-search",
			Version:            1,
			ServiceID:          "catalog",
			Method:             "POST",
			PathPattern:        "/catalog/search",
			RouteTemplate:      "/catalog/search",
			CacheKeyHeaders:    []string{"Accept-Language"},
			CacheKeyBodyFields: []string{"$.category", "$.q"},
			TTLSeconds:         60,
			Phase:              schemas.PhaseLive,
		},
	})

	p := NewProxy(Options{
		ProxyID: "p-post",
		Router:  rtr,
		Cache:   cache.NewCache(16, nil),
		Matcher: matcher,
	})

	doPost := func(lang, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/catalog/search", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Language", lang)
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, req)
		return rec
	}

	// 1. First request -> MISS
	r1 := doPost("en", `{"request_id":"req-1","category":"compute","q":"edge"}`)
	if r1.Header().Get("X-CaaS-Cache") != "MISS" {
		t.Fatalf("expected MISS on first POST, got %q", r1.Header().Get("X-CaaS-Cache"))
	}

	// 2. Same semantic fields (different key order & different request_id) + same header -> HIT-L1
	r2 := doPost("en", `{"q":"edge","request_id":"req-2","category":"compute"}`)
	if r2.Header().Get("X-CaaS-Cache") != "HIT-L1" {
		t.Fatalf("expected HIT-L1 on canonical-equivalent POST body, got %q", r2.Header().Get("X-CaaS-Cache"))
	}

	// 3. Different Accept-Language header -> MISS
	r3 := doPost("tr", `{"q":"edge","request_id":"req-3","category":"compute"}`)
	if r3.Header().Get("X-CaaS-Cache") != "MISS" {
		t.Fatalf("expected MISS when Accept-Language changes, got %q", r3.Header().Get("X-CaaS-Cache"))
	}

	// 4. Different body field -> MISS
	r4 := doPost("en", `{"q":"cache","request_id":"req-4","category":"storage"}`)
	if r4.Header().Get("X-CaaS-Cache") != "MISS" {
		t.Fatalf("expected MISS when body query changes, got %q", r4.Header().Get("X-CaaS-Cache"))
	}

	if got := upstreamCalls.Load(); got != 3 {
		t.Fatalf("expected 3 upstream calls (3 misses + 1 hit), got %d", got)
	}
}

func TestProxyIgnoredResponseHeadersInHashButKeptInCache(t *testing.T) {
	var seq atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := seq.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Date", "Thu, 10 Dec 2026 10:00:00 GMT")
		w.Header().Set("X-Request-Id", fmt.Sprintf("req-%d", n))
		w.Header().Set("X-Custom-Stable", "v1")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	rtr, err := router.NewRouter("catalog-api", upstream.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker := telemetry.NewTracker()

	// 1. Shadow rule WITHOUT X-Request-Id ignored -> changing X-Request-Id causes shadow mismatch.
	matcher, err := rules.NewMatcher(nil, []schemas.CacheRule{
		{
			RuleID:        "r-shadow-hdr",
			Version:       1,
			ServiceID:     "catalog-api",
			Method:        "GET",
			PathPattern:   "/catalog/hdr-test",
			RouteTemplate: "/catalog/hdr-test",
			TTLSeconds:    60,
			Phase:         schemas.PhaseShadow,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	p := NewProxy(Options{
		ProxyID: "p-hdr",
		Router:  rtr,
		Cache:   cache.NewCache(16, nil),
		Matcher: matcher,
		Tracker: tracker,
	})

	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/catalog/hdr-test", nil))
	}
	deltas := tracker.FlushDeltas()
	if len(deltas) != 1 || deltas[0].ShadowMismatch != 1 {
		t.Fatalf("expected 1 shadow mismatch when X-Request-Id is not ignored, got %+v", deltas)
	}

	// 2. Now ignore X-Request-Id at proxy level -> shadow comparison matches AND cached response still keeps X-Request-Id!
	p.SetIgnoredResponseHeaders([]string{"X-Request-Id"})
	p.cache.Flush(context.Background())

	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/catalog/hdr-test", nil))
	}
	deltas = tracker.FlushDeltas()
	if len(deltas) != 1 || deltas[0].ShadowMatch != 1 || deltas[0].ShadowMismatch != 0 {
		t.Fatalf("expected 1 shadow match when X-Request-Id is ignored, got %+v", deltas)
	}

	// 3. In Live mode with ignored header, cached response MUST still return X-Request-Id to the client.
	if err := matcher.UpdateDynamicRules([]schemas.CacheRule{
		{
			RuleID:                 "r-live-hdr",
			Version:                1,
			ServiceID:              "catalog-api",
			Method:                 "GET",
			PathPattern:            "/catalog/live-hdr",
			RouteTemplate:          "/catalog/live-hdr",
			TTLSeconds:             60,
			Phase:                  schemas.PhaseLive,
			IgnoredResponseHeaders: []string{"X-Request-Id"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	missRec := httptest.NewRecorder()
	p.ServeHTTP(missRec, httptest.NewRequest(http.MethodGet, "/catalog/live-hdr", nil))
	if missRec.Header().Get("X-CaaS-Cache") != "MISS" {
		t.Fatalf("expected MISS, got %q", missRec.Header().Get("X-CaaS-Cache"))
	}
	cachedReqID := missRec.Header().Get("X-Request-Id")
	if cachedReqID == "" {
		t.Fatalf("expected X-Request-Id to be present on MISS")
	}

	hitRec := httptest.NewRecorder()
	p.ServeHTTP(hitRec, httptest.NewRequest(http.MethodGet, "/catalog/live-hdr", nil))
	if hitRec.Header().Get("X-CaaS-Cache") != "HIT-L1" {
		t.Fatalf("expected HIT-L1, got %q", hitRec.Header().Get("X-CaaS-Cache"))
	}
	if hitRec.Header().Get("X-Request-Id") != cachedReqID {
		t.Fatalf("expected ignored header X-Request-Id=%q to stay in cache and be served on HIT, got %q", cachedReqID, hitRec.Header().Get("X-Request-Id"))
	}
}
