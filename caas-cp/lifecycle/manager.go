package lifecycle

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"sync"
	"time"

	"caas-cp/analyzer"
	"caas-cp/config"
	"caas-cp/metrics"
	"caas-cp/store"
	"caas-shared/rules"
	"caas-shared/schemas"
)

// ErrValidation indicates an invalid operator request payload (maps to HTTP 400).
var ErrValidation = errors.New("validation error")

const proxyHeartbeatTTL = 60 * time.Second

type canaryWindowEntry struct {
	ts       time.Time
	match    int64
	mismatch int64
	errCount int64
}

type sseSubscriber struct {
	id      uint64
	proxyID string
	ch      chan schemas.SyncStreamEvent
}

// Manager coordinates rule lifecycle transitions, monotonic ruleset versioning,
// SSE fan-out to connected proxies, proxy heartbeat tracking, and the live canary drift circuit breaker.
type Manager struct {
	repo store.Repository
	cfg  config.CircuitBreakerConfig

	mu            sync.Mutex
	proxies       map[string]time.Time // proxyID -> last seen
	nextSubID     uint64
	subscribers   map[uint64]*sseSubscriber
	canaryWindows map[string][]canaryWindowEntry // ruleID -> recent canary deltas
}

// NewManager creates a lifecycle Manager backed by repo.
func NewManager(repo store.Repository, cfg config.CircuitBreakerConfig) *Manager {
	if cfg.MinCanarySamples <= 0 {
		cfg.MinCanarySamples = 8
	}
	if cfg.DefaultMaxDriftRate <= 0 || cfg.DefaultMaxDriftRate > 1 {
		cfg.DefaultMaxDriftRate = 0.05
	}
	if cfg.WindowSeconds <= 0 {
		cfg.WindowSeconds = 300
	}
	return &Manager{
		repo:          repo,
		cfg:           cfg,
		proxies:       make(map[string]time.Time),
		subscribers:   make(map[uint64]*sseSubscriber),
		canaryWindows: make(map[string][]canaryWindowEntry),
	}
}

// --- SSE Hub & Connected Proxy Registry ---

// Subscribe registers an SSE listener for ruleset/purge notifications and returns its event channel + cleanup func.
func (m *Manager) Subscribe(proxyID string) (<-chan schemas.SyncStreamEvent, func()) {
	m.mu.Lock()
	m.nextSubID++
	id := m.nextSubID
	sub := &sseSubscriber{
		id:      id,
		proxyID: proxyID,
		ch:      make(chan schemas.SyncStreamEvent, 16),
	}
	m.subscribers[id] = sub
	if proxyID != "" {
		m.proxies[proxyID] = time.Now().UTC()
	}
	active := m.countConnectedLocked(time.Now().UTC())
	m.mu.Unlock()

	metrics.ConnectedProxies.Set(float64(active))

	unsub := func() {
		m.mu.Lock()
		if s, ok := m.subscribers[id]; ok {
			delete(m.subscribers, id)
			close(s.ch)
		}
		active := m.countConnectedLocked(time.Now().UTC())
		m.mu.Unlock()
		metrics.ConnectedProxies.Set(float64(active))
	}
	return sub.ch, unsub
}

// Broadcast notifies all connected SSE clients of a ruleset version bump or purge event.
func (m *Manager) Broadcast(eventType string, version int64) {
	ev := schemas.SyncStreamEvent{
		Type:           eventType,
		RulesetVersion: version,
		Timestamp:      time.Now().UTC(),
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, sub := range m.subscribers {
		select {
		case sub.ch <- ev:
		default:
			// Drop oldest unread notification so the proxy gets the latest version.
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- ev:
			default:
			}
		}
	}
}

// ConnectedProxies returns the number of proxies seen within the heartbeat TTL or actively subscribed via SSE.
func (m *Manager) ConnectedProxies() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.countConnectedLocked(time.Now().UTC())
}

