package telemetry

import (
	"sync"
	"testing"

	"caas-shared/schemas"
)

func TestTrackerRecordFlushAndRestore(t *testing.T) {
	tr := NewTracker()

	rule1 := schemas.CacheRule{
		RuleID:        "r-1",
		ServiceID:     "catalog",
		PathPattern:   "/catalog/rates",
		RouteTemplate: "/catalog/rates",
	}
	rule2 := schemas.CacheRule{
		RuleID:      "r-2",
		ServiceID:   "catalog",
		PathPattern: "/catalog/config", // RouteTemplate omitted -> fallback to PathPattern
	}
	emptyRule := schemas.CacheRule{ServiceID: "catalog", PathPattern: "/ignored"}

	tr.RecordShadow(rule1, true)
	tr.RecordShadow(rule1, false)
	tr.RecordCanary(rule1, "match")
	tr.RecordCanary(rule1, "mismatch")
	tr.RecordCanary(rule1, "error")
	tr.RecordLiveOutcome(rule1, "hit_l1", 1)
	tr.RecordLiveOutcome(rule1, "hit_l2", 3)
	tr.RecordLiveOutcome(rule1, "miss", 50)
	tr.RecordLiveOutcome(rule1, "stale", 2)

	tr.RecordLiveOutcome(rule2, "hit_l1", 4)
	tr.RecordShadow(emptyRule, true)
	tr.RecordCanary(emptyRule, "match")
	tr.RecordLiveOutcome(emptyRule, "miss", 10)

	flushed := tr.FlushDeltas()
	if len(flushed) != 2 {
		t.Fatalf("expected 2 flushed deltas, got %d", len(flushed))
	}
	if second := tr.FlushDeltas(); second != nil {
		t.Fatalf("expected empty tracker after flush, got %+v", second)
	}

	byID := make(map[string]schemas.RuleTelemetryDelta)
	for _, d := range flushed {
		byID[d.RuleID] = d
	}

	d1 := byID["r-1"]
	if d1.ShadowMatch != 1 || d1.ShadowMismatch != 1 ||
		d1.CanaryMatch != 1 || d1.CanaryMismatch != 1 || d1.CanaryError != 1 ||
		d1.HitL1 != 1 || d1.HitL2 != 1 || d1.Miss != 1 || d1.Stale != 1 ||
		d1.TotalLatencyMS != 56 || d1.RequestCount != 4 {
		t.Fatalf("unexpected r-1 delta: %+v", d1)
	}

	d2 := byID["r-2"]
	if d2.RouteTemplate != "/catalog/config" || d2.HitL1 != 1 || d2.RequestCount != 1 {
		t.Fatalf("unexpected r-2 delta: %+v", d2)
	}

	// Simulate new traffic while a failed sync restores the previous deltas.
	tr.RecordCanary(rule1, "mismatch")
	tr.RestoreDeltas(flushed)

	merged := tr.FlushDeltas()
	byID = make(map[string]schemas.RuleTelemetryDelta)
	for _, d := range merged {
		byID[d.RuleID] = d
	}
	if byID["r-1"].CanaryMismatch != 2 || byID["r-1"].HitL1 != 1 || byID["r-2"].HitL1 != 1 {
		t.Fatalf("RestoreDeltas did not merge cleanly: %+v", byID)
	}
}

func TestTrackerConcurrentRecordAndFlush(t *testing.T) {
	tr := NewTracker()
	rule := schemas.CacheRule{RuleID: "r-conc", ServiceID: "svc", RouteTemplate: "/items/{id}"}

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				tr.RecordLiveOutcome(rule, "hit_l1", 1)
				tr.RecordShadow(rule, true)
				tr.RecordCanary(rule, "match")
			}
		}()
	}

	var totalHits int64
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			for _, d := range tr.FlushDeltas() {
				totalHits += d.HitL1
			}
		}
	}()

	wg.Wait()
	<-done
	for _, d := range tr.FlushDeltas() {
		totalHits += d.HitL1
	}

	if totalHits != 1200 {
		t.Fatalf("expected 1200 total hit_l1 across concurrent flushes, got %d", totalHits)
	}
}
