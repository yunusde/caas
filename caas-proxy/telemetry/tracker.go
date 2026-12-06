package telemetry

import (
	"sync"

	"caas-shared/schemas"
)

// Tracker accumulates per-rule shadow, canary, and cache-outcome deltas between CP syncs.
type Tracker struct {
	mu     sync.Mutex
	deltas map[string]*schemas.RuleTelemetryDelta
}

func NewTracker() *Tracker {
	return &Tracker{
		deltas: make(map[string]*schemas.RuleTelemetryDelta),
	}
}

func (t *Tracker) getLocked(rule schemas.CacheRule) *schemas.RuleTelemetryDelta {
	d, ok := t.deltas[rule.RuleID]
	if !ok {
		route := rule.RouteTemplate
		if route == "" {
			route = rule.PathPattern
		}
		d = &schemas.RuleTelemetryDelta{
			RuleID:        rule.RuleID,
			ServiceID:     rule.ServiceID,
			RouteTemplate: route,
		}
		t.deltas[rule.RuleID] = d
	}
	return d
}

func (t *Tracker) RecordShadow(rule schemas.CacheRule, matched bool) {
	if rule.RuleID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.getLocked(rule)
	if matched {
		d.ShadowMatch++
	} else {
		d.ShadowMismatch++
	}
}

func (t *Tracker) RecordCanary(rule schemas.CacheRule, outcome string) {
	if rule.RuleID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.getLocked(rule)
	switch outcome {
	case "match":
		d.CanaryMatch++
	case "mismatch":
		d.CanaryMismatch++
	case "error":
		d.CanaryError++
	}
}

func (t *Tracker) RecordLiveOutcome(rule schemas.CacheRule, result string, latencyMS int64, bodyBytes int64) {
	if rule.RuleID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.getLocked(rule)
	switch result {
	case "hit_l1":
		d.HitL1++
		d.HitLatencyMS += latencyMS
		if bodyBytes > 0 {
			d.BytesSaved += bodyBytes
		}
	case "hit_l2":
		d.HitL2++
		d.HitLatencyMS += latencyMS
		if bodyBytes > 0 {
			d.BytesSaved += bodyBytes
		}
	case "miss":
		d.Miss++
		d.MissLatencyMS += latencyMS
	case "stale":
		d.Stale++
		d.HitLatencyMS += latencyMS
		if bodyBytes > 0 {
			d.BytesSaved += bodyBytes
		}
	}
	d.TotalLatencyMS += latencyMS
	d.RequestCount++
}

// FlushDeltas returns all accumulated deltas and resets the tracker.
func (t *Tracker) FlushDeltas() []schemas.RuleTelemetryDelta {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.deltas) == 0 {
		return nil
	}
	out := make([]schemas.RuleTelemetryDelta, 0, len(t.deltas))
	for _, d := range t.deltas {
		out = append(out, *d)
	}
	t.deltas = make(map[string]*schemas.RuleTelemetryDelta)
	return out
}

// RestoreDeltas merges previously flushed deltas back into the tracker (e.g. after a failed CP sync).
func (t *Tracker) RestoreDeltas(deltas []schemas.RuleTelemetryDelta) {
	if len(deltas) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, src := range deltas {
		if src.RuleID == "" {
			continue
		}
		d, ok := t.deltas[src.RuleID]
		if !ok {
			copyDelta := src
			t.deltas[src.RuleID] = &copyDelta
			continue
		}
		d.ShadowMatch += src.ShadowMatch
		d.ShadowMismatch += src.ShadowMismatch
		d.CanaryMatch += src.CanaryMatch
		d.CanaryMismatch += src.CanaryMismatch
		d.CanaryError += src.CanaryError
		d.HitL1 += src.HitL1
		d.HitL2 += src.HitL2
		d.Miss += src.Miss
		d.Stale += src.Stale
		d.TotalLatencyMS += src.TotalLatencyMS
		d.HitLatencyMS += src.HitLatencyMS
		d.MissLatencyMS += src.MissLatencyMS
		d.BytesSaved += src.BytesSaved
		d.RequestCount += src.RequestCount
	}
}