func (m *Manager) countConnectedLocked(now time.Time) int {
	seen := make(map[string]struct{})
	for pid, ts := range m.proxies {
		if now.Sub(ts) <= proxyHeartbeatTTL {
			seen[pid] = struct{}{}
		} else {
			delete(m.proxies, pid)
		}
	}
	for _, sub := range m.subscribers {
		if sub.proxyID != "" {
			seen[sub.proxyID] = struct{}{}
		} else {
			seen[fmt.Sprintf("anon-%d", sub.id)] = struct{}{}
		}
	}
	return len(seen)
}

// --- Services ---

func (m *Manager) UpsertService(ctx context.Context, req schemas.CreateServiceRequest) (*schemas.ServiceRoute, error) {
	req.ServiceID = strings.TrimSpace(req.ServiceID)
	req.Upstream = strings.TrimSpace(req.Upstream)
	if req.ServiceID == "" {
		return nil, fmt.Errorf("%w: service_id is required", ErrValidation)
	}
	if req.Upstream == "" {
		return nil, fmt.Errorf("%w: upstream is required", ErrValidation)
	}

	svc := schemas.ServiceRoute{
		ServiceID:   req.ServiceID,
		Upstream:    req.Upstream,
		Host:        strings.TrimSpace(req.Host),
		PathPrefix:  strings.TrimSpace(req.PathPrefix),
		StripPrefix: req.StripPrefix,
	}
	if err := m.repo.UpsertService(ctx, svc); err != nil {
		return nil, err
	}
	ver, err := m.repo.BumpRulesetVersion(ctx)
	if err != nil {
		return nil, err
	}
	m.Broadcast("ruleset_updated", ver)
	return &svc, nil
}

// --- Suggestions Lifecycle ---

func (m *Manager) ShadowFromSuggestion(ctx context.Context, suggestionID string, req schemas.ShadowSuggestionRequest) (*schemas.RuleWithStats, error) {
	sug, err := m.repo.GetSuggestion(ctx, suggestionID)
	if err != nil {
		return nil, err
	}

	ttl := sug.SuggestedTTLSeconds
	if req.TTLSeconds != nil {
		ttl = *req.TTLSeconds
	}
	if ttl <= 0 {
		return nil, fmt.Errorf("%w: ttl_seconds must be positive", ErrValidation)
	}

	enableRefresh := sug.EnableBackgroundRefresh
	if req.EnableBackgroundRefresh != nil {
		enableRefresh = *req.EnableBackgroundRefresh
	}
	refreshInterval := sug.RefreshIntervalSeconds
	if req.RefreshIntervalSeconds != nil {
		refreshInterval = *req.RefreshIntervalSeconds
	}
	if enableRefresh && refreshInterval <= 0 {
		refreshInterval = defaultRefreshInterval(ttl)
	}

	staleIfError := 60
	if req.StaleIfErrorSeconds != nil {
		staleIfError = *req.StaleIfErrorSeconds
	}
	if staleIfError < 0 {
		return nil, fmt.Errorf("%w: stale_if_error_seconds cannot be negative", ErrValidation)
	}

	canaryRate := 0.05
	if req.CanarySampleRate != nil {
		canaryRate = *req.CanarySampleRate
	}
	if canaryRate < 0 || canaryRate > 1 {
		return nil, fmt.Errorf("%w: canary_sample_rate must be between 0 and 1", ErrValidation)
	}

	maxDrift := m.cfg.DefaultMaxDriftRate
	if req.MaxDriftRate != nil {
		maxDrift = *req.MaxDriftRate
	}
	if maxDrift <= 0 || maxDrift > 1 {
		return nil, fmt.Errorf("%w: max_drift_rate must be in (0, 1]", ErrValidation)
	}

	if err := rules.ValidatePattern(sug.PathPattern); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrValidation, err)
	}

	now := time.Now().UTC()

	// Reuse existing rule for this endpoint if one already exists.
	existing, err := m.repo.GetRuleByEndpoint(ctx, sug.ServiceID, sug.Method, sug.RouteTemplate)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	var rule schemas.CacheRule
	var newVersion int64
	if existing != nil {
		rule = *existing
		rule.Version++
		rule.TTLSeconds = ttl
		rule.EnableBackgroundRefresh = enableRefresh
		rule.RefreshIntervalSeconds = refreshInterval
		rule.StaleIfErrorSeconds = staleIfError
		rule.CanarySampleRate = canaryRate
		rule.MaxDriftRate = maxDrift
		rule.Phase = schemas.PhaseShadow
		rule.StatusReason = ""
		rule.UpdatedAt = now
		newVersion, err = m.repo.UpdateRule(ctx, rule)
	} else {
		rule = schemas.CacheRule{
			RuleID:                  newID("rule"),
			Version:                 1,
			ServiceID:               sug.ServiceID,
			Method:                  sug.Method,
			PathPattern:             sug.PathPattern,
			RouteTemplate:           sug.RouteTemplate,
			TTLSeconds:              ttl,
			EnableBackgroundRefresh: enableRefresh,
			RefreshIntervalSeconds:  refreshInterval,
			StaleIfErrorSeconds:     staleIfError,
			CanarySampleRate:        canaryRate,
			MaxDriftRate:            maxDrift,
			Phase:                   schemas.PhaseShadow,
			PurgeEpoch:              1,
			CreatedAt:               now,
			UpdatedAt:               now,
		}
		newVersion, err = m.repo.CreateRule(ctx, rule)
	}
	if err != nil {
		return nil, err
	}

	if err := m.repo.UpdateSuggestionStatus(ctx, sug.ID, schemas.SuggestionShadow, rule.RuleID); err != nil {
		return nil, err
	}

	m.resetCanaryWindow(rule.RuleID)
	m.Broadcast("ruleset_updated", newVersion)
	m.refreshRuleMetrics(ctx)

	stats, _ := m.repo.GetRuleStats(ctx, rule.RuleID)
	if stats == nil {
		stats = &schemas.RuleRuntimeStats{RuleID: rule.RuleID}
	}
	return &schemas.RuleWithStats{Rule: rule, Stats: *stats}, nil
}

