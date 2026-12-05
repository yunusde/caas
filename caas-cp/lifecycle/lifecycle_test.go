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
