package store

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"caas-shared/schemas"
)

func TestSQLitePersistenceAndLifecycle(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "caas-test.db")

	st, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore failed: %v", err)
	}
	if err := st.Init(ctx); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// 1. Services
	svc := schemas.ServiceRoute{
		ServiceID:   "catalog-api",
		Upstream:    "http://demo-upstream:3000",
		PathPrefix:  "/catalog",
		StripPrefix: false,
	}
	if err := st.UpsertService(ctx, svc); err != nil {
		t.Fatalf("UpsertService failed: %v", err)
	}
	svcs, err := st.ListServices(ctx)
	if err != nil || len(svcs) != 1 || svcs[0].ServiceID != "catalog-api" {
		t.Fatalf("ListServices unexpected: %+v err=%v", svcs, err)
	}

	// 2. Rules + monotonic ruleset version
	now := time.Now().UTC().Truncate(time.Millisecond)
	rule := schemas.CacheRule{
		RuleID:                  "rule_1",
		Version:                 1,
		ServiceID:               "catalog-api",
		Method:                  "GET",
		PathPattern:             "/catalog/rates",
		RouteTemplate:           "/catalog/rates",
		CacheKeyHeaders:         []string{"Accept-Language"},
		TTLSeconds:              30,
		EnableBackgroundRefresh: true,
		RefreshIntervalSeconds:  24,
		StaleIfErrorSeconds:     60,
		CanarySampleRate:        0.05,
		MaxDriftRate:            0.05,
		Phase:                   schemas.PhaseShadow,
		PurgeEpoch:              1,
		CreatedAt:               now,
		UpdatedAt:               now,
	}
	v1, err := st.CreateRule(ctx, rule)
	if err != nil || v1 != 1 {
		t.Fatalf("CreateRule expected version 1, got %d (err=%v)", v1, err)
	}

	rule.Phase = schemas.PhaseLive
	rule.Version = 2
	rule.PurgeEpoch = 2
	v2, err := st.UpdateRule(ctx, rule)
	if err != nil || v2 != 2 {
		t.Fatalf("UpdateRule expected version 2, got %d (err=%v)", v2, err)
	}

	// 3. Telemetry delta accumulation & derived metrics
	_, err = st.ApplyRuleTelemetryDelta(ctx, schemas.RuleTelemetryDelta{
		RuleID:         "rule_1",
		ShadowMatch:    18,
		ShadowMismatch: 2,
		CanaryMatch:    9,
		CanaryMismatch: 1,
		HitL1:          80,
		HitL2:          10,
		Miss:           10,
		TotalLatencyMS: 200,
		RequestCount:   100,
	})
	if err != nil {
		t.Fatalf("ApplyRuleTelemetryDelta failed: %v", err)
	}
	stats, err := st.ApplyRuleTelemetryDelta(ctx, schemas.RuleTelemetryDelta{
		RuleID:         "rule_1",
		HitL1:          10,
		TotalLatencyMS: 20,
		RequestCount:   10,
	})
	if err != nil {
		t.Fatalf("second ApplyRuleTelemetryDelta failed: %v", err)
	}
	if stats.HitL1 != 90 || stats.ShadowAccuracy != 0.9 || stats.CanaryDrift != 0.1 {
		t.Fatalf("unexpected accumulated stats: %+v", stats)
	}

	// 4. Endpoints & Suggestions (preserving status/rule_id/advice across analyzer upserts)
	ep := schemas.EndpointProfile{
		ID:            "ep_1",
		ServiceID:     "catalog-api",
		Method:        "GET",
		RouteTemplate: "/catalog/rates",
		TotalRequests: 40,
		AuthSafety:    schemas.AuthSafetyPublic,
		FirstSeen:     now,
		LastSeen:      now,
		SamplePaths:   []string{"/catalog/rates"},
	}
	if err := st.UpsertEndpoint(ctx, ep); err != nil {
		t.Fatalf("UpsertEndpoint failed: %v", err)
	}

	sug := schemas.Suggestion{
		ID:                      "sug_1",
		EndpointID:              "ep_1",
		ServiceID:               "catalog-api",
		Method:                  "GET",
		RouteTemplate:           "/catalog/rates",
		PathPattern:             "/catalog/rates",
		SuggestedTTLSeconds:     30,
		EstimatedLatencySavedMS: 120,
		ConfidenceScore:         88,
		AuthSafety:              schemas.AuthSafetyPublic,
		Status:                  schemas.SuggestionPending,
		CreatedAt:               now,
		UpdatedAt:               now,
	}
	if err := st.UpsertSuggestion(ctx, sug); err != nil {
		t.Fatalf("UpsertSuggestion failed: %v", err)
	}
	if err := st.UpdateSuggestionStatus(ctx, "sug_1", schemas.SuggestionShadow, "rule_1"); err != nil {
		t.Fatalf("UpdateSuggestionStatus failed: %v", err)
	}
	if err := st.UpdateSuggestionAdvice(ctx, "sug_1", schemas.Advice{
		Rationale: "Safe catalog rates endpoint",
		Provider:  "openai",
	}); err != nil {
		t.Fatalf("UpdateSuggestionAdvice failed: %v", err)
	}

	// Re-upsert from analyzer with pending status -> must preserve shadow status, rule_id, and advice!
	sug.SuggestedTTLSeconds = 60
	sug.Status = schemas.SuggestionPending
	sug.RuleID = ""
	sug.Advice = nil
	if err := st.UpsertSuggestion(ctx, sug); err != nil {
		t.Fatalf("second UpsertSuggestion failed: %v", err)
	}
	gotSug, err := st.GetSuggestion(ctx, "sug_1")
	if err != nil {
		t.Fatalf("GetSuggestion failed: %v", err)
	}
	if gotSug.Status != schemas.SuggestionShadow || gotSug.RuleID != "rule_1" || gotSug.Advice == nil || gotSug.SuggestedTTLSeconds != 60 {
		t.Fatalf("expected preserved operator state + updated TTL, got %+v", gotSug)
	}

	// 5. Circuit breaker events
	if err := st.RecordBreakerEvent(ctx, schemas.CircuitBreakerEvent{
		ID:            "cb_1",
		RuleID:        "rule_1",
		ServiceID:     "catalog-api",
		RouteTemplate: "/catalog/rates",
		FromPhase:     schemas.PhaseLive,
		ToPhase:       schemas.PhaseShadow,
		Reason:        "auto_demoted_drift",
		DriftRate:     0.5,
		SampleCount:   10,
		Timestamp:     now,
	}); err != nil {
		t.Fatalf("RecordBreakerEvent failed: %v", err)
	}

	// 6. Close and reopen SQLite DB to verify durability on disk.
	if err := st.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	st2, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("reopen NewSQLiteStore failed: %v", err)
	}
	defer st2.Close()
	if err := st2.Init(ctx); err != nil {
		t.Fatalf("reopen Init failed: %v", err)
	}

	ver, err := st2.GetRulesetVersion(ctx)
	if err != nil || ver != 2 {
		t.Fatalf("expected persisted ruleset version 2, got %d (err=%v)", ver, err)
	}
	gotRule, err := st2.GetRule(ctx, "rule_1")
	if err != nil || gotRule.PurgeEpoch != 2 || len(gotRule.CacheKeyHeaders) != 1 {
		t.Fatalf("unexpected persisted rule: %+v err=%v", gotRule, err)
	}
	cbEvents, err := st2.ListBreakerEvents(ctx, 10)
	if err != nil || len(cbEvents) != 1 || cbEvents[0].ID != "cb_1" {
		t.Fatalf("unexpected persisted breaker events: %+v err=%v", cbEvents, err)
	}

	// 7. Delete rule bumps version and removes row.
	v3, err := st2.DeleteRule(ctx, "rule_1")
	if err != nil || v3 != 3 {
		t.Fatalf("DeleteRule expected version 3, got %d (err=%v)", v3, err)
	}
	if _, err := st2.GetRule(ctx, "rule_1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestSQLiteConcurrentWrites(t *testing.T) {
	ctx := context.Background()
	st, err := NewSQLiteStore(filepath.Join(t.TempDir(), "concurrent.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Init(ctx); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				_, err := st.ApplyRuleTelemetryDelta(ctx, schemas.RuleTelemetryDelta{
					RuleID: "rule_hot",
					HitL1:  1,
				})
				if err != nil {
					t.Errorf("concurrent delta error: %v", err)
				}
			}
		}(i)
	}
	wg.Wait()

	stats, err := st.GetRuleStats(ctx, "rule_hot")
	if err != nil {
		t.Fatal(err)
	}
	if stats.HitL1 != 160 {
		t.Fatalf("expected 160 hits, got %d", stats.HitL1)
	}
}