func (m *Manager) DismissSuggestion(ctx context.Context, suggestionID string) (*schemas.Suggestion, error) {
	sug, err := m.repo.GetSuggestion(ctx, suggestionID)
	if err != nil {
		return nil, err
	}
	if err := m.repo.UpdateSuggestionStatus(ctx, sug.ID, schemas.SuggestionDismissed, sug.RuleID); err != nil {
		return nil, err
	}
	return m.repo.GetSuggestion(ctx, suggestionID)
}

// --- Rule CRUD & State Transitions ---

func (m *Manager) CreateRule(ctx context.Context, req schemas.CreateRuleRequest) (*schemas.RuleWithStats, error) {
	req.ServiceID = strings.TrimSpace(req.ServiceID)
	req.Method = strings.ToUpper(strings.TrimSpace(req.Method))
	req.PathPattern = strings.TrimSpace(req.PathPattern)
	req.RouteTemplate = strings.TrimSpace(req.RouteTemplate)

	if req.ServiceID == "" {
		return nil, fmt.Errorf("%w: service_id is required", ErrValidation)
	}
	if req.Method == "" {
		req.Method = "GET"
	}
	if err := rules.ValidatePattern(req.PathPattern); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if req.RouteTemplate == "" {
		req.RouteTemplate = req.PathPattern
	}
	if req.TTLSeconds <= 0 {
		return nil, fmt.Errorf("%w: ttl_seconds must be positive", ErrValidation)
	}

	phase := strings.ToLower(strings.TrimSpace(req.Phase))
	if phase == "" {
		phase = schemas.PhaseShadow
	}
	if phase != schemas.PhaseShadow && phase != schemas.PhaseLive && phase != schemas.PhasePaused {
		return nil, fmt.Errorf("%w: invalid phase %q (expected shadow, live, or paused)", ErrValidation, phase)
	}

	canaryRate := req.CanarySampleRate
	if canaryRate <= 0 {
		canaryRate = 0.05
	}
	if canaryRate > 1 {
		return nil, fmt.Errorf("%w: canary_sample_rate must be between 0 and 1", ErrValidation)
	}

	maxDrift := req.MaxDriftRate
	if maxDrift <= 0 {
		maxDrift = m.cfg.DefaultMaxDriftRate
	}
	if maxDrift > 1 {
		return nil, fmt.Errorf("%w: max_drift_rate must be in (0, 1]", ErrValidation)
	}

	staleIfError := req.StaleIfErrorSeconds
	if staleIfError == 0 {
		staleIfError = 60
	}
	if staleIfError < 0 {
		return nil, fmt.Errorf("%w: stale_if_error_seconds cannot be negative", ErrValidation)
	}

	refreshInterval := req.RefreshIntervalSeconds
	if req.EnableBackgroundRefresh && refreshInterval <= 0 {
		refreshInterval = defaultRefreshInterval(req.TTLSeconds)
	}

	now := time.Now().UTC()
	rule := schemas.CacheRule{
		RuleID:                  newID("rule"),
		Version:                 1,
		ServiceID:               req.ServiceID,
		Method:                  req.Method,
		PathPattern:             req.PathPattern,
		RouteTemplate:           req.RouteTemplate,
		CacheKeyHeaders:         req.CacheKeyHeaders,
		TTLSeconds:              req.TTLSeconds,
		EnableBackgroundRefresh: req.EnableBackgroundRefresh,
		RefreshIntervalSeconds:  refreshInterval,
		StaleIfErrorSeconds:     staleIfError,
		CanarySampleRate:        canaryRate,
		MaxDriftRate:            maxDrift,
		Phase:                   phase,
		PurgeEpoch:              1,
		CreatedAt:               now,
		UpdatedAt:               now,
	}

	newVersion, err := m.repo.CreateRule(ctx, rule)
	if err != nil {
		return nil, err
	}

	m.syncLinkedSuggestionStatus(ctx, rule)
	m.Broadcast("ruleset_updated", newVersion)
	m.refreshRuleMetrics(ctx)

	return &schemas.RuleWithStats{
		Rule:  rule,
		Stats: schemas.RuleRuntimeStats{RuleID: rule.RuleID},
	}, nil
}

