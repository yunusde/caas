package lifecycle

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"caas-cp/config"
	"caas-cp/store"
	"caas-shared/schemas"
)

func newTestManager(t *testing.T) (*Manager, store.Repository) {
	t.Helper()
	repo, err := store.NewSQLiteStore(filepath.Join(t.TempDir(), "lifecycle.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })

	mgr := NewManager(repo, config.CircuitBreakerConfig{
		MinCanarySamples:    8,
		DefaultMaxDriftRate: 0.05,
		WindowSeconds:       300,
	})
	return mgr, repo
}

func TestLifecycleStateMachineSSEAndPurge(t *testing.T) {
	ctx := context.Background()
	mgr, repo := newTestManager(t)

	// Subscribe SSE listener.
	ch, unsub := mgr.Subscribe("proxy-edge-1")
	defer unsub()

	if mgr.ConnectedProxies() != 1 {
		t.Fatalf("expected 1 connected proxy, got %d", mgr.ConnectedProxies())
	}

	// Seed a pending suggestion.
	now := time.Now().UTC()
	sug := schemas.Suggestion{
		ID:                      "sug_rates",
		EndpointID:              "ep_rates",
		ServiceID:               "catalog-api",
		Method:                  "GET",
		RouteTemplate:           "/catalog/rates",
		PathPattern:             "/catalog/rates",
		SuggestedTTLSeconds:     30,
		EnableBackgroundRefresh: true,
		RefreshIntervalSeconds:  24,
		AuthSafety:              schemas.AuthSafetyPublic,
		Status:                  schemas.SuggestionPending,
		CreatedAt:               now,
		UpdatedAt:               now,
	}
	if err := repo.UpsertSuggestion(ctx, sug); err != nil {
		t.Fatal(err)
	}

	// 1. Suggestion -> Shadow with TTL override
	ttlOverride := 25
	rws, err := mgr.ShadowFromSuggestion(ctx, sug.ID, schemas.ShadowSuggestionRequest{
		TTLSeconds: &ttlOverride,
	})
	if err != nil {
		t.Fatalf("ShadowFromSuggestion failed: %v", err)
	}
	if rws.Rule.Phase != schemas.PhaseShadow || rws.Rule.TTLSeconds != 25 || rws.Rule.PurgeEpoch != 1 {
		t.Fatalf("unexpected shadow rule: %+v", rws.Rule)
	}
	ev := <-ch
	if ev.Type != "ruleset_updated" || ev.RulesetVersion != 1 {
		t.Fatalf("unexpected SSE event after shadow: %+v", ev)
	}

	// 2. Shadow -> Live
	rws, err = mgr.PromoteRule(ctx, rws.Rule.RuleID)
	if err != nil {
		t.Fatalf("PromoteRule failed: %v", err)
	}
	if rws.Rule.Phase != schemas.PhaseLive {
		t.Fatalf("expected live phase, got %s", rws.Rule.Phase)
	}
	ev = <-ch
	if ev.Type != "ruleset_updated" || ev.RulesetVersion != 2 {
		t.Fatalf("unexpected SSE event after promote: %+v", ev)
	}

	// 3. Purge increments purge_epoch and emits "purge" SSE event
	purgeResp, err := mgr.PurgeRule(ctx, rws.Rule.RuleID)
	if err != nil {
		t.Fatalf("PurgeRule failed: %v", err)
	}
	if purgeResp.PurgeEpoch != 2 || purgeResp.RulesetVersion != 3 {
		t.Fatalf("unexpected purge response: %+v", purgeResp)
	}
	ev = <-ch
	if ev.Type != "purge" || ev.RulesetVersion != 3 {
		t.Fatalf("expected purge SSE event, got %+v", ev)
	}

	// 4. Rollback -> paused
	rws, err = mgr.RollbackRule(ctx, rws.Rule.RuleID, schemas.RollbackRuleRequest{
		TargetPhase: schemas.PhasePaused,
		Reason:      "maintenance",
	})
	if err != nil {
		t.Fatalf("RollbackRule failed: %v", err)
	}
	if rws.Rule.Phase != schemas.PhasePaused || rws.Rule.StatusReason != "maintenance" {
		t.Fatalf("unexpected rollback rule: %+v", rws.Rule)
	}
	<-ch

	// 5. Delete rule
	if err := mgr.DeleteRule(ctx, rws.Rule.RuleID); err != nil {
		t.Fatalf("DeleteRule failed: %v", err)
	}
	ev = <-ch
	if ev.RulesetVersion != 5 {
		t.Fatalf("expected ruleset_version 5 after delete, got %d", ev.RulesetVersion)
	}
}

func TestCircuitBreakerAutoDemotionOnCanaryDrift(t *testing.T) {
	ctx := context.Background()
	mgr, repo := newTestManager(t)

	ch, unsub := mgr.Subscribe("proxy-1")
	defer unsub()

	// Create a live rule with max_drift_rate = 0.05.
	rws, err := mgr.CreateRule(ctx, schemas.CreateRuleRequest{
		ServiceID:        "catalog-api",
		Method:           "GET",
		PathPattern:      "/catalog/rates",
		RouteTemplate:    "/catalog/rates",
		TTLSeconds:       30,
		CanarySampleRate: 0.05,
		MaxDriftRate:     0.05,
		Phase:            schemas.PhaseLive,
	})
	if err != nil {
		t.Fatal(err)
	}
	<-ch // drain create event

	// Step A: Below min_canary_samples (5 mismatches < 8) -> must NOT trip yet.
	syncResp, err := mgr.HandleProxySync(ctx, schemas.SyncRequest{
		ProxyID:               "proxy-1",
		CurrentRulesetVersion: 1,
		TelemetryDeltas: []schemas.RuleTelemetryDelta{
			{
				RuleID:         rws.Rule.RuleID,
				ServiceID:      "catalog-api",
				RouteTemplate:  "/catalog/rates",
				CanaryMatch:    0,
				CanaryMismatch: 5,
				HitL1:          100,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if syncResp.Changed {
		t.Fatalf("expected no demotion below min_canary_samples, got changed=true")
	}

	// Step B: 4 more canary samples (1 match, 3 mismatches -> total 1 match + 8 mismatch = 9 samples, 88.9% drift > 5%) -> MUST TRIP!
	syncResp, err = mgr.HandleProxySync(ctx, schemas.SyncRequest{
		ProxyID:               "proxy-1",
		CurrentRulesetVersion: 1,
		TelemetryDeltas: []schemas.RuleTelemetryDelta{
			{
				RuleID:         rws.Rule.RuleID,
				ServiceID:      "catalog-api",
				RouteTemplate:  "/catalog/rates",
				CanaryMatch:    1,
				CanaryMismatch: 3,
				HitL1:          80,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !syncResp.Changed || syncResp.RulesetVersion != 2 {
		t.Fatalf("expected ruleset_version bump on circuit breaker trip, got %+v", syncResp)
	}
	if len(syncResp.Rules) != 1 || syncResp.Rules[0].Phase != schemas.PhaseShadow || syncResp.Rules[0].StatusReason != "auto_demoted_drift" {
		t.Fatalf("expected rule auto-demoted to shadow, got %+v", syncResp.Rules)
	}

	// Verify SSE notification fired.
	select {
	case ev := <-ch:
		if ev.Type != "ruleset_updated" || ev.RulesetVersion != 2 {
			t.Fatalf("unexpected SSE event on breaker trip: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for SSE broadcast on circuit breaker trip")
	}

	// Verify CircuitBreakerEvent recorded in storage.
	cbEvents, err := repo.ListBreakerEvents(ctx, 10)
	if err != nil || len(cbEvents) != 1 {
		t.Fatalf("expected 1 breaker event, got %+v (err=%v)", cbEvents, err)
	}
	if cbEvents[0].FromPhase != schemas.PhaseLive || cbEvents[0].ToPhase != schemas.PhaseShadow || cbEvents[0].SampleCount != 9 {
		t.Fatalf("unexpected breaker event payload: %+v", cbEvents[0])
	}

	// Step C: Re-promote to live -> old sliding window MUST be cleared so healthy canary traffic stays live!
	if _, err := mgr.PromoteRule(ctx, rws.Rule.RuleID); err != nil {
		t.Fatal(err)
	}
	<-ch

	syncResp, err = mgr.HandleProxySync(ctx, schemas.SyncRequest{
		ProxyID:               "proxy-1",
		CurrentRulesetVersion: 3,
		TelemetryDeltas: []schemas.RuleTelemetryDelta{
			{
				RuleID:         rws.Rule.RuleID,
				CanaryMatch:    10,
				CanaryMismatch: 0,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if syncResp.Changed {
		t.Fatalf("expected re-promoted rule with healthy canary samples to remain live")
	}
}

func TestRuleStatsEnrichmentAndFallbacks(t *testing.T) {
	ctx := context.Background()
	mgr, repo := newTestManager(t)
	now := time.Now().UTC()

	// Endpoint 1: has LatencyP50MS=140 and AvgResponseBytes=4096.
	if err := repo.UpsertEndpoint(ctx, schemas.EndpointProfile{
		ID:               "ep_rates",
		ServiceID:        "catalog-api",
		Method:           "GET",
		RouteTemplate:    "/catalog/rates",
		TotalRequests:    200,
		LatencyP50MS:     140,
		AvgResponseBytes: 4096,
		AuthSafety:       schemas.AuthSafetyPublic,
		FirstSeen:        now,
		LastSeen:         now,
	}); err != nil {
		t.Fatal(err)
	}
	// Endpoint 2: fallback case (no hit_latency_ms, no bytes_saved reported by proxy).
	if err := repo.UpsertEndpoint(ctx, schemas.EndpointProfile{
		ID:               "ep_fallback",
		ServiceID:        "catalog-api",
		Method:           "GET",
		RouteTemplate:    "/catalog/fallback",
		TotalRequests:    100,
		LatencyP50MS:     120,
		AvgResponseBytes: 2048,
		AuthSafety:       schemas.AuthSafetyPublic,
		FirstSeen:        now,
		LastSeen:         now,
	}); err != nil {
		t.Fatal(err)
	}

	r1, err := mgr.CreateRule(ctx, schemas.CreateRuleRequest{
		ServiceID:     "catalog-api",
		Method:        "GET",
		PathPattern:   "/catalog/rates",
		RouteTemplate: "/catalog/rates",
		TTLSeconds:    60,
		Phase:         schemas.PhaseLive,
	})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := mgr.CreateRule(ctx, schemas.CreateRuleRequest{
		ServiceID:     "catalog-api",
		Method:        "GET",
		PathPattern:   "/catalog/fallback",
		RouteTemplate: "/catalog/fallback",
		TTLSeconds:    60,
		Phase:         schemas.PhaseLive,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Rule 3: no EndpointProfile -> baseline must fall back to AvgMissLatencyMS.
	r3, err := mgr.CreateRule(ctx, schemas.CreateRuleRequest{
		ServiceID:     "catalog-api",
		Method:        "GET",
		PathPattern:   "/catalog/no-ep",
		RouteTemplate: "/catalog/no-ep",
		TTLSeconds:    60,
		Phase:         schemas.PhaseLive,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := mgr.HandleProxySync(ctx, schemas.SyncRequest{
		ProxyID:               "proxy-1",
		CurrentRulesetVersion: 3,
		TelemetryDeltas: []schemas.RuleTelemetryDelta{
			{
				RuleID:         r1.Rule.RuleID,
				HitL1:          80,
				HitL2:          10,
				Stale:          10,
				Miss:           20,
				TotalLatencyMS: 3200,
				HitLatencyMS:   200,
				MissLatencyMS:  3000,
				BytesSaved:     512000,
				RequestCount:   120,
			},
			{
				RuleID:         r2.Rule.RuleID,
				HitL1:          50,
				Miss:           10,
				TotalLatencyMS: 600, // AvgLatencyMS = 10ms
				HitLatencyMS:   0,
				MissLatencyMS:  0,
				BytesSaved:     0,
				RequestCount:   60,
			},
			{
				RuleID:         r3.Rule.RuleID,
				HitL1:          40,
				Miss:           10,
				TotalLatencyMS: 1120,
				HitLatencyMS:   120,  // 3ms avg
				MissLatencyMS:  1000, // 100ms avg
				RequestCount:   50,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Verify ListRulesWithStats enrichment.
	listed, err := mgr.ListRulesWithStats(ctx, "", "catalog-api")
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]schemas.RuleRuntimeStats, len(listed.Rules))
	for _, item := range listed.Rules {
		byID[item.Rule.RuleID] = item.Stats
	}

	s1 := byID[r1.Rule.RuleID]
	if s1.BaselineUpstreamMS != 140 || s1.AvgHitLatencyMS != 2 || s1.AvgMissLatencyMS != 150 ||
		s1.RequestsSaved != 100 || s1.TotalTimeSavedMS != 13800 || s1.BytesSaved != 512000 {
		t.Fatalf("unexpected enriched stats for r1: %+v", s1)
	}

	s2 := byID[r2.Rule.RuleID]
	if s2.BaselineUpstreamMS != 120 || s2.AvgHitLatencyMS != 10 ||
		s2.RequestsSaved != 50 || s2.TotalTimeSavedMS != 5500 || s2.BytesSaved != 102400 {
		t.Fatalf("unexpected enriched fallback stats for r2: %+v", s2)
	}

	s3 := byID[r3.Rule.RuleID]
	if s3.BaselineUpstreamMS != 100 || s3.AvgHitLatencyMS != 3 ||
		s3.RequestsSaved != 40 || s3.TotalTimeSavedMS != 3880 {
		t.Fatalf("unexpected enriched no-endpoint stats for r3: %+v", s3)
	}

	// Verify GetRuleWithStatsByEndpoint enrichment matches.
	epRWS, err := mgr.GetRuleWithStatsByEndpoint(ctx, "catalog-api", "GET", "/catalog/rates")
	if err != nil || epRWS == nil {
		t.Fatalf("GetRuleWithStatsByEndpoint failed: rws=%+v err=%v", epRWS, err)
	}
	if epRWS.Stats.BaselineUpstreamMS != 140 || epRWS.Stats.TotalTimeSavedMS != 13800 || epRWS.Stats.BytesSaved != 512000 {
		t.Fatalf("GetRuleWithStatsByEndpoint stats mismatch: %+v", epRWS.Stats)
	}
}

func TestOverviewCacheBenefitsRealizedAndPotential(t *testing.T) {
	ctx := context.Background()
	mgr, repo := newTestManager(t)
	now := time.Now().UTC()

	// Empty state should produce zero benefits without NaN or errors.
	emptyOv, err := mgr.Overview(ctx)
	if err != nil {
		t.Fatalf("empty Overview failed: %v", err)
	}
	if emptyOv.Benefits != (schemas.CacheBenefits{}) {
		t.Fatalf("expected zero CacheBenefits on empty store, got %+v", emptyOv.Benefits)
	}

	// Seed endpoints (cached + pending suggestion + shadow suggestion + uncached).
	eps := []schemas.EndpointProfile{
		{
			ID: "ep_1", ServiceID: "catalog-api", Method: "GET", RouteTemplate: "/catalog/rates",
			TotalRequests: 200, LatencyP50MS: 150, RequestsPerMinute: 60, AvgResponseBytes: 4096,
			AuthSafety: schemas.AuthSafetyPublic, FirstSeen: now, LastSeen: now,
		},
		{
			ID: "ep_2", ServiceID: "catalog-api", Method: "GET", RouteTemplate: "/catalog/items",
			TotalRequests: 100, LatencyP50MS: 80, RequestsPerMinute: 30, AvgResponseBytes: 2048,
			AuthSafety: schemas.AuthSafetyPublic, FirstSeen: now, LastSeen: now,
		},
		{
			ID: "ep_3", ServiceID: "catalog-api", Method: "GET", RouteTemplate: "/catalog/categories",
			TotalRequests: 500, LatencyP50MS: 200, RequestsPerMinute: 120, AvgResponseBytes: 8192,
			AuthSafety: schemas.AuthSafetyPublic, FirstSeen: now, LastSeen: now,
		},
		{
			ID: "ep_4", ServiceID: "catalog-api", Method: "GET", RouteTemplate: "/catalog/brands",
			TotalRequests: 300, LatencyP50MS: 90, RequestsPerMinute: 100, AvgResponseBytes: 1024,
			AuthSafety: schemas.AuthSafetyPublic, FirstSeen: now, LastSeen: now,
		},
		{
			ID: "ep_5", ServiceID: "orders-api", Method: "POST", RouteTemplate: "/orders/checkout",
			TotalRequests: 400, LatencyP50MS: 250, RequestsPerMinute: 50,
			AuthSafety: schemas.AuthSafetyExplicitNoCache, FirstSeen: now, LastSeen: now,
		},
	}
	for _, ep := range eps {
		if err := repo.UpsertEndpoint(ctx, ep); err != nil {
			t.Fatal(err)
		}
	}

	// Seed live rules on ep_1 and ep_2.
	r1, err := mgr.CreateRule(ctx, schemas.CreateRuleRequest{
		ServiceID: "catalog-api", Method: "GET", PathPattern: "/catalog/rates", RouteTemplate: "/catalog/rates",
		TTLSeconds: 60, Phase: schemas.PhaseLive,
	})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := mgr.CreateRule(ctx, schemas.CreateRuleRequest{
		ServiceID: "catalog-api", Method: "GET", PathPattern: "/catalog/items", RouteTemplate: "/catalog/items",
		TTLSeconds: 60, Phase: schemas.PhaseLive,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := mgr.HandleProxySync(ctx, schemas.SyncRequest{
		ProxyID:               "proxy-1",
		CurrentRulesetVersion: 2,
		TelemetryDeltas: []schemas.RuleTelemetryDelta{
			{
				RuleID:         r1.Rule.RuleID,
				HitL1:          700,
				HitL2:          100,
				Miss:           200,
				TotalLatencyMS: 31600,
				HitLatencyMS:   1600,  // 2ms avg
				MissLatencyMS:  30000, // 150ms avg
				BytesSaved:     3200000,
				RequestCount:   1000,
			},
			{
				RuleID:         r2.Rule.RuleID,
				HitL1:          180,
				Stale:          20,
				Miss:           50,
				TotalLatencyMS: 4600,
				HitLatencyMS:   600,  // 3ms avg
				MissLatencyMS:  4000, // 80ms avg
				BytesSaved:     0,    // fallback: 200 * 2048 = 409600
				RequestCount:   250,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Seed suggestions: 1 pending, 1 shadow (using EstimatedLoadReductionPct fallback), 1 live, 1 dismissed.
	sugs := []schemas.Suggestion{
		{
			ID: "sug_pending", EndpointID: "ep_3", ServiceID: "catalog-api", Method: "GET",
			RouteTemplate: "/catalog/categories", PathPattern: "/catalog/categories",
			SuggestedTTLSeconds: 60, SimulatedHitRate: 0.80, EstimatedLoadReductionPct: 80,
			EstimatedLatencySavedMS: 150, ConfidenceScore: 90, AuthSafety: schemas.AuthSafetyPublic,
			Status: schemas.SuggestionPending, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: "sug_shadow", EndpointID: "ep_4", ServiceID: "catalog-api", Method: "GET",
			RouteTemplate: "/catalog/brands", PathPattern: "/catalog/brands",
			SuggestedTTLSeconds: 30, SimulatedHitRate: 0, EstimatedLoadReductionPct: 60,
			EstimatedLatencySavedMS: 50, ConfidenceScore: 80, AuthSafety: schemas.AuthSafetyPublic,
			Status: schemas.SuggestionShadow, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: "sug_live", EndpointID: "ep_1", ServiceID: "catalog-api", Method: "GET",
			RouteTemplate: "/catalog/rates", PathPattern: "/catalog/rates",
			SuggestedTTLSeconds: 60, SimulatedHitRate: 0.90, EstimatedLoadReductionPct: 90,
			EstimatedLatencySavedMS: 140, ConfidenceScore: 95, AuthSafety: schemas.AuthSafetyPublic,
			Status: schemas.SuggestionLive, RuleID: r1.Rule.RuleID, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: "sug_dismissed", EndpointID: "ep_5", ServiceID: "orders-api", Method: "POST",
			RouteTemplate: "/orders/checkout", PathPattern: "/orders/checkout",
			SuggestedTTLSeconds: 10, SimulatedHitRate: 0.50, EstimatedLoadReductionPct: 50,
			EstimatedLatencySavedMS: 100, ConfidenceScore: 40, AuthSafety: schemas.AuthSafetyPublic,
			Status: schemas.SuggestionDismissed, CreatedAt: now, UpdatedAt: now,
		},
	}
	for _, s := range sugs {
		if err := repo.UpsertSuggestion(ctx, s); err != nil {
			t.Fatal(err)
		}
	}

	ov, err := mgr.Overview(ctx)
	if err != nil {
		t.Fatalf("Overview failed: %v", err)
	}
	b := ov.Benefits

	if b.UpstreamRequestsAvoided != 1000 {
		t.Fatalf("expected UpstreamRequestsAvoided=1000, got %d", b.UpstreamRequestsAvoided)
	}
	if b.TotalRequestsObserved != 2500 {
		t.Fatalf("expected TotalRequestsObserved=2500, got %d", b.TotalRequestsObserved)
	}
	if b.TrafficReductionPct != 40.0 {
		t.Fatalf("expected TrafficReductionPct=40.0, got %v", b.TrafficReductionPct)
	}
	if b.TotalTimeSavedMS != 133800.0 {
		t.Fatalf("expected TotalTimeSavedMS=133800.0, got %v", b.TotalTimeSavedMS)
	}
	if b.AvgBaselineLatencyMS != 136.0 {
		t.Fatalf("expected AvgBaselineLatencyMS=136.0, got %v", b.AvgBaselineLatencyMS)
	}
	if b.AvgServedLatencyMS != 28.96 {
		t.Fatalf("expected AvgServedLatencyMS=28.96, got %v", b.AvgServedLatencyMS)
	}
	if b.LatencyReductionPct != 78.71 {
		t.Fatalf("expected LatencyReductionPct=78.71, got %v", b.LatencyReductionPct)
	}
	if b.BandwidthSavedBytes != 3609600 {
		t.Fatalf("expected BandwidthSavedBytes=3609600, got %d", b.BandwidthSavedBytes)
	}
	if b.PotentialSuggestionsCount != 2 {
		t.Fatalf("expected PotentialSuggestionsCount=2, got %d", b.PotentialSuggestionsCount)
	}
	if b.PotentialSavedReqPerMin != 156.0 {
		t.Fatalf("expected PotentialSavedReqPerMin=156.0, got %v", b.PotentialSavedReqPerMin)
	}
	if b.PotentialTimeSavedMSPerMin != 23000.0 {
		t.Fatalf("expected PotentialTimeSavedMSPerMin=23000.0, got %v", b.PotentialTimeSavedMSPerMin)
	}
}

func TestHideAndUnhideEndpointKeepsProxy(t *testing.T) {
	ctx := context.Background()
	repo, err := store.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer repo.Close()
	if err := repo.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}

	mgr := NewManager(repo, config.CircuitBreakerConfig{})
	now := time.Now().UTC()

	ep := schemas.EndpointProfile{
		ID: "ep_hide_1", ServiceID: "catalog-api", Method: "GET", RouteTemplate: "/health",
		TotalRequests: 100, RequestsPerMinute: 10, AuthSafety: schemas.AuthSafetyPublic,
		FirstSeen: now, LastSeen: now,
	}
	if err := repo.UpsertEndpoint(ctx, ep); err != nil {
		t.Fatalf("UpsertEndpoint: %v", err)
	}

	// Create a live rule and a pending suggestion for this endpoint.
	created, err := mgr.CreateRule(ctx, schemas.CreateRuleRequest{
		ServiceID: "catalog-api", Method: "GET", PathPattern: "/health", RouteTemplate: "/health",
		TTLSeconds: 30, Phase: schemas.PhaseLive,
	})
	if err != nil {
		t.Fatalf("CreateRule: %v", err)
	}
	if err := repo.UpsertSuggestion(ctx, schemas.Suggestion{
		ID: "sug_hide_1", EndpointID: ep.ID, ServiceID: ep.ServiceID, Method: ep.Method,
		RouteTemplate: ep.RouteTemplate, PathPattern: ep.RouteTemplate,
		SuggestedTTLSeconds: 30, ConfidenceScore: 80, AuthSafety: schemas.AuthSafetyPublic,
		Status: schemas.SuggestionPending, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("UpsertSuggestion: %v", err)
	}

	// Hide & keep proxy.
	hideTrue := true
	updated, err := mgr.UpdateEndpoint(ctx, ep.ID, schemas.UpdateEndpointRequest{Hidden: &hideTrue})
	if err != nil {
		t.Fatalf("UpdateEndpoint(hide=true): %v", err)
	}
	if !updated.Hidden {
		t.Fatalf("expected Hidden=true")
	}

	// Active rule must be paused (Proxy mode).
	rule, err := repo.GetRule(ctx, created.Rule.RuleID)
	if err != nil {
		t.Fatalf("GetRule: %v", err)
	}
	if rule.Phase != schemas.PhasePaused || rule.StatusReason != "endpoint_hidden" {
		t.Fatalf("expected paused rule with reason endpoint_hidden, got phase=%s reason=%s", rule.Phase, rule.StatusReason)
	}

	// Pending suggestion must be dismissed.
	sug, err := repo.GetSuggestion(ctx, "sug_hide_1")
	if err != nil {
		t.Fatalf("GetSuggestion: %v", err)
	}
	if sug.Status != schemas.SuggestionDismissed {
		t.Fatalf("expected suggestion status dismissed, got %s", sug.Status)
	}

	// Subsequent UpsertEndpoint (from new proxied traffic) must preserve hidden=true.
	ep.TotalRequests = 150
	if err := repo.UpsertEndpoint(ctx, ep); err != nil {
		t.Fatalf("UpsertEndpoint after hide: %v", err)
	}
	persisted, err := repo.GetEndpoint(ctx, ep.ID)
	if err != nil {
		t.Fatalf("GetEndpoint: %v", err)
	}
	if !persisted.Hidden || persisted.TotalRequests != 150 {
		t.Fatalf("expected Hidden=true and TotalRequests=150, got hidden=%v total=%d", persisted.Hidden, persisted.TotalRequests)
	}

	// Overview should exclude hidden endpoints from DiscoveredEndpoints.
	ov, err := mgr.Overview(ctx)
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if ov.DiscoveredEndpoints != 0 {
		t.Fatalf("expected DiscoveredEndpoints=0 while hidden, got %d", ov.DiscoveredEndpoints)
	}

	// Unhide restores visibility and pending suggestion.
	hideFalse := false
	restored, err := mgr.UpdateEndpoint(ctx, ep.ID, schemas.UpdateEndpointRequest{Hidden: &hideFalse})
	if err != nil {
		t.Fatalf("UpdateEndpoint(hide=false): %v", err)
	}
	if restored.Hidden {
		t.Fatalf("expected Hidden=false after unhide")
	}
	sugAfter, err := repo.GetSuggestion(ctx, "sug_hide_1")
	if err != nil {
		t.Fatalf("GetSuggestion after unhide: %v", err)
	}
	if sugAfter.Status != schemas.SuggestionPending {
		t.Fatalf("expected suggestion restored to pending, got %s", sugAfter.Status)
	}
}

func TestIgnoredResponseHeadersPerProxyAndPerEndpoint(t *testing.T) {
	ctx := context.Background()
	repo, err := store.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	if err := repo.Init(ctx); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(repo, config.CircuitBreakerConfig{})
	now := time.Now().UTC()

	// 1. Proxy registers with static default ignored headers.
	sync1, err := mgr.HandleProxySync(ctx, schemas.SyncRequest{
		ProxyID:                "proxy-hdr-1",
		CurrentRulesetVersion:  -1,
		IgnoredResponseHeaders: []string{"Date", "x-request-id"},
	})
	if err != nil {
		t.Fatalf("HandleProxySync 1: %v", err)
	}
	if len(sync1.IgnoredResponseHeaders) != 2 {
		t.Fatalf("expected 2 proxy ignored headers echoed, got %v", sync1.IgnoredResponseHeaders)
	}

	// 2. Operator updates per-proxy ignored response headers.
	updatedProxyHdrs := []string{"Date", "X-Trace-Id", "X-Request-Id"}
	info, err := mgr.UpdateProxy(ctx, "proxy-hdr-1", schemas.UpdateProxyRequest{
		IgnoredResponseHeaders: &updatedProxyHdrs,
	})
	if err != nil {
		t.Fatalf("UpdateProxy: %v", err)
	}
	if len(info.IgnoredResponseHeaders) != 3 {
		t.Fatalf("expected 3 proxy ignored headers, got %v", info.IgnoredResponseHeaders)
	}

	// 3. Create endpoint and configure per-endpoint ignored response headers.
	ep := schemas.EndpointProfile{
		ID:            "ep_hdr_1",
		ServiceID:     "catalog-api",
		Method:        "GET",
		RouteTemplate: "/catalog/items/{id}",
		TotalRequests: 50,
		AuthSafety:    schemas.AuthSafetyPublic,
		FirstSeen:     now.Add(-time.Minute),
		LastSeen:      now,
	}
	if err := repo.UpsertEndpoint(ctx, ep); err != nil {
		t.Fatalf("UpsertEndpoint: %v", err)
	}

	epHdrs := []string{"X-Correlation-Id", "Age"}
	updatedEp, err := mgr.UpdateEndpoint(ctx, ep.ID, schemas.UpdateEndpointRequest{
		IgnoredResponseHeaders: &epHdrs,
	})
	if err != nil {
		t.Fatalf("UpdateEndpoint: %v", err)
	}
	if len(updatedEp.IgnoredResponseHeaders) != 2 {
		t.Fatalf("expected 2 endpoint ignored headers, got %v", updatedEp.IgnoredResponseHeaders)
	}

	// Subsequent analyzer UpsertEndpoint must preserve operator-configured IgnoredResponseHeaders.
	ep.TotalRequests = 100
	if err := repo.UpsertEndpoint(ctx, ep); err != nil {
		t.Fatalf("UpsertEndpoint preserve: %v", err)
	}
	reloaded, err := repo.GetEndpoint(ctx, ep.ID)
	if err != nil {
		t.Fatalf("GetEndpoint: %v", err)
	}
	if len(reloaded.IgnoredResponseHeaders) != 2 {
		t.Fatalf("expected IgnoredResponseHeaders preserved across upsert, got %v", reloaded.IgnoredResponseHeaders)
	}

	// 4. Sync returns both per-proxy ignored headers and per-endpoint policies.
	sync2, err := mgr.HandleProxySync(ctx, schemas.SyncRequest{
		ProxyID:               "proxy-hdr-1",
		CurrentRulesetVersion: sync1.RulesetVersion,
	})
	if err != nil {
		t.Fatalf("HandleProxySync 2: %v", err)
	}
	if !sync2.Changed {
		t.Fatalf("expected ruleset Changed=true after UpdateEndpoint ignored headers")
	}
	if len(sync2.IgnoredResponseHeaders) != 3 {
		t.Fatalf("expected 3 proxy ignored headers in SyncResponse, got %v", sync2.IgnoredResponseHeaders)
	}
	if len(sync2.EndpointPolicies) != 1 || len(sync2.EndpointPolicies[0].IgnoredResponseHeaders) != 2 {
		t.Fatalf("expected 1 endpoint policy with 2 ignored headers, got %+v", sync2.EndpointPolicies)
	}
}