func TestRebindPostgres(t *testing.T) {
	in := "SELECT * FROM rules WHERE service_id = ? AND phase = ? LIMIT ?"
	want := "SELECT * FROM rules WHERE service_id = $1 AND phase = $2 LIMIT $3"
	if got := rebindPostgres(in); got != want {
		t.Fatalf("rebindPostgres mismatch:\ngot:  %s\nwant: %s", got, want)
	}
}

func TestSQLiteRuleStatsBenefitsAndMigration(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "migration.db")

	// 1. Seed a legacy rule_stats table WITHOUT hit_latency_ms, miss_latency_ms, bytes_saved.
	st, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore failed: %v", err)
	}
	legacyDDL := `
		CREATE TABLE rule_stats (
			rule_id TEXT PRIMARY KEY,
			shadow_match BIGINT NOT NULL DEFAULT 0,
			shadow_mismatch BIGINT NOT NULL DEFAULT 0,
			canary_match BIGINT NOT NULL DEFAULT 0,
			canary_mismatch BIGINT NOT NULL DEFAULT 0,
			canary_error BIGINT NOT NULL DEFAULT 0,
			hit_l1 BIGINT NOT NULL DEFAULT 0,
			hit_l2 BIGINT NOT NULL DEFAULT 0,
			miss BIGINT NOT NULL DEFAULT 0,
			stale BIGINT NOT NULL DEFAULT 0,
			total_latency_ms BIGINT NOT NULL DEFAULT 0,
			request_count BIGINT NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		)
	`
	if _, err := st.db.ExecContext(ctx, legacyDDL); err != nil {
		t.Fatalf("create legacy rule_stats failed: %v", err)
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO rule_stats (rule_id, hit_l1, hit_l2, miss, stale, total_latency_ms, request_count, updated_at)
		VALUES ('rule_legacy', 40, 5, 10, 5, 600, 60, ?)
	`, nowStr); err != nil {
		t.Fatalf("insert legacy row failed: %v", err)
	}

	// 2. Run Init twice to verify safe, idempotent migration without data loss.
	if err := st.Init(ctx); err != nil {
		t.Fatalf("first Init migration failed: %v", err)
	}
	if err := st.Init(ctx); err != nil {
		t.Fatalf("second Init (idempotent) failed: %v", err)
	}

	legacyStats, err := st.GetRuleStats(ctx, "rule_legacy")
	if err != nil {
		t.Fatalf("GetRuleStats(rule_legacy) failed: %v", err)
	}
	if legacyStats.HitL1 != 40 || legacyStats.HitL2 != 5 || legacyStats.Stale != 5 || legacyStats.Miss != 10 {
		t.Fatalf("legacy counters lost during migration: %+v", legacyStats)
	}
	if legacyStats.RequestsSaved != 50 || legacyStats.AvgHitLatencyMS != 0 || legacyStats.AvgMissLatencyMS != 0 || legacyStats.BytesSaved != 0 {
		t.Fatalf("unexpected migrated legacy derived stats: %+v", legacyStats)
	}

	// 3. Accumulate new deltas with hit_latency_ms, miss_latency_ms, and bytes_saved.
	_, err = st.ApplyRuleTelemetryDelta(ctx, schemas.RuleTelemetryDelta{
		RuleID:         "rule_new",
		HitL1:          70,
		HitL2:          20,
		Stale:          10,
		Miss:           25,
		TotalLatencyMS: 3200,
		HitLatencyMS:   200,
		MissLatencyMS:  3000,
		BytesSaved:     500000,
		RequestCount:   125,
	})
	if err != nil {
		t.Fatalf("first ApplyRuleTelemetryDelta failed: %v", err)
	}
	acc, err := st.ApplyRuleTelemetryDelta(ctx, schemas.RuleTelemetryDelta{
		RuleID:         "rule_new",
		HitL1:          100,
		Miss:           25,
		TotalLatencyMS: 3700,
		HitLatencyMS:   200,
		MissLatencyMS:  3500,
		BytesSaved:     500000,
		RequestCount:   125,
	})
	if err != nil {
		t.Fatalf("second ApplyRuleTelemetryDelta failed: %v", err)
	}
	if acc.RequestsSaved != 200 {
		t.Fatalf("expected RequestsSaved=200, got %d", acc.RequestsSaved)
	}
	if acc.AvgHitLatencyMS != 2.0 {
		t.Fatalf("expected AvgHitLatencyMS=2.0, got %v", acc.AvgHitLatencyMS)
	}
	if acc.AvgMissLatencyMS != 130.0 {
		t.Fatalf("expected AvgMissLatencyMS=130.0, got %v", acc.AvgMissLatencyMS)
	}
	if acc.BytesSaved != 1000000 {
		t.Fatalf("expected BytesSaved=1000000, got %d", acc.BytesSaved)
	}

	allStats, err := st.ListRuleStats(ctx)
	if err != nil {
		t.Fatalf("ListRuleStats failed: %v", err)
	}
	if len(allStats) != 2 {
		t.Fatalf("expected 2 rule_stats rows, got %d", len(allStats))
	}
	listed := allStats["rule_new"]
	if listed.RequestsSaved != 200 || listed.AvgHitLatencyMS != 2.0 || listed.AvgMissLatencyMS != 130.0 || listed.BytesSaved != 1000000 {
		t.Fatalf("ListRuleStats mismatch for rule_new: %+v", listed)
	}

	// 4. Close and reopen to verify persistence of new columns.
	if err := st.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	st2, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	defer st2.Close()
	if err := st2.Init(ctx); err != nil {
		t.Fatalf("reopen Init failed: %v", err)
	}
	reopened, err := st2.GetRuleStats(ctx, "rule_new")
	if err != nil {
		t.Fatalf("reopened GetRuleStats failed: %v", err)
	}
	if reopened.RequestsSaved != 200 || reopened.AvgHitLatencyMS != 2.0 || reopened.AvgMissLatencyMS != 130.0 || reopened.BytesSaved != 1000000 {
		t.Fatalf("reopened stats mismatch: %+v", reopened)
	}
}