func (m *Manager) UpdateRule(ctx context.Context, ruleID string, req schemas.UpdateRuleRequest) (*schemas.RuleWithStats, error) {
	rule, err := m.repo.GetRule(ctx, ruleID)
	if err != nil {
		return nil, err
	}

	if req.TTLSeconds != nil {
		if *req.TTLSeconds <= 0 {
			return nil, fmt.Errorf("%w: ttl_seconds must be positive", ErrValidation)
		}
		rule.TTLSeconds = *req.TTLSeconds
	}
	if req.EnableBackgroundRefresh != nil {
		rule.EnableBackgroundRefresh = *req.EnableBackgroundRefresh
	}
	if req.RefreshIntervalSeconds != nil {
		if *req.RefreshIntervalSeconds < 0 {
			return nil, fmt.Errorf("%w: refresh_interval_seconds cannot be negative", ErrValidation)
		}
		rule.RefreshIntervalSeconds = *req.RefreshIntervalSeconds
	}
	if rule.EnableBackgroundRefresh && rule.RefreshIntervalSeconds <= 0 {
		rule.RefreshIntervalSeconds = defaultRefreshInterval(rule.TTLSeconds)
	}
	if req.StaleIfErrorSeconds != nil {
		if *req.StaleIfErrorSeconds < 0 {
			return nil, fmt.Errorf("%w: stale_if_error_seconds cannot be negative", ErrValidation)
		}
		rule.StaleIfErrorSeconds = *req.StaleIfErrorSeconds
	}
	if req.CanarySampleRate != nil {
		if *req.CanarySampleRate < 0 || *req.CanarySampleRate > 1 {
			return nil, fmt.Errorf("%w: canary_sample_rate must be between 0 and 1", ErrValidation)
		}
		rule.CanarySampleRate = *req.CanarySampleRate
	}
	if req.MaxDriftRate != nil {
		if *req.MaxDriftRate <= 0 || *req.MaxDriftRate > 1 {
			return nil, fmt.Errorf("%w: max_drift_rate must be in (0, 1]", ErrValidation)
		}
		rule.MaxDriftRate = *req.MaxDriftRate
	}
	if req.CacheKeyHeaders != nil {
		rule.CacheKeyHeaders = req.CacheKeyHeaders
	}

	rule.Version++
	rule.UpdatedAt = time.Now().UTC()

	newVersion, err := m.repo.UpdateRule(ctx, *rule)
	if err != nil {
		return nil, err
	}

	m.Broadcast("ruleset_updated", newVersion)
	m.refreshRuleMetrics(ctx)

	stats, _ := m.repo.GetRuleStats(ctx, rule.RuleID)
	if stats == nil {
		stats = &schemas.RuleRuntimeStats{RuleID: rule.RuleID}
	}
	return &schemas.RuleWithStats{Rule: *rule, Stats: *stats}, nil
}

