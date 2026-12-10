package analyzer

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"caas-cp/config"
	"caas-cp/store"
	"caas-shared/schemas"
)

func newTestAnalyzer(t *testing.T, mod func(*config.AnalyzerConfig)) (*Analyzer, store.Repository) {
	t.Helper()
	repo, err := store.NewSQLiteStore(filepath.Join(t.TempDir(), "analyzer.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })

	cfg := config.DefaultConfig().Analyzer
	if mod != nil {
		mod(&cfg)
	}
	return New(cfg, repo), repo
}

func TestAnalyzerAllSixTrafficArchetypes(t *testing.T) {
	ctx := context.Background()
	eng, repo := newTestAnalyzer(t, nil)
	base := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	// 1. Static slow endpoint: GET /catalog/config (150ms, never changes over 120s)
	var batch []schemas.TrafficEvent
	for i := 0; i < 40; i++ {
		batch = append(batch, schemas.TrafficEvent{
			ServiceID:      "catalog-api",
			Method:         "GET",
			Path:           "/catalog/config",
			Timestamp:      base.Add(time.Duration(i*3) * time.Second),
			ResponseStatus: 200,
			ResponseHash:   "hash-config-static",
			ResponseSize:   1024,
			LatencyMS:      150,
		})
	}

	// 2. Periodic change endpoint: GET /catalog/rates (changes every 45s over 180s, 200ms)
	for i := 0; i < 90; i++ {
		ts := base.Add(time.Duration(i*2) * time.Second)
		bucket := (i * 2) / 45
		batch = append(batch, schemas.TrafficEvent{
			ServiceID:      "catalog-api",
			Method:         "GET",
			Path:           "/catalog/rates",
			Timestamp:      ts,
			ResponseStatus: 200,
			ResponseHash:   fmt.Sprintf("hash-rates-b%d", bucket),
			ResponseSize:   2048,
			LatencyMS:      200,
		})
	}

	// 3. Parameterized endpoint: GET /catalog/products/{id} (10 products, each hit every 10s & stable ~90s, 180ms)
	for sec := 0; sec < 200; sec++ {
		prodID := sec%10 + 1
		bucket := sec / 90
		batch = append(batch, schemas.TrafficEvent{
			ServiceID:      "catalog-api",
			Method:         "GET",
			Path:           fmt.Sprintf("/catalog/products/%d", prodID),
			Timestamp:      base.Add(time.Duration(sec) * time.Second),
			ResponseStatus: 200,
			ResponseHash:   fmt.Sprintf("hash-prod-%d-b%d", prodID, bucket),
			ResponseSize:   1500,
			LatencyMS:      180,
		})
	}

	// 4. Shared behind auth: GET /catalog/featured (4 distinct users, same hash!)
	users := []string{"auth-alice", "auth-bob", "auth-charlie", "auth-dave"}
	for i := 0; i < 32; i++ {
		batch = append(batch, schemas.TrafficEvent{
			ServiceID:       "catalog-api",
			Method:          "GET",
			Path:            "/catalog/featured",
			Timestamp:       base.Add(time.Duration(i*2) * time.Second),
			HasAuthHeader:   true,
			AuthFingerprint: users[i%len(users)],
			ResponseStatus:  200,
			ResponseHash:    "hash-featured-shared",
			ResponseSize:    4096,
			LatencyMS:       130,
		})
	}

	// 5. Personalized private: GET /users/me (4 distinct users, different hash per user -> MUST BE BLOCKED!)
	for i := 0; i < 32; i++ {
		u := users[i%len(users)]
		batch = append(batch, schemas.TrafficEvent{
			ServiceID:       "users-api",
			Method:          "GET",
			Path:            "/users/me",
			Timestamp:       base.Add(time.Duration(i*2) * time.Second),
			HasAuthHeader:   true,
			AuthFingerprint: u,
			ResponseStatus:  200,
			ResponseHash:    "hash-profile-" + u,
			ResponseSize:    512,
			LatencyMS:       80,
		})
	}

	// 6. Volatile: GET /live/ticker (changes every single request -> MUST NOT BE SUGGESTED!)
	for i := 0; i < 40; i++ {
		batch = append(batch, schemas.TrafficEvent{
			ServiceID:      "live-api",
			Method:         "GET",
			Path:           "/live/ticker",
			Timestamp:      base.Add(time.Duration(i*2) * time.Second),
			ResponseStatus: 200,
			ResponseHash:   fmt.Sprintf("hash-ticker-nonce-%d", i),
			ResponseSize:   256,
			LatencyMS:      40,
		})
	}

	if _, err := eng.IngestBatch(ctx, batch, "http"); err != nil {
		t.Fatalf("IngestBatch failed: %v", err)
	}
	if err := eng.Checkpoint(ctx); err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}

	// Verify discovered endpoints count = 6
	eps, err := repo.ListEndpoints(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 6 {
		t.Fatalf("expected 6 discovered route templates, got %d: %+v", len(eps), eps)
	}

	epByRoute := make(map[string]schemas.EndpointProfile)
	for _, ep := range eps {
		epByRoute[ep.RouteTemplate] = ep
	}

	// Verify Suggestions: exactly 4 suggested (config, rates, products/{id}, featured), 0 for /users/me & /live/ticker!
	sugs, err := repo.ListSuggestions(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	sugByRoute := make(map[string]schemas.Suggestion)
	for _, s := range sugs {
		sugByRoute[s.RouteTemplate] = s
	}

	// Archetype 1: Static slow
	cfgSug, ok := sugByRoute["/catalog/config"]
	if !ok {
		t.Fatalf("expected suggestion for /catalog/config")
	}
	if cfgSug.SuggestedTTLSeconds < 30 || !cfgSug.EnableBackgroundRefresh || cfgSug.SimulatedHitRate < 0.90 || cfgSug.SimulatedStalenessRate > 0.01 {
		t.Fatalf("unexpected static slow suggestion: %+v", cfgSug)
	}
	if samples := eng.StabilitySamples(cfgSug.EndpointID); len(samples) == 0 {
		t.Fatalf("expected checkpointed right-censored stability samples for static endpoint")
	}

	// Archetype 2: Periodic change (~45s -> TTL 15..30s)
	ratesSug, ok := sugByRoute["/catalog/rates"]
	if !ok {
		t.Fatalf("expected suggestion for /catalog/rates")
	}
	if ratesSug.SuggestedTTLSeconds < 15 || ratesSug.SuggestedTTLSeconds > 30 || !ratesSug.EnableBackgroundRefresh {
		t.Fatalf("expected 15-30s TTL + SWR for 45s periodic endpoint, got %+v", ratesSug)
	}
	if samples := eng.StabilitySamples(ratesSug.EndpointID); len(samples) == 0 {
		t.Fatalf("expected stability samples for periodic endpoint")
	}

	// Archetype 3: Parameterized /catalog/products/{id}
	prodSug, ok := sugByRoute["/catalog/products/{id}"]
	if !ok {
		t.Fatalf("expected parameterized suggestion for /catalog/products/{id}")
	}
	if prodSug.PathPattern != "~^/catalog/products/[^/]+$" {
		t.Fatalf("unexpected regex path_pattern: %q", prodSug.PathPattern)
	}
	if epByRoute["/catalog/products/{id}"].DistinctKeys != 10 {
		t.Fatalf("expected 10 distinct concrete keys, got %d", epByRoute["/catalog/products/{id}"].DistinctKeys)
	}
	if prodSug.SuggestedTTLSeconds < 30 || prodSug.SuggestedTTLSeconds > 60 {
		t.Fatalf("expected 30-60s TTL for 90s parameterized endpoint, got %+v", prodSug)
	}

	// Archetype 4: Shared behind auth
	featSug, ok := sugByRoute["/catalog/featured"]
	if !ok {
		t.Fatalf("expected suggestion for shared-behind-auth /catalog/featured")
	}
	if featSug.AuthSafety != schemas.AuthSafetySharedBehindAuth {
		t.Fatalf("expected shared_behind_auth, got %q", featSug.AuthSafety)
	}

	// Archetype 5: Personalized private MUST BE BLOCKED
	usersEP := epByRoute["/users/me"]
	if usersEP.AuthSafety != schemas.AuthSafetyPersonalized || usersEP.BlockReason == "" {
		t.Fatalf("expected personalized_private + block_reason for /users/me, got %+v", usersEP)
	}
	if _, exists := sugByRoute["/users/me"]; exists {
		t.Fatalf("personalized endpoint /users/me MUST NOT generate a cache suggestion!")
	}

	// Archetype 6: Volatile MUST NOT BE SUGGESTED
	tickerEP := epByRoute["/live/ticker"]
	if tickerEP.BlockReason == "" {
		t.Fatalf("expected volatile block_reason for /live/ticker, got %+v", tickerEP)
	}
	if _, exists := sugByRoute["/live/ticker"]; exists {
		t.Fatalf("volatile endpoint /live/ticker MUST NOT generate a cache suggestion!")
	}
}

func TestAnalyzerSafetyGatesAndAutoShadow(t *testing.T) {
	ctx := context.Background()
	var autoShadowed []string
	eng, repo := newTestAnalyzer(t, func(cfg *config.AnalyzerConfig) {
		cfg.AutoShadow = true
		cfg.MinDistinctAuth = 3
	})
	eng.SetAutoShadowHook(func(_ context.Context, s schemas.Suggestion) {
		autoShadowed = append(autoShadowed, s.RouteTemplate)
	})

	base := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
	var batch []schemas.TrafficEvent

	// 1. Explicit no-cache (Set-Cookie + Cache-Control: private, no-store) -> BLOCKED
	for i := 0; i < 20; i++ {
		batch = append(batch, schemas.TrafficEvent{
			ServiceID:        "auth-api",
			Method:           "GET",
			Path:             "/auth/session",
			Timestamp:        base.Add(time.Duration(i*2) * time.Second),
			ResponseStatus:   200,
			ResponseHash:     "hash-session",
			HasSetCookie:     true,
			ResponseCacheCtl: "private, no-store",
			LatencyMS:        100,
		})
	}

	// 2. Unverified auth (only 1 distinct user < min_distinct_auth=3) -> HELD
	for i := 0; i < 20; i++ {
		batch = append(batch, schemas.TrafficEvent{
			ServiceID:       "catalog-api",
			Method:          "GET",
			Path:            "/catalog/vip",
			Timestamp:       base.Add(time.Duration(i*2) * time.Second),
			HasAuthHeader:   true,
			AuthFingerprint: "only-one-user",
			ResponseStatus:  200,
			ResponseHash:    "hash-vip",
			LatencyMS:       120,
		})
	}

	// 3. Volatile POST endpoint (unique hash every request) -> BLOCKED as volatile
	for i := 0; i < 20; i++ {
		batch = append(batch, schemas.TrafficEvent{
			ServiceID:      "orders-api",
			Method:         "POST",
			Path:           "/orders/create",
			Timestamp:      base.Add(time.Duration(i*2) * time.Second),
			ResponseStatus: 200,
			ResponseHash:   fmt.Sprintf("order-hash-%d", i),
			LatencyMS:      100,
		})
	}

	// 4. Clean public endpoint -> SUGGESTED + AUTO-SHADOW triggered exactly once
	for i := 0; i < 20; i++ {
		batch = append(batch, schemas.TrafficEvent{
			ServiceID:      "catalog-api",
			Method:         "GET",
			Path:           "/catalog/public-info",
			Timestamp:      base.Add(time.Duration(i*2) * time.Second),
			ResponseStatus: 200,
			ResponseHash:   "hash-pub",
			LatencyMS:      120,
		})
	}

	if _, err := eng.IngestBatch(ctx, batch, "http"); err != nil {
		t.Fatal(err)
	}
	// Ingest a second batch for the public endpoint to confirm auto-shadow doesn't double-fire.
	if _, err := eng.IngestBatch(ctx, []schemas.TrafficEvent{{
		ServiceID:      "catalog-api",
		Method:         "GET",
		Path:           "/catalog/public-info",
		Timestamp:      base.Add(45 * time.Second),
		ResponseStatus: 200,
		ResponseHash:   "hash-pub",
		LatencyMS:      120,
	}}, "http"); err != nil {
		t.Fatal(err)
	}

	sugs, err := repo.ListSuggestions(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(sugs) != 1 || sugs[0].RouteTemplate != "/catalog/public-info" {
		t.Fatalf("expected ONLY /catalog/public-info suggestion, got %+v", sugs)
	}
	if len(autoShadowed) != 1 || autoShadowed[0] != "/catalog/public-info" {
		t.Fatalf("expected auto-shadow hook fired once for /catalog/public-info, got %+v", autoShadowed)
	}

	epSession, _ := repo.GetEndpoint(ctx, EndpointID("auth-api", "GET", "/auth/session"))
	if epSession == nil || epSession.AuthSafety != schemas.AuthSafetyExplicitNoCache {
		t.Fatalf("expected explicit_no_cache for /auth/session, got %+v", epSession)
	}

	epVIP, _ := repo.GetEndpoint(ctx, EndpointID("catalog-api", "GET", "/catalog/vip"))
	if epVIP == nil || epVIP.AuthSafety != schemas.AuthSafetyUnverified {
		t.Fatalf("expected unverified_auth for /catalog/vip, got %+v", epVIP)
	}
}

func TestAnalyzerPOSTWithBodyAndHeaderVariance(t *testing.T) {
	ctx := context.Background()
	eng, repo := newTestAnalyzer(t, func(cfg *config.AnalyzerConfig) {
		cfg.MinRequests = 12
		cfg.MinObservationSeconds = 10
		cfg.MinDistinctAuth = 2
		cfg.SafetyFactor = 0.7
	})

	base := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
	bodies := []string{
		`{"category":"compute","limit":10}`,
		`{"category":"storage","limit":10}`,
	}
	langs := []string{"en", "tr"}

	var batch []schemas.TrafficEvent
	for i := 0; i < 24; i++ {
		b := bodies[i%len(bodies)]
		lang := langs[(i/len(bodies))%len(langs)]
		// Response hash depends deterministically on (body, Accept-Language), not on X-Request-Id.
		respHash := fmt.Sprintf("resp-%d-%s", i%len(bodies), lang)
		batch = append(batch, schemas.TrafficEvent{
			ServiceID:      "catalog-api",
			Method:         "POST",
			Path:           "/catalog/search",
			Timestamp:      base.Add(time.Duration(i*2) * time.Second),
			RequestBody:    b,
			RequestHeaders: map[string]string{
				"Accept-Language": lang,
				"X-Request-Id":    fmt.Sprintf("req-%d", i),
				"User-Agent":      "demo-client/1.0",
			},
			ResponseStatus: 200,
			ResponseHash:   respHash,
			LatencyMS:      135,
		})
	}

	if _, err := eng.IngestBatch(ctx, batch, "http"); err != nil {
		t.Fatal(err)
	}

	epID := EndpointID("catalog-api", "POST", "/catalog/search")
	ep, err := repo.GetEndpoint(ctx, epID)
	if err != nil {
		t.Fatalf("expected POST /catalog/search endpoint profile: %v", err)
	}
	if !ep.HasRequestBody {
		t.Fatalf("expected HasRequestBody=true on POST /catalog/search")
	}
	if len(ep.DetectedVaryHeaders) != 1 || ep.DetectedVaryHeaders[0] != "Accept-Language" {
		t.Fatalf("expected DetectedVaryHeaders=[Accept-Language], got %+v", ep.DetectedVaryHeaders)
	}

	sug, err := repo.GetSuggestionByEndpoint(ctx, epID)
	if err != nil {
		t.Fatalf("expected suggestion for POST /catalog/search: %v", err)
	}
	if sug.Method != "POST" {
		t.Fatalf("expected suggestion method POST, got %q", sug.Method)
	}
	if len(sug.CacheKeyHeaders) != 1 || sug.CacheKeyHeaders[0] != "Accept-Language" {
		t.Fatalf("expected suggestion CacheKeyHeaders=[Accept-Language], got %+v", sug.CacheKeyHeaders)
	}
	if sug.IncludeRequestBody == nil || !*sug.IncludeRequestBody {
		t.Fatalf("expected suggestion IncludeRequestBody=true")
	}
	if sug.SuggestedTTLSeconds < 5 {
		t.Fatalf("expected positive SuggestedTTLSeconds, got %d", sug.SuggestedTTLSeconds)
	}
}

func TestAnalyzerPOSTFeaturedQueryPartialBodyAuthSafety(t *testing.T) {
	ctx := context.Background()
	eng, repo := newTestAnalyzer(t, func(cfg *config.AnalyzerConfig) {
		cfg.MinRequests = 12
		cfg.MinObservationSeconds = 10
		cfg.MinDistinctAuth = 2
		cfg.SafetyFactor = 0.7
	})

	base := time.Date(2026, 12, 8, 1, 20, 0, 0, time.UTC)
	users := []string{"fp-alice", "fp-bob", "fp-charlie", "fp-dave"}
	categories := []string{"compute", "storage"}
	regions := []string{"us-east", "eu-central"}

	var batch []schemas.TrafficEvent
	for i := 0; i < 32; i++ {
		cat := categories[i%len(categories)]
		reg := regions[(i/len(categories))%len(regions)]
		lim := 3
		user := users[(i+i/4)%len(users)]

		var body string
		if i%2 == 0 {
			body = fmt.Sprintf(
				`{"category":%q,"region":%q,"limit":%d,"request_id":"req-%d","client_timestamp":"2026-12-08T01:20:%02dZ","trace_note":"note-%d"}`,
				cat, reg, lim, i, i%60, i,
			)
		} else {
			body = fmt.Sprintf(
				`{"limit":%d,"trace_note":"note-%d","region":%q,"request_id":"req-%d","category":%q,"client_timestamp":"2026-12-08T01:20:%02dZ"}`,
				lim, i, reg, i, cat, i%60,
			)
		}

		// Response depends ONLY on (category, region, limit) — shared across all users!
		respHash := fmt.Sprintf("featured-%s-%s-%d", cat, reg, lim)
		batch = append(batch, schemas.TrafficEvent{
			ServiceID:       "catalog-api",
			Method:          "POST",
			Path:            "/catalog/featured/query",
			Timestamp:       base.Add(time.Duration(i*2) * time.Second),
			HasAuthHeader:   true,
			AuthFingerprint: user,
			RequestBody:     body,
			ResponseStatus:  200,
			ResponseHash:    respHash,
			LatencyMS:       130,
		})
	}

	if _, err := eng.IngestBatch(ctx, batch, "http"); err != nil {
		t.Fatal(err)
	}

	epID := EndpointID("catalog-api", "POST", "/catalog/featured/query")
	ep, err := repo.GetEndpoint(ctx, epID)
	if err != nil {
		t.Fatalf("expected endpoint profile: %v", err)
	}
	if ep.AuthSafety != schemas.AuthSafetySharedBehindAuth {
		t.Fatalf("expected auth_safety=shared_behind_auth, got %q (note: %s, block: %s)", ep.AuthSafety, ep.AuthSafetyNote, ep.BlockReason)
	}

	sug, err := repo.GetSuggestionByEndpoint(ctx, epID)
	if err != nil {
		t.Fatalf("expected suggestion for POST /catalog/featured/query: %v", err)
	}
	wantFields := []string{"$.category", "$.limit", "$.region"}
	if !equalStringSlices(sug.CacheKeyBodyFields, wantFields) {
		t.Fatalf("expected CacheKeyBodyFields=%v, got %v", wantFields, sug.CacheKeyBodyFields)
	}
	if sug.SuggestedTTLSeconds < 5 {
		t.Fatalf("expected positive SuggestedTTLSeconds, got %d", sug.SuggestedTTLSeconds)
	}
}

func TestAnalyzerSuggestsVolatileResponseHeaders(t *testing.T) {
	ctx := context.Background()
	repo, err := store.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	if err := repo.Init(ctx); err != nil {
		t.Fatal(err)
	}

	eng := New(config.AnalyzerConfig{
		MinRequests:           10,
		MinObservationSeconds: 5,
	}, repo)

	base := time.Now().UTC().Add(-30 * time.Second)
	var batch []schemas.TrafficEvent
	for i := 0; i < 15; i++ {
		batch = append(batch, schemas.TrafficEvent{
			ServiceID:        "catalog-api",
			ProxyID:          "proxy-hdr-obs",
			Method:           "GET",
			Path:             "/catalog/volatile-headers",
			Timestamp:        base.Add(time.Duration(i*2) * time.Second),
			ResponseStatus:   200,
			ResponseHash:     "stable-effective-hash",
			ResponseBodyHash: "identical-body-hash",
			ResponseHeaders: map[string]string{
				"Content-Type": "application/json",
				"X-Region":     "eu-central",
				"Date":         fmt.Sprintf("Thu, 10 Dec 2026 10:00:%02d GMT", i),
				"X-Request-Id": fmt.Sprintf("req-%d", i),
			},
			LatencyMS: 80,
		})
	}

	if _, err := eng.IngestBatch(ctx, batch, "http"); err != nil {
		t.Fatal(err)
	}

	epID := EndpointID("catalog-api", "GET", "/catalog/volatile-headers")
	ep, err := repo.GetEndpoint(ctx, epID)
	if err != nil {
		t.Fatalf("expected endpoint profile: %v", err)
	}
	wantSuggested := []string{"Date", "X-Request-Id"}
	if !equalStringSlices(ep.SuggestedIgnoredResponseHeaders, wantSuggested) {
		t.Fatalf("expected SuggestedIgnoredResponseHeaders=%v, got %v", wantSuggested, ep.SuggestedIgnoredResponseHeaders)
	}

	sug, err := repo.GetSuggestionByEndpoint(ctx, epID)
	if err != nil {
		t.Fatalf("expected suggestion: %v", err)
	}
	if !equalStringSlices(sug.IgnoredResponseHeaders, wantSuggested) {
		t.Fatalf("expected Suggestion.IgnoredResponseHeaders=%v, got %v", wantSuggested, sug.IgnoredResponseHeaders)
	}

	diag := eng.DetailDiagnostics(epID)
	if len(diag.ObservedResponseHeaders) != 4 {
		t.Fatalf("expected 4 observed response headers, got %+v", diag.ObservedResponseHeaders)
	}
	// Sorted by ChangeRate descending: Date (1.0), X-Request-Id (1.0), Content-Type (0.0), X-Region (0.0)
	if diag.ObservedResponseHeaders[0].ChangeRate != 1.0 || !diag.ObservedResponseHeaders[0].SuggestedIgnore {
		t.Fatalf("expected top header change_rate=1.0 suggested=true, got %+v", diag.ObservedResponseHeaders[0])
	}
	if diag.ObservedResponseHeaders[3].ChangeRate != 0.0 || diag.ObservedResponseHeaders[3].SuggestedIgnore {
		t.Fatalf("expected stable header change_rate=0.0 suggested=false, got %+v", diag.ObservedResponseHeaders[3])
	}

	proxyHdrs := eng.ObservedResponseHeadersForProxy("proxy-hdr-obs")
	if len(proxyHdrs) != 4 {
		t.Fatalf("expected 4 proxy-aggregated observed response headers, got %+v", proxyHdrs)
	}
	if proxyHdrs[0].ChangeRate != 1.0 || proxyHdrs[3].ChangeRate != 0.0 {
		t.Fatalf("unexpected proxy header change rates: %+v", proxyHdrs)
	}
}