func (m *Manager) DeleteRule(ctx context.Context, ruleID string) error {
	newVersion, err := m.repo.DeleteRule(ctx, ruleID)
	if err != nil {
		return err
	}
	m.resetCanaryWindow(ruleID)
	m.Broadcast("ruleset_updated", newVersion)
	m.refreshRuleMetrics(ctx)
	return nil
}

func (m *Manager) PromoteRule(ctx context.Context, ruleID string) (*schemas.RuleWithStats, error) {
	rule, err := m.repo.GetRule(ctx, ruleID)
	if err != nil {
		return nil, err
	}

	rule.Phase = schemas.PhaseLive
	rule.StatusReason = ""
	rule.Version++
	rule.UpdatedAt = time.Now().UTC()

	newVersion, err := m.repo.UpdateRule(ctx, *rule)
	if err != nil {
		return nil, err
	}

	m.resetCanaryWindow(rule.RuleID)
	m.syncLinkedSuggestionStatus(ctx, *rule)
	m.Broadcast("ruleset_updated", newVersion)
	m.refreshRuleMetrics(ctx)

	stats, _ := m.repo.GetRuleStats(ctx, rule.RuleID)
	if stats == nil {
		stats = &schemas.RuleRuntimeStats{RuleID: rule.RuleID}
	}
	return &schemas.RuleWithStats{Rule: *rule, Stats: *stats}, nil
}

func (m *Manager) RollbackRule(ctx context.Context, ruleID string, req schemas.RollbackRuleRequest) (*schemas.RuleWithStats, error) {
	rule, err := m.repo.GetRule(ctx, ruleID)
	if err != nil {
		return nil, err
	}

	target := strings.ToLower(strings.TrimSpace(req.TargetPhase))
	if target == "" {
		target = schemas.PhaseShadow
	}
	if target != schemas.PhaseShadow && target != schemas.PhasePaused {
		return nil, fmt.Errorf("%w: target_phase must be shadow or paused", ErrValidation)
	}

	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "manual_rollback"
	}

	rule.Phase = target
	rule.StatusReason = reason
	rule.Version++
	rule.UpdatedAt = time.Now().UTC()

	newVersion, err := m.repo.UpdateRule(ctx, *rule)
	if err != nil {
		return nil, err
	}

	m.resetCanaryWindow(rule.RuleID)
	m.syncLinkedSuggestionStatus(ctx, *rule)
	m.Broadcast("ruleset_updated", newVersion)
	m.refreshRuleMetrics(ctx)

	stats, _ := m.repo.GetRuleStats(ctx, rule.RuleID)
	if stats == nil {
		stats = &schemas.RuleRuntimeStats{RuleID: rule.RuleID}
	}
	return &schemas.RuleWithStats{Rule: *rule, Stats: *stats}, nil
}

func (m *Manager) PurgeRule(ctx context.Context, ruleID string) (*schemas.PurgeRuleResponse, error) {
	rule, err := m.repo.GetRule(ctx, ruleID)
	if err != nil {
		return nil, err
	}

	rule.PurgeEpoch++
	rule.UpdatedAt = time.Now().UTC()

	newVersion, err := m.repo.UpdateRule(ctx, *rule)
	if err != nil {
		return nil, err
	}

	m.Broadcast("purge", newVersion)
	return &schemas.PurgeRuleResponse{
		RuleID:         rule.RuleID,
		PurgeEpoch:     rule.PurgeEpoch,
		RulesetVersion: newVersion,
	}, nil
}

// --- Proxy Sync & Live Drift Circuit Breaker ---

// HandleProxySync processes proxy heartbeat, persists telemetry deltas, evaluates live canary drift
// for automatic circuit-breaker demotion, and returns the updated ruleset when version changed.
func (m *Manager) HandleProxySync(ctx context.Context, req schemas.SyncRequest) (*schemas.SyncResponse, error) {
	now := time.Now().UTC()

	if req.ProxyID != "" {
		m.mu.Lock()
		m.proxies[req.ProxyID] = now
		active := m.countConnectedLocked(now)
		m.mu.Unlock()
		metrics.ConnectedProxies.Set(float64(active))
	}
	metrics.ProxySyncsTotal.Inc()

	for _, delta := range req.TelemetryDeltas {
		if delta.RuleID == "" {
			continue
		}
		if _, err := m.repo.ApplyRuleTelemetryDelta(ctx, delta); err != nil {
			log.Printf("[LIFECYCLE] apply telemetry delta rule=%s error: %v", delta.RuleID, err)
			continue
		}
		if delta.CanaryMatch > 0 || delta.CanaryMismatch > 0 || delta.CanaryError > 0 {
			m.evaluateCircuitBreaker(ctx, delta, now)
		}
	}

	ver, err := m.repo.GetRulesetVersion(ctx)
	if err != nil {
		return nil, err
	}

	resp := &schemas.SyncResponse{
		RulesetVersion: ver,
		Changed:        req.CurrentRulesetVersion != ver,
		ServerTime:     now,
	}
	if resp.Changed {
		allRules, err := m.repo.ListRules(ctx, "", "")
		if err != nil {
			return nil, err
		}
		allServices, err := m.repo.ListServices(ctx)
		if err != nil {
			return nil, err
		}
		resp.Rules = allRules
		resp.Services = allServices
	}
	return resp, nil
}

func (m *Manager) evaluateCircuitBreaker(ctx context.Context, delta schemas.RuleTelemetryDelta, now time.Time) {
	rule, err := m.repo.GetRule(ctx, delta.RuleID)
	if err != nil || rule == nil || rule.Phase != schemas.PhaseLive {
		return
	}

	windowDur := time.Duration(m.cfg.WindowSeconds) * time.Second
	cutoff := now.Add(-windowDur)

	m.mu.Lock()
	entries := m.canaryWindows[rule.RuleID]
	pruned := entries[:0]
	for _, e := range entries {
		if !e.ts.Before(cutoff) {
			pruned = append(pruned, e)
		}
	}
	pruned = append(pruned, canaryWindowEntry{
		ts:       now,
		match:    delta.CanaryMatch,
		mismatch: delta.CanaryMismatch,
		errCount: delta.CanaryError,
	})
	m.canaryWindows[rule.RuleID] = pruned

	var totalMatch, totalMismatch, totalErr int64
	for _, e := range pruned {
		totalMatch += e.match
		totalMismatch += e.mismatch
		totalErr += e.errCount
	}
	m.mu.Unlock()

	samples := totalMatch + totalMismatch
	if samples < int64(m.cfg.MinCanarySamples) {
		return
	}

	driftRate := float64(totalMismatch) / float64(samples)
	maxDrift := rule.MaxDriftRate
	if maxDrift <= 0 {
		maxDrift = m.cfg.DefaultMaxDriftRate
	}

	if driftRate <= maxDrift {
		return
	}

	// Trip the circuit breaker: demote live -> shadow immediately.
	log.Printf(
		"[CIRCUIT-BREAKER] demoting rule=%s (%s %s) live -> shadow: drift=%.2f%% > max=%.2f%% (samples=%d, errors=%d)",
		rule.RuleID, rule.ServiceID, rule.RouteTemplate, driftRate*100, maxDrift*100, samples, totalErr,
	)

	rule.Phase = schemas.PhaseShadow
	rule.StatusReason = "auto_demoted_drift"
	rule.Version++
	rule.UpdatedAt = now

	newVersion, err := m.repo.UpdateRule(ctx, *rule)
	if err != nil {
		log.Printf("[CIRCUIT-BREAKER] failed to demote rule=%s: %v", rule.RuleID, err)
		return
	}

	ev := schemas.CircuitBreakerEvent{
		ID:            newID("cb"),
		RuleID:        rule.RuleID,
		ServiceID:     rule.ServiceID,
		RouteTemplate: rule.RouteTemplate,
		FromPhase:     schemas.PhaseLive,
		ToPhase:       schemas.PhaseShadow,
		Reason:        "auto_demoted_drift",
		DriftRate:     math.Round(driftRate*10000) / 10000,
		SampleCount:   samples,
		Timestamp:     now,
	}
	if err := m.repo.RecordBreakerEvent(ctx, ev); err != nil {
		log.Printf("[CIRCUIT-BREAKER] failed to record breaker event: %v", err)
	}

	m.resetCanaryWindow(rule.RuleID)
	m.syncLinkedSuggestionStatus(ctx, *rule)
	metrics.CircuitBreakerTripsTotal.WithLabelValues(rule.ServiceID, rule.RouteTemplate, "auto_demoted_drift").Inc()
	m.Broadcast("ruleset_updated", newVersion)
	m.refreshRuleMetrics(ctx)
}

// --- Read Helpers & Dashboard Overview ---

func (m *Manager) ListRulesWithStats(ctx context.Context, phase, serviceID string) (*schemas.ListRulesResponse, error) {
	ver, err := m.repo.GetRulesetVersion(ctx)
	if err != nil {
		return nil, err
	}
	ruleList, err := m.repo.ListRules(ctx, phase, serviceID)
	if err != nil {
		return nil, err
	}
	statsMap, err := m.repo.ListRuleStats(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]schemas.RuleWithStats, 0, len(ruleList))
	for _, r := range ruleList {
		st, ok := statsMap[r.RuleID]
		if !ok {
			st = schemas.RuleRuntimeStats{RuleID: r.RuleID}
		}
		out = append(out, schemas.RuleWithStats{Rule: r, Stats: st})
	}
	return &schemas.ListRulesResponse{
		RulesetVersion: ver,
		Rules:          out,
	}, nil
}

func (m *Manager) GetRuleWithStatsByEndpoint(ctx context.Context, serviceID, method, routeTemplate string) (*schemas.RuleWithStats, error) {
	rule, err := m.repo.GetRuleByEndpoint(ctx, serviceID, method, routeTemplate)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	st, err := m.repo.GetRuleStats(ctx, rule.RuleID)
	if err != nil {
		return nil, err
	}
	return &schemas.RuleWithStats{Rule: *rule, Stats: *st}, nil
}

func (m *Manager) Overview(ctx context.Context) (*schemas.OverviewStats, error) {
	services, err := m.repo.ListServices(ctx)
	if err != nil {
		return nil, err
	}
	endpoints, err := m.repo.ListEndpoints(ctx, "", "")
	if err != nil {
		return nil, err
	}
	suggestions, err := m.repo.ListSuggestions(ctx, "", "")
	if err != nil {
		return nil, err
	}
	allRules, err := m.repo.ListRules(ctx, "", "")
	if err != nil {
		return nil, err
	}
	statsMap, err := m.repo.ListRuleStats(ctx)
	if err != nil {
		return nil, err
	}
	breakerEvents, err := m.repo.ListBreakerEvents(ctx, 20)
	if err != nil {
		return nil, err
	}
	if breakerEvents == nil {
		breakerEvents = []schemas.CircuitBreakerEvent{}
	}

	epRPM := make(map[string]float64, len(endpoints))
	for _, ep := range endpoints {
		epRPM[ep.ServiceID+"|"+ep.Method+"|"+ep.RouteTemplate] = ep.RequestsPerMinute
	}

	pendingSuggestions := 0
	sugCounts := map[string]int{
		schemas.SuggestionPending:   0,
		schemas.SuggestionShadow:    0,
		schemas.SuggestionLive:      0,
		schemas.SuggestionDismissed: 0,
	}
	for _, s := range suggestions {
		sugCounts[s.Status]++
		if s.Status == schemas.SuggestionPending {
			pendingSuggestions++
		}
	}
	for status, cnt := range sugCounts {
		metrics.SuggestionsTotal.WithLabelValues(status).Set(float64(cnt))
	}

	var shadowCount, liveCount int
	var totalHits, totalMisses, totalStale int64
	var totalShadowMatch, totalShadowMismatch int64
	var estimatedSavedReqMin float64

	for _, r := range allRules {
		switch r.Phase {
		case schemas.PhaseShadow:
			shadowCount++
		case schemas.PhaseLive:
			liveCount++
		}

		st, ok := statsMap[r.RuleID]
		if !ok {
			continue
		}
		hits := st.HitL1 + st.HitL2
		totalHits += hits
		totalMisses += st.Miss
		totalStale += st.Stale
		totalShadowMatch += st.ShadowMatch
		totalShadowMismatch += st.ShadowMismatch

		if r.Phase == schemas.PhaseLive && st.HitRate > 0 {
			if rpm, ok := epRPM[r.ServiceID+"|"+r.Method+"|"+r.RouteTemplate]; ok && rpm > 0 {
				estimatedSavedReqMin += rpm * st.HitRate
			}
		}
	}

	overallHitRate := 0.0
	if denom := totalHits + totalMisses + totalStale; denom > 0 {
		overallHitRate = float64(totalHits) / float64(denom)
	}
	avgShadowAccuracy := 0.0
	if denom := totalShadowMatch + totalShadowMismatch; denom > 0 {
		avgShadowAccuracy = float64(totalShadowMatch) / float64(denom)
	}

	return &schemas.OverviewStats{
		ConnectedProxies:     m.ConnectedProxies(),
		ServicesCount:        len(services),
		DiscoveredEndpoints:  len(endpoints),
		PendingSuggestions:   pendingSuggestions,
		ShadowRulesCount:     shadowCount,
		LiveRulesCount:       liveCount,
		OverallHitRate:       math.Round(overallHitRate*10000) / 10000,
		TotalCacheHits:       totalHits,
		TotalCacheMisses:     totalMisses,
		AvgShadowAccuracy:    math.Round(avgShadowAccuracy*10000) / 10000,
		EstimatedSavedReqMin: math.Round(estimatedSavedReqMin*100) / 100,
		RecentBreakerEvents:  breakerEvents,
	}, nil
}

// --- Internal Helpers ---

func (m *Manager) resetCanaryWindow(ruleID string) {
	m.mu.Lock()
	delete(m.canaryWindows, ruleID)
	m.mu.Unlock()
}

func (m *Manager) syncLinkedSuggestionStatus(ctx context.Context, rule schemas.CacheRule) {
	epID := analyzer.EndpointID(rule.ServiceID, rule.Method, rule.RouteTemplate)
	sug, err := m.repo.GetSuggestionByEndpoint(ctx, epID)
	if err != nil || sug == nil {
		return
	}
	var targetStatus string
	switch rule.Phase {
	case schemas.PhaseShadow:
		targetStatus = schemas.SuggestionShadow
	case schemas.PhaseLive:
		targetStatus = schemas.SuggestionLive
	default:
		return
	}
	_ = m.repo.UpdateSuggestionStatus(ctx, sug.ID, targetStatus, rule.RuleID)
}

func (m *Manager) refreshRuleMetrics(ctx context.Context) {
	allRules, err := m.repo.ListRules(ctx, "", "")
	if err != nil {
		return
	}
	metrics.RulesTotal.Reset()
	counts := make(map[[2]string]float64)
	for _, r := range allRules {
		counts[[2]string{r.ServiceID, r.Phase}]++
	}
	for k, v := range counts {
		metrics.RulesTotal.WithLabelValues(k[0], k[1]).Set(v)
	}
}

func defaultRefreshInterval(ttl int) int {
	v := int(math.Floor(float64(ttl) * 0.8))
	if v < 1 {
		v = 1
	}
	if v >= ttl && ttl > 1 {
		v = ttl - 1
	}
	return v
}

func newID(prefix string) string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}
