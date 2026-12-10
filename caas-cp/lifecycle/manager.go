package lifecycle

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"caas-cp/analyzer"
	"caas-cp/config"
	"caas-cp/metrics"
	"caas-cp/store"
	"caas-shared/keys"
	"caas-shared/normalize"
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

type proxyState struct {
	proxyID               string
	syncMode              string
	listenAddr            string
	adminAddr             string
	serviceIDs            []string
	routes                []schemas.ServiceRoute
	defaultServiceID      string
	defaultUpstream       string
	currentRulesetVersion     int64
	cachingDisabled           bool
	ignoredResponseHeaders    []string
	ignoredResponseHeadersSet bool
	flushEpoch                int64
	lastFlushEpoch        int64
	forceResync           bool
	cacheL1Bytes          int64
	cacheL1MaxBytes       int64
	cacheL1Items          int
	cacheL2Enabled        bool
	startedAt             *time.Time
	firstSeen             time.Time
	lastSeen              time.Time
	syncCount             int64
}

// Manager coordinates rule lifecycle transitions, monotonic ruleset versioning,
// SSE fan-out to connected proxies, proxy heartbeat tracking, and the live canary drift circuit breaker.
type Manager struct {
	repo store.Repository
	cfg  config.CircuitBreakerConfig

	mu            sync.Mutex
	proxies       map[string]*proxyState // proxyID -> live state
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
		proxies:       make(map[string]*proxyState),
		subscribers:   make(map[uint64]*sseSubscriber),
		canaryWindows: make(map[string][]canaryWindowEntry),
	}
}

// --- SSE Hub & Connected Proxy Registry ---

func (m *Manager) getOrCreateProxyLocked(proxyID string, now time.Time) *proxyState {
	st, ok := m.proxies[proxyID]
	if !ok {
		st = &proxyState{
			proxyID:   proxyID,
			firstSeen: now,
			lastSeen:  now,
		}
		m.proxies[proxyID] = st
	}
	return st
}

// Subscribe registers an SSE listener for ruleset/purge notifications and returns its event channel + cleanup func.
func (m *Manager) Subscribe(proxyID string) (<-chan schemas.SyncStreamEvent, func()) {
	now := time.Now().UTC()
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
		st := m.getOrCreateProxyLocked(proxyID, now)
		st.lastSeen = now
		if st.syncMode == "" {
			st.syncMode = "sse"
		}
	}
	active := m.countConnectedLocked(now)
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

func sendSSEEvent(sub *sseSubscriber, ev schemas.SyncStreamEvent) {
	select {
	case sub.ch <- ev:
	default:
		// Drop oldest unread notification so the proxy gets the latest event.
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
		sendSSEEvent(sub, ev)
	}
}

// SendToProxy pushes a targeted SSE notification to a specific proxy ID.
func (m *Manager) SendToProxy(proxyID, eventType string, version int64) {
	ev := schemas.SyncStreamEvent{
		Type:           eventType,
		RulesetVersion: version,
		TargetProxyID:  proxyID,
		Timestamp:      time.Now().UTC(),
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, sub := range m.subscribers {
		if sub.proxyID == proxyID {
			sendSSEEvent(sub, ev)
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
	for pid, st := range m.proxies {
		if now.Sub(st.lastSeen) <= proxyHeartbeatTTL {
			seen[pid] = struct{}{}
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

func (m *Manager) hasActiveSSELocked(proxyID string) bool {
	for _, sub := range m.subscribers {
		if sub.proxyID == proxyID {
			return true
		}
	}
	return false
}

func (m *Manager) toProxyInfoLocked(st *proxyState, latestVer int64, now time.Time) schemas.ProxyInfo {
	sseConnected := m.hasActiveSSELocked(st.proxyID)
	online := sseConnected || now.Sub(st.lastSeen) <= proxyHeartbeatTTL
	status := schemas.ProxyStatusOffline
	if online {
		status = schemas.ProxyStatusOnline
	}
	services := append([]string(nil), st.serviceIDs...)
	routes := append([]schemas.ServiceRoute(nil), st.routes...)
	var startedCopy *time.Time
	if st.startedAt != nil {
		t := *st.startedAt
		startedCopy = &t
	}
	return schemas.ProxyInfo{
		ProxyID:               st.proxyID,
		Status:                status,
		SSEConnected:          sseConnected,
		SyncMode:              st.syncMode,
		ListenAddr:            st.listenAddr,
		AdminAddr:             st.adminAddr,
		ServiceIDs:            services,
		Routes:                routes,
		DefaultServiceID:      st.defaultServiceID,
		DefaultUpstream:       st.defaultUpstream,
		CurrentRulesetVersion: st.currentRulesetVersion,
		LatestRulesetVersion:  latestVer,
		InSync:                 st.currentRulesetVersion == latestVer,
		CachingDisabled:        st.cachingDisabled,
		IgnoredResponseHeaders: append([]string(nil), st.ignoredResponseHeaders...),
		FlushEpoch:             st.flushEpoch,
		LastFlushEpoch:        st.lastFlushEpoch,
		CacheL1Bytes:          st.cacheL1Bytes,
		CacheL1MaxBytes:       st.cacheL1MaxBytes,
		CacheL1Items:          st.cacheL1Items,
		CacheL2Enabled:        st.cacheL2Enabled,
		StartedAt:             startedCopy,
		FirstSeen:             st.firstSeen,
		LastSeen:              st.lastSeen,
		SyncCount:             st.syncCount,
	}
}

// ListProxies returns all known connected and recently seen proxies with live metadata and control state.
func (m *Manager) ListProxies(ctx context.Context) (*schemas.ListProxiesResponse, error) {
	latestVer, err := m.repo.GetRulesetVersion(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()

	m.mu.Lock()
	out := make([]schemas.ProxyInfo, 0, len(m.proxies))
	for _, st := range m.proxies {
		out = append(out, m.toProxyInfoLocked(st, latestVer, now))
	}
	m.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].Status != out[j].Status {
			return out[i].Status == schemas.ProxyStatusOnline
		}
		return out[i].ProxyID < out[j].ProxyID
	})

	return &schemas.ListProxiesResponse{
		LatestRulesetVersion: latestVer,
		Proxies:              out,
	}, nil
}

// UpdateProxy updates operator-controlled runtime settings (such as caching bypass) on a single proxy.
func (m *Manager) UpdateProxy(ctx context.Context, proxyID string, req schemas.UpdateProxyRequest) (*schemas.ProxyInfo, error) {
	proxyID = strings.TrimSpace(proxyID)
	if proxyID == "" {
		return nil, fmt.Errorf("%w: proxy_id is required", ErrValidation)
	}
	latestVer, err := m.repo.GetRulesetVersion(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()

	m.mu.Lock()
	st, ok := m.proxies[proxyID]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("proxy %q: %w", proxyID, store.ErrNotFound)
	}
	if req.CachingDisabled != nil {
		st.cachingDisabled = *req.CachingDisabled
	}
	if req.IgnoredResponseHeaders != nil {
		st.ignoredResponseHeaders = keys.NormalizeHeaderList(*req.IgnoredResponseHeaders)
		st.ignoredResponseHeadersSet = true
	}
	info := m.toProxyInfoLocked(st, latestVer, now)
	m.mu.Unlock()

	m.SendToProxy(proxyID, "proxy_config_updated", latestVer)
	return &info, nil
}

// FlushProxyCache triggers an immediate local cache flush on a specific proxy.
func (m *Manager) FlushProxyCache(ctx context.Context, proxyID string) (*schemas.ProxyActionResponse, error) {
	proxyID = strings.TrimSpace(proxyID)
	if proxyID == "" {
		return nil, fmt.Errorf("%w: proxy_id is required", ErrValidation)
	}
	latestVer, err := m.repo.GetRulesetVersion(ctx)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	st, ok := m.proxies[proxyID]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("proxy %q: %w", proxyID, store.ErrNotFound)
	}
	st.flushEpoch++
	epoch := st.flushEpoch
	disabled := st.cachingDisabled
	m.mu.Unlock()

	m.SendToProxy(proxyID, "flush_cache", latestVer)
	return &schemas.ProxyActionResponse{
		ProxyID:         proxyID,
		Action:          "flush_cache",
		FlushEpoch:      epoch,
		CachingDisabled: disabled,
		RulesetVersion:  latestVer,
	}, nil
}

// ResyncProxy forces a full ruleset and service route reload on a specific proxy.
func (m *Manager) ResyncProxy(ctx context.Context, proxyID string) (*schemas.ProxyActionResponse, error) {
	proxyID = strings.TrimSpace(proxyID)
	if proxyID == "" {
		return nil, fmt.Errorf("%w: proxy_id is required", ErrValidation)
	}
	latestVer, err := m.repo.GetRulesetVersion(ctx)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	st, ok := m.proxies[proxyID]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("proxy %q: %w", proxyID, store.ErrNotFound)
	}
	st.forceResync = true
	epoch := st.flushEpoch
	disabled := st.cachingDisabled
	m.mu.Unlock()

	m.SendToProxy(proxyID, "resync", latestVer)
	return &schemas.ProxyActionResponse{
		ProxyID:         proxyID,
		Action:          "resync",
		FlushEpoch:      epoch,
		CachingDisabled: disabled,
		RulesetVersion:  latestVer,
	}, nil
}

// RemoveProxy removes a proxy from the in-memory registry and closes any active SSE stream for it.
func (m *Manager) RemoveProxy(_ context.Context, proxyID string) error {
	proxyID = strings.TrimSpace(proxyID)
	if proxyID == "" {
		return fmt.Errorf("%w: proxy_id is required", ErrValidation)
	}

	m.mu.Lock()
	if _, ok := m.proxies[proxyID]; !ok {
		m.mu.Unlock()
		return fmt.Errorf("proxy %q: %w", proxyID, store.ErrNotFound)
	}
	delete(m.proxies, proxyID)
	for id, sub := range m.subscribers {
		if sub.proxyID == proxyID {
			delete(m.subscribers, id)
			close(sub.ch)
		}
	}
	active := m.countConnectedLocked(time.Now().UTC())
	m.mu.Unlock()

	metrics.ConnectedProxies.Set(float64(active))
	return nil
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
	if !strings.Contains(req.Upstream, "://") && strings.Contains(req.Upstream, ":") {
		req.Upstream = "http://" + req.Upstream
	}
	parsedURL, err := url.Parse(req.Upstream)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		return nil, fmt.Errorf("%w: upstream must be a valid host:port or http(s):// URL", ErrValidation)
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
	changes := []schemas.RulesetFieldChange{
		{Field: "upstream", To: svc.Upstream},
	}
	if svc.PathPrefix != "" {
		changes = append(changes, schemas.RulesetFieldChange{Field: "path_prefix", To: svc.PathPrefix})
	}
	if svc.Host != "" {
		changes = append(changes, schemas.RulesetFieldChange{Field: "host", To: svc.Host})
	}
	m.recordHistory(ctx, schemas.RulesetHistoryEntry{
		ID:             newID("rsh"),
		RulesetVersion: ver,
		Action:         "service_updated",
		Actor:          "operator",
		ServiceID:      svc.ServiceID,
		Summary:        fmt.Sprintf("Configured service %s -> %s", svc.ServiceID, svc.Upstream),
		Changes:        changes,
		Timestamp:      time.Now().UTC(),
	})
	m.Broadcast("ruleset_updated", ver)
	return &svc, nil
}

func (m *Manager) DeleteService(ctx context.Context, serviceID string) error {
	serviceID = strings.TrimSpace(serviceID)
	if serviceID == "" {
		return fmt.Errorf("%w: service_id is required", ErrValidation)
	}
	if err := m.repo.DeleteService(ctx, serviceID); err != nil {
		return err
	}
	ver, err := m.repo.BumpRulesetVersion(ctx)
	if err != nil {
		return err
	}
	m.recordHistory(ctx, schemas.RulesetHistoryEntry{
		ID:             newID("rsh"),
		RulesetVersion: ver,
		Action:         "service_deleted",
		Actor:          "operator",
		ServiceID:      serviceID,
		Summary:        fmt.Sprintf("Removed Control Plane upstream route for %s", serviceID),
		Changes: []schemas.RulesetFieldChange{
			{Field: "upstream", To: "removed"},
		},
		Timestamp: time.Now().UTC(),
	})
	m.Broadcast("ruleset_updated", ver)
	return nil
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

	cacheKeyHeaders := sug.CacheKeyHeaders
	if req.CacheKeyHeaders != nil {
		cacheKeyHeaders = req.CacheKeyHeaders
	}
	if err := keys.ValidateCacheKeyHeaders(cacheKeyHeaders); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	cacheKeyHeaders = keys.NormalizeHeaderList(cacheKeyHeaders)

	includeBody := true
	if sug.IncludeRequestBody != nil {
		includeBody = *sug.IncludeRequestBody
	}
	if req.IncludeRequestBody != nil {
		includeBody = *req.IncludeRequestBody
	}

	bodyFields := sug.CacheKeyBodyFields
	if req.CacheKeyBodyFields != nil {
		bodyFields = req.CacheKeyBodyFields
	}
	bodyFields = keys.NormalizeBodyFields(bodyFields)

	var epIgnoredHeaders []string
	if ep, err := m.repo.GetEndpoint(ctx, sug.EndpointID); err == nil && ep != nil {
		epIgnoredHeaders = ep.IgnoredResponseHeaders
	}
	ignoredRespHeaders := keys.MergeHeaderLists(epIgnoredHeaders, sug.IgnoredResponseHeaders)
	if req.IgnoredResponseHeaders != nil {
		ignoredRespHeaders = keys.NormalizeHeaderList(req.IgnoredResponseHeaders)
	}

	now := time.Now().UTC()

	// Reuse existing rule for this endpoint if one already exists.
	existing, err := m.repo.GetRuleByEndpoint(ctx, sug.ServiceID, sug.Method, sug.RouteTemplate)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	var rule schemas.CacheRule
	var newVersion int64
	var historyAction string
	var historyChanges []schemas.RulesetFieldChange
	if existing != nil {
		before := *existing
		before.CacheKeyHeaders = append([]string(nil), existing.CacheKeyHeaders...)
		before.CacheKeyBodyFields = append([]string(nil), existing.CacheKeyBodyFields...)
		before.IgnoredResponseHeaders = append([]string(nil), existing.IgnoredResponseHeaders...)
		rule = *existing
		rule.Version++
		rule.CacheKeyHeaders = cacheKeyHeaders
		rule.IncludeRequestBody = &includeBody
		rule.CacheKeyBodyFields = bodyFields
		rule.IgnoredResponseHeaders = ignoredRespHeaders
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
		historyAction = "rule_updated"
		historyChanges = diffRules(&before, &rule)
	} else {
		rule = schemas.CacheRule{
			RuleID:                  newID("rule"),
			Version:                 1,
			ServiceID:               sug.ServiceID,
			Method:                  sug.Method,
			PathPattern:             sug.PathPattern,
			RouteTemplate:           sug.RouteTemplate,
			CacheKeyHeaders:         cacheKeyHeaders,
			IncludeRequestBody:      &includeBody,
			CacheKeyBodyFields:      bodyFields,
			IgnoredResponseHeaders:  ignoredRespHeaders,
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
		historyAction = "rule_created"
		historyChanges = diffRules(nil, &rule)
	}
	if err != nil {
		return nil, err
	}

	if err := m.repo.UpdateSuggestionStatus(ctx, sug.ID, schemas.SuggestionShadow, rule.RuleID); err != nil {
		return nil, err
	}

	m.recordHistory(ctx, schemas.RulesetHistoryEntry{
		ID:             newID("rsh"),
		RulesetVersion: newVersion,
		Action:         historyAction,
		Actor:          "suggestion",
		RuleID:         rule.RuleID,
		RuleVersion:    rule.Version,
		ServiceID:      rule.ServiceID,
		Method:         rule.Method,
		RouteTemplate:  rule.RouteTemplate,
		Summary:        fmt.Sprintf("Started shadow validation from suggestion (TTL %ds)", rule.TTLSeconds),
		Changes:        historyChanges,
		Timestamp:      now,
	})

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

	if err := keys.ValidateCacheKeyHeaders(req.CacheKeyHeaders); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	cacheKeyHeaders := keys.NormalizeHeaderList(req.CacheKeyHeaders)
	includeBody := true
	if req.IncludeRequestBody != nil {
		includeBody = *req.IncludeRequestBody
	}
	bodyFields := keys.NormalizeBodyFields(req.CacheKeyBodyFields)
	ignoredRespHeaders := keys.NormalizeHeaderList(req.IgnoredResponseHeaders)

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
		CacheKeyHeaders:         cacheKeyHeaders,
		IncludeRequestBody:      &includeBody,
		CacheKeyBodyFields:      bodyFields,
		IgnoredResponseHeaders:  ignoredRespHeaders,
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

	m.recordHistory(ctx, schemas.RulesetHistoryEntry{
		ID:             newID("rsh"),
		RulesetVersion: newVersion,
		Action:         "rule_created",
		Actor:          "operator",
		RuleID:         rule.RuleID,
		RuleVersion:    rule.Version,
		ServiceID:      rule.ServiceID,
		Method:         rule.Method,
		RouteTemplate:  rule.RouteTemplate,
		Summary:        fmt.Sprintf("Created manual %s rule (TTL %ds)", rule.Phase, rule.TTLSeconds),
		Changes:        diffRules(nil, &rule),
		Timestamp:      now,
	})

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
	before := *rule
	before.CacheKeyHeaders = append([]string(nil), rule.CacheKeyHeaders...)
	before.CacheKeyBodyFields = append([]string(nil), rule.CacheKeyBodyFields...)
	before.IgnoredResponseHeaders = append([]string(nil), rule.IgnoredResponseHeaders...)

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
		if err := keys.ValidateCacheKeyHeaders(req.CacheKeyHeaders); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrValidation, err)
		}
		rule.CacheKeyHeaders = keys.NormalizeHeaderList(req.CacheKeyHeaders)
	}
	if req.IncludeRequestBody != nil {
		v := *req.IncludeRequestBody
		rule.IncludeRequestBody = &v
	}
	if req.CacheKeyBodyFields != nil {
		rule.CacheKeyBodyFields = keys.NormalizeBodyFields(req.CacheKeyBodyFields)
	}
	if req.IgnoredResponseHeaders != nil {
		rule.IgnoredResponseHeaders = keys.NormalizeHeaderList(req.IgnoredResponseHeaders)
	}
	if req.StatusReason != nil {
		rule.StatusReason = strings.TrimSpace(*req.StatusReason)
	}

	rule.Version++
	rule.UpdatedAt = time.Now().UTC()

	newVersion, err := m.repo.UpdateRule(ctx, *rule)
	if err != nil {
		return nil, err
	}

	changes := diffRules(&before, rule)
	m.recordHistory(ctx, schemas.RulesetHistoryEntry{
		ID:             newID("rsh"),
		RulesetVersion: newVersion,
		Action:         "rule_updated",
		Actor:          "operator",
		RuleID:         rule.RuleID,
		RuleVersion:    rule.Version,
		ServiceID:      rule.ServiceID,
		Method:         rule.Method,
		RouteTemplate:  rule.RouteTemplate,
		Summary:        summarizeRuleChanges("Updated rule settings", changes),
		Changes:        changes,
		Timestamp:      rule.UpdatedAt,
	})

	m.Broadcast("ruleset_updated", newVersion)
	m.refreshRuleMetrics(ctx)

	stats, _ := m.repo.GetRuleStats(ctx, rule.RuleID)
	if stats == nil {
		stats = &schemas.RuleRuntimeStats{RuleID: rule.RuleID}
	}
	return &schemas.RuleWithStats{Rule: *rule, Stats: *stats}, nil
}

func (m *Manager) DeleteRule(ctx context.Context, ruleID string) error {
	existing, _ := m.repo.GetRule(ctx, ruleID)
	newVersion, err := m.repo.DeleteRule(ctx, ruleID)
	if err != nil {
		return err
	}
	entry := schemas.RulesetHistoryEntry{
		ID:             newID("rsh"),
		RulesetVersion: newVersion,
		Action:         "rule_deleted",
		Actor:          "operator",
		RuleID:         ruleID,
		Summary:        "Deleted cache rule",
		Timestamp:      time.Now().UTC(),
	}
	if existing != nil {
		entry.RuleVersion = existing.Version
		entry.ServiceID = existing.ServiceID
		entry.Method = existing.Method
		entry.RouteTemplate = existing.RouteTemplate
		entry.Summary = fmt.Sprintf("Deleted %s rule (was TTL %ds)", existing.Phase, existing.TTLSeconds)
		entry.Changes = []schemas.RulesetFieldChange{
			{Field: "phase", From: existing.Phase, To: "deleted"},
			{Field: "ttl_seconds", From: fmt.Sprintf("%ds", existing.TTLSeconds), To: "—"},
		}
	}
	m.recordHistory(ctx, entry)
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
	before := *rule

	rule.Phase = schemas.PhaseLive
	rule.StatusReason = ""
	rule.Version++
	rule.UpdatedAt = time.Now().UTC()

	newVersion, err := m.repo.UpdateRule(ctx, *rule)
	if err != nil {
		return nil, err
	}

	m.recordHistory(ctx, schemas.RulesetHistoryEntry{
		ID:             newID("rsh"),
		RulesetVersion: newVersion,
		Action:         "rule_promoted",
		Actor:          "operator",
		RuleID:         rule.RuleID,
		RuleVersion:    rule.Version,
		ServiceID:      rule.ServiceID,
		Method:         rule.Method,
		RouteTemplate:  rule.RouteTemplate,
		Summary:        fmt.Sprintf("Promoted rule from %s to live (TTL %ds)", before.Phase, rule.TTLSeconds),
		Changes:        diffRules(&before, rule),
		Timestamp:      rule.UpdatedAt,
	})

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
	before := *rule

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

	m.recordHistory(ctx, schemas.RulesetHistoryEntry{
		ID:             newID("rsh"),
		RulesetVersion: newVersion,
		Action:         "rule_rolled_back",
		Actor:          "operator",
		RuleID:         rule.RuleID,
		RuleVersion:    rule.Version,
		ServiceID:      rule.ServiceID,
		Method:         rule.Method,
		RouteTemplate:  rule.RouteTemplate,
		Summary:        fmt.Sprintf("Rolled back rule from %s to %s (%s)", before.Phase, target, reason),
		Changes:        diffRules(&before, rule),
		Timestamp:      rule.UpdatedAt,
	})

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
	before := *rule

	rule.PurgeEpoch++
	rule.UpdatedAt = time.Now().UTC()

	newVersion, err := m.repo.UpdateRule(ctx, *rule)
	if err != nil {
		return nil, err
	}

	m.recordHistory(ctx, schemas.RulesetHistoryEntry{
		ID:             newID("rsh"),
		RulesetVersion: newVersion,
		Action:         "rule_purged",
		Actor:          "operator",
		RuleID:         rule.RuleID,
		RuleVersion:    rule.Version,
		ServiceID:      rule.ServiceID,
		Method:         rule.Method,
		RouteTemplate:  rule.RouteTemplate,
		Summary:        fmt.Sprintf("Purged cached entries (epoch %d -> %d)", before.PurgeEpoch, rule.PurgeEpoch),
		Changes:        diffRules(&before, rule),
		Timestamp:      rule.UpdatedAt,
	})

	m.Broadcast("purge", newVersion)
	return &schemas.PurgeRuleResponse{
		RuleID:         rule.RuleID,
		PurgeEpoch:     rule.PurgeEpoch,
		RulesetVersion: newVersion,
	}, nil
}

// PauseAllRules is an emergency kill-switch that immediately pauses all active (live and shadow) rules.
func (m *Manager) PauseAllRules(ctx context.Context, req schemas.PauseAllRulesRequest) (*schemas.PauseAllRulesResponse, error) {
	serviceID := strings.TrimSpace(req.ServiceID)
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "emergency_pause_all"
	}

	existing, err := m.repo.ListRules(ctx, "", serviceID)
	if err != nil {
		return nil, err
	}

	var livePaused, shadowPaused int
	var affectedRules []schemas.CacheRule
	for _, r := range existing {
		if r.Phase == schemas.PhasePaused {
			continue
		}
		if r.Phase == schemas.PhaseLive {
			livePaused++
		} else if r.Phase == schemas.PhaseShadow {
			shadowPaused++
		}
		affectedRules = append(affectedRules, r)
	}

	pausedCount, newVersion, err := m.repo.PauseAllRules(ctx, serviceID, reason)
	if err != nil {
		return nil, err
	}

	if pausedCount > 0 {
		for _, r := range affectedRules {
			m.resetCanaryWindow(r.RuleID)
			r.Phase = schemas.PhasePaused
			m.syncLinkedSuggestionStatus(ctx, r)
		}

		scope := "all services"
		if serviceID != "" {
			scope = fmt.Sprintf("service %s", serviceID)
		}
		m.recordHistory(ctx, schemas.RulesetHistoryEntry{
			ID:             newID("rsh"),
			RulesetVersion: newVersion,
			Action:         "emergency_pause_all",
			Actor:          "operator",
			ServiceID:      serviceID,
			Summary:        fmt.Sprintf("Emergency paused %d active rules across %s (%d live, %d shadow) — %s", pausedCount, scope, livePaused, shadowPaused, reason),
			Changes: []schemas.RulesetFieldChange{
				{Field: "phase", From: fmt.Sprintf("%d live, %d shadow", livePaused, shadowPaused), To: "paused"},
				{Field: "status_reason", To: reason},
			},
			Timestamp: time.Now().UTC(),
		})

		m.Broadcast("ruleset_updated", newVersion)
		m.refreshRuleMetrics(ctx)
	}

	return &schemas.PauseAllRulesResponse{
		PausedCount:    pausedCount,
		LivePaused:     livePaused,
		ShadowPaused:   shadowPaused,
		RulesetVersion: newVersion,
		Reason:         reason,
	}, nil
}

// --- Proxy Sync & Live Drift Circuit Breaker ---

// HandleProxySync processes proxy heartbeat, persists telemetry deltas, evaluates live canary drift
// for automatic circuit-breaker demotion, and returns the updated ruleset when version changed.
func (m *Manager) HandleProxySync(ctx context.Context, req schemas.SyncRequest) (*schemas.SyncResponse, error) {
	now := time.Now().UTC()

	var cachingDisabled bool
	var ignoredResponseHeaders []string
	var flushEpoch int64
	var forceResync bool

	if req.ProxyID != "" {
		m.mu.Lock()
		st := m.getOrCreateProxyLocked(req.ProxyID, now)
		st.lastSeen = now
		st.syncCount++
		st.currentRulesetVersion = req.CurrentRulesetVersion
		if len(req.ServiceIDs) > 0 {
			st.serviceIDs = append([]string(nil), req.ServiceIDs...)
		}
		if req.Routes != nil {
			st.routes = append([]schemas.ServiceRoute(nil), req.Routes...)
		}
		if req.DefaultServiceID != "" {
			st.defaultServiceID = req.DefaultServiceID
		}
		if req.DefaultUpstream != "" {
			st.defaultUpstream = req.DefaultUpstream
		}
		if req.ListenAddr != "" {
			st.listenAddr = req.ListenAddr
		}
		if req.AdminAddr != "" {
			st.adminAddr = req.AdminAddr
		}
		if req.SyncMode != "" {
			st.syncMode = req.SyncMode
		}
		st.cacheL1Bytes = req.CacheL1Bytes
		if req.CacheL1MaxBytes > 0 {
			st.cacheL1MaxBytes = req.CacheL1MaxBytes
		}
		st.cacheL1Items = req.CacheL1Items
		st.cacheL2Enabled = req.CacheL2Enabled
		if req.LastFlushEpoch > st.lastFlushEpoch {
			st.lastFlushEpoch = req.LastFlushEpoch
		}
		if req.StartedAt != nil {
			t := *req.StartedAt
			st.startedAt = &t
		}

		if !st.ignoredResponseHeadersSet && len(req.IgnoredResponseHeaders) > 0 {
			st.ignoredResponseHeaders = keys.NormalizeHeaderList(req.IgnoredResponseHeaders)
		}

		cachingDisabled = st.cachingDisabled
		ignoredResponseHeaders = append([]string(nil), st.ignoredResponseHeaders...)
		flushEpoch = st.flushEpoch
		forceResync = st.forceResync
		st.forceResync = false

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

	changed := req.CurrentRulesetVersion != ver || forceResync
	resp := &schemas.SyncResponse{
		RulesetVersion:         ver,
		Changed:                changed,
		CachingDisabled:        cachingDisabled,
		IgnoredResponseHeaders: ignoredResponseHeaders,
		FlushEpoch:             flushEpoch,
		ServerTime:             now,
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
		allEndpoints, err := m.repo.ListEndpoints(ctx, "", "")
		if err != nil {
			return nil, err
		}
		var policies []schemas.EndpointHeaderPolicy
		for _, ep := range allEndpoints {
			if len(ep.IgnoredResponseHeaders) == 0 {
				continue
			}
			policies = append(policies, schemas.EndpointHeaderPolicy{
				ServiceID:              ep.ServiceID,
				Method:                 ep.Method,
				PathPattern:            normalize.TemplateToPathPattern(ep.RouteTemplate),
				RouteTemplate:          ep.RouteTemplate,
				IgnoredResponseHeaders: append([]string(nil), ep.IgnoredResponseHeaders...),
			})
		}
		resp.Rules = allRules
		resp.Services = allServices
		resp.EndpointPolicies = policies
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

	before := *rule
	rule.Phase = schemas.PhaseShadow
	rule.StatusReason = "auto_demoted_drift"
	rule.Version++
	rule.UpdatedAt = now

	newVersion, err := m.repo.UpdateRule(ctx, *rule)
	if err != nil {
		log.Printf("[CIRCUIT-BREAKER] failed to demote rule=%s: %v", rule.RuleID, err)
		return
	}

	m.recordHistory(ctx, schemas.RulesetHistoryEntry{
		ID:             newID("rsh"),
		RulesetVersion: newVersion,
		Action:         "circuit_breaker_demoted",
		Actor:          "circuit_breaker",
		RuleID:         rule.RuleID,
		RuleVersion:    rule.Version,
		ServiceID:      rule.ServiceID,
		Method:         rule.Method,
		RouteTemplate:  rule.RouteTemplate,
		Summary:        fmt.Sprintf("Auto-demoted live -> shadow on %.1f%% canary drift (%d samples)", driftRate*100, samples),
		Changes:        diffRules(&before, rule),
		Timestamp:      now,
	})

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

func endpointKey(serviceID, method, routeTemplate string) string {
	return serviceID + "|" + method + "|" + routeTemplate
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func enrichRuleStats(st schemas.RuleRuntimeStats, ep *schemas.EndpointProfile) schemas.RuleRuntimeStats {
	requestsSaved := st.HitL1 + st.HitL2 + st.Stale
	if st.RequestsSaved == 0 && requestsSaved > 0 {
		st.RequestsSaved = requestsSaved
	}

	baseline := st.AvgMissLatencyMS
	if ep != nil && ep.LatencyP50MS > 0 {
		baseline = ep.LatencyP50MS
	}
	st.BaselineUpstreamMS = round2(baseline)

	avgHit := st.AvgHitLatencyMS
	if avgHit <= 0 && st.RequestsSaved > 0 && st.AvgLatencyMS > 0 {
		avgHit = st.AvgLatencyMS
		if baseline > 0 && avgHit > baseline {
			avgHit = baseline
		}
	}
	st.AvgHitLatencyMS = round2(avgHit)
	st.AvgMissLatencyMS = round2(st.AvgMissLatencyMS)

	if st.RequestsSaved > 0 && baseline > 0 {
		savedPerReq := baseline - avgHit
		if savedPerReq < 0 {
			savedPerReq = 0
		}
		st.TotalTimeSavedMS = round2(float64(st.RequestsSaved) * savedPerReq)
	}

	if st.BytesSaved == 0 && st.RequestsSaved > 0 && ep != nil && ep.AvgResponseBytes > 0 {
		st.BytesSaved = st.RequestsSaved * ep.AvgResponseBytes
	}

	return st
}

func (m *Manager) findEndpointProfile(ctx context.Context, serviceID, method, routeTemplate string) *schemas.EndpointProfile {
	epID := analyzer.EndpointID(serviceID, method, routeTemplate)
	if ep, err := m.repo.GetEndpoint(ctx, epID); err == nil && ep != nil {
		return ep
	}
	endpoints, err := m.repo.ListEndpoints(ctx, serviceID, "")
	if err != nil {
		return nil
	}
	for i := range endpoints {
		if endpoints[i].ServiceID == serviceID && endpoints[i].Method == method && endpoints[i].RouteTemplate == routeTemplate {
			return &endpoints[i]
		}
	}
	return nil
}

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
	endpoints, err := m.repo.ListEndpoints(ctx, serviceID, "")
	if err != nil {
		return nil, err
	}
	epByKey := make(map[string]*schemas.EndpointProfile, len(endpoints))
	for i := range endpoints {
		ep := &endpoints[i]
		epByKey[endpointKey(ep.ServiceID, ep.Method, ep.RouteTemplate)] = ep
	}

	out := make([]schemas.RuleWithStats, 0, len(ruleList))
	for _, r := range ruleList {
		st, ok := statsMap[r.RuleID]
		if !ok {
			st = schemas.RuleRuntimeStats{RuleID: r.RuleID}
		}
		st = enrichRuleStats(st, epByKey[endpointKey(r.ServiceID, r.Method, r.RouteTemplate)])
		out = append(out, schemas.RuleWithStats{Rule: r, Stats: st})
	}
	return &schemas.ListRulesResponse{
		RulesetVersion: ver,
		Rules:          out,
	}, nil
}

// UpdateEndpoint toggles operator-controlled visibility for a discovered endpoint.
// When hidden=true, any active cache rule is immediately switched to Proxy (paused) mode
// and any pending suggestion is dismissed so traffic continues proxying directly to upstream.
func (m *Manager) UpdateEndpoint(ctx context.Context, id string, req schemas.UpdateEndpointRequest) (*schemas.EndpointProfile, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("%w: endpoint id is required", ErrValidation)
	}
	if req.Hidden == nil && req.IgnoredResponseHeaders == nil {
		return m.repo.GetEndpoint(ctx, id)
	}

	var (
		ep  *schemas.EndpointProfile
		err error
	)

	if req.IgnoredResponseHeaders != nil {
		before, getErr := m.repo.GetEndpoint(ctx, id)
		if getErr != nil {
			return nil, getErr
		}
		normalized := keys.NormalizeHeaderList(*req.IgnoredResponseHeaders)
		ep, err = m.repo.SetEndpointIgnoredResponseHeaders(ctx, id, normalized)
		if err != nil {
			return nil, err
		}
		ver, bumpErr := m.repo.BumpRulesetVersion(ctx)
		if bumpErr != nil {
			return nil, bumpErr
		}
		fromHdrs := strings.Join(before.IgnoredResponseHeaders, ", ")
		if fromHdrs == "" {
			fromHdrs = "none"
		}
		toHdrs := strings.Join(normalized, ", ")
		if toHdrs == "" {
			toHdrs = "none"
		}
		m.recordHistory(ctx, schemas.RulesetHistoryEntry{
			ID:             newID("rsh"),
			RulesetVersion: ver,
			Action:         "endpoint_updated",
			Actor:          "operator",
			ServiceID:      ep.ServiceID,
			Method:         ep.Method,
			RouteTemplate:  ep.RouteTemplate,
			Summary:        fmt.Sprintf("Updated ignored response headers for %s %s (%s -> %s)", ep.Method, ep.RouteTemplate, fromHdrs, toHdrs),
			Changes: []schemas.RulesetFieldChange{
				{Field: "ignored_response_headers", From: fromHdrs, To: toHdrs},
			},
			Timestamp: time.Now().UTC(),
		})
		m.Broadcast("ruleset_updated", ver)
	}

	if req.Hidden != nil {
		ep, err = m.repo.SetEndpointHidden(ctx, id, *req.Hidden)
		if err != nil {
			return nil, err
		}

		if *req.Hidden {
			// Ensure the endpoint stays in Proxy mode (no caching) while hidden.
			if rule, err := m.repo.GetRuleByEndpoint(ctx, ep.ServiceID, ep.Method, ep.RouteTemplate); err == nil && rule != nil {
				if rule.Phase != schemas.PhasePaused {
					if _, err := m.RollbackRule(ctx, rule.RuleID, schemas.RollbackRuleRequest{
						TargetPhase: schemas.PhasePaused,
						Reason:      "endpoint_hidden",
					}); err != nil {
						log.Printf("caas-cp lifecycle: failed to pause rule %s for hidden endpoint %s: %v", rule.RuleID, ep.ID, err)
					}
				}
			}
			// Dismiss any pending suggestion so hidden endpoints stay out of the inbox.
			if sug, err := m.repo.GetSuggestionByEndpoint(ctx, ep.ID); err == nil && sug != nil {
				if sug.Status == schemas.SuggestionPending {
					_ = m.repo.UpdateSuggestionStatus(ctx, sug.ID, schemas.SuggestionDismissed, sug.RuleID)
				}
			}
		} else {
			// When unhiding, restore a previously dismissed suggestion (without an active rule) back to pending.
			if sug, err := m.repo.GetSuggestionByEndpoint(ctx, ep.ID); err == nil && sug != nil {
				if sug.Status == schemas.SuggestionDismissed && sug.RuleID == "" {
					_ = m.repo.UpdateSuggestionStatus(ctx, sug.ID, schemas.SuggestionPending, "")
				}
			}
		}
	}

	return ep, nil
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
	ep := m.findEndpointProfile(ctx, serviceID, method, routeTemplate)
	enriched := enrichRuleStats(*st, ep)
	return &schemas.RuleWithStats{Rule: *rule, Stats: enriched}, nil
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

	epByKey := make(map[string]*schemas.EndpointProfile, len(endpoints))
	epByID := make(map[string]*schemas.EndpointProfile, len(endpoints))
	var totalEndpointRequests int64
	var overheadWeightedReqs int64
	var overheadP50Sum float64
	var overheadP95Sum float64
	var visibleEndpoints int
	for i := range endpoints {
		ep := &endpoints[i]
		epByKey[endpointKey(ep.ServiceID, ep.Method, ep.RouteTemplate)] = ep
		epByID[ep.ID] = ep
		if !ep.Hidden {
			visibleEndpoints++
		}
		totalEndpointRequests += ep.TotalRequests
		if ep.TotalRequests > 0 && (ep.ProxyOverheadP50MS > 0 || ep.ProxyOverheadP95MS > 0) {
			overheadWeightedReqs += ep.TotalRequests
			overheadP50Sum += float64(ep.TotalRequests) * ep.ProxyOverheadP50MS
			overheadP95Sum += float64(ep.TotalRequests) * ep.ProxyOverheadP95MS
		}
	}

	pendingSuggestions := 0
	sugCounts := map[string]int{
		schemas.SuggestionPending:   0,
		schemas.SuggestionShadow:    0,
		schemas.SuggestionLive:      0,
		schemas.SuggestionDismissed: 0,
	}
	var potentialSuggestionsCount int
	var potentialSavedReqPerMin float64
	var potentialTimeSavedMSPerMin float64
	for _, s := range suggestions {
		sugCounts[s.Status]++
		if s.Status == schemas.SuggestionPending {
			pendingSuggestions++
		}
		if s.Status == schemas.SuggestionPending || s.Status == schemas.SuggestionShadow {
			potentialSuggestionsCount++
			ep := epByKey[endpointKey(s.ServiceID, s.Method, s.RouteTemplate)]
			if ep == nil && s.EndpointID != "" {
				ep = epByID[s.EndpointID]
			}
			if ep != nil && ep.RequestsPerMinute > 0 {
				hitRate := s.SimulatedHitRate
				if hitRate <= 0 && s.EstimatedLoadReductionPct > 0 {
					hitRate = s.EstimatedLoadReductionPct / 100.0
				}
				if hitRate > 0 {
					potentialSavedReqPerMin += ep.RequestsPerMinute * hitRate
				}
				if s.EstimatedLatencySavedMS > 0 {
					potentialTimeSavedMSPerMin += ep.RequestsPerMinute * s.EstimatedLatencySavedMS
				}
			}
		}
	}
	for status, cnt := range sugCounts {
		metrics.SuggestionsTotal.WithLabelValues(status).Set(float64(cnt))
	}

	var shadowCount, liveCount int
	var totalHits, totalMisses, totalStale int64
	var totalShadowMatch, totalShadowMismatch int64
	var estimatedSavedReqMin float64

	var upstreamRequestsAvoided int64
	var totalTimeSavedMS float64
	var bandwidthSavedBytes int64
	var weightedLatencyReqs int64
	var baselineLatencySum float64
	var servedLatencySum float64

	for _, r := range allRules {
		switch r.Phase {
		case schemas.PhaseShadow:
			shadowCount++
		case schemas.PhaseLive:
			liveCount++
		}

		rawStats, ok := statsMap[r.RuleID]
		if !ok {
			continue
		}
		ep := epByKey[endpointKey(r.ServiceID, r.Method, r.RouteTemplate)]
		rawHitMS := rawStats.AvgHitLatencyMS
		rawMissMS := rawStats.AvgMissLatencyMS
		st := enrichRuleStats(rawStats, ep)

		hits := st.HitL1 + st.HitL2
		totalHits += hits
		totalMisses += st.Miss
		totalStale += st.Stale
		totalShadowMatch += st.ShadowMatch
		totalShadowMismatch += st.ShadowMismatch

		upstreamRequestsAvoided += st.RequestsSaved
		totalTimeSavedMS += st.TotalTimeSavedMS
		bandwidthSavedBytes += st.BytesSaved

		totalRuleReqs := st.RequestsSaved + st.Miss
		if totalRuleReqs > 0 && st.BaselineUpstreamMS > 0 {
			weightedLatencyReqs += totalRuleReqs
			baselineLatencySum += float64(totalRuleReqs) * st.BaselineUpstreamMS

			hasSplit := (st.RequestsSaved == 0 || rawHitMS > 0) && (st.Miss == 0 || rawMissMS > 0)
			if hasSplit {
				servedLatencySum += float64(st.RequestsSaved)*rawHitMS + float64(st.Miss)*rawMissMS
			} else if st.AvgLatencyMS > 0 {
				servedLatencySum += float64(totalRuleReqs) * st.AvgLatencyMS
			} else {
				missLat := st.AvgMissLatencyMS
				if missLat <= 0 {
					missLat = st.BaselineUpstreamMS
				}
				servedLatencySum += float64(st.RequestsSaved)*st.AvgHitLatencyMS + float64(st.Miss)*missLat
			}
		}

		if r.Phase == schemas.PhaseLive && st.HitRate > 0 {
			if ep != nil && ep.RequestsPerMinute > 0 {
				estimatedSavedReqMin += ep.RequestsPerMinute * st.HitRate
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

	totalRequestsObserved := totalEndpointRequests + upstreamRequestsAvoided
	trafficReductionPct := 0.0
	if totalRequestsObserved > 0 {
		trafficReductionPct = (float64(upstreamRequestsAvoided) / float64(totalRequestsObserved)) * 100.0
	}

	var avgBaselineMS, avgServedMS, latencyReductionPct float64
	if weightedLatencyReqs > 0 {
		avgBaselineMS = baselineLatencySum / float64(weightedLatencyReqs)
		avgServedMS = servedLatencySum / float64(weightedLatencyReqs)
		if avgBaselineMS > 0 {
			latencyReductionPct = ((avgBaselineMS - avgServedMS) / avgBaselineMS) * 100.0
			if latencyReductionPct < 0 {
				latencyReductionPct = 0
			}
			if latencyReductionPct > 100 {
				latencyReductionPct = 100
			}
		}
	}

	var avgProxyOverheadMS, p95ProxyOverheadMS float64
	if overheadWeightedReqs > 0 {
		avgProxyOverheadMS = overheadP50Sum / float64(overheadWeightedReqs)
		p95ProxyOverheadMS = overheadP95Sum / float64(overheadWeightedReqs)
	}

	return &schemas.OverviewStats{
		ConnectedProxies:     m.ConnectedProxies(),
		ServicesCount:        len(services),
		DiscoveredEndpoints:  visibleEndpoints,
		PendingSuggestions:   pendingSuggestions,
		ShadowRulesCount:     shadowCount,
		LiveRulesCount:       liveCount,
		OverallHitRate:       math.Round(overallHitRate*10000) / 10000,
		TotalCacheHits:       totalHits,
		TotalCacheMisses:     totalMisses,
		AvgShadowAccuracy:    math.Round(avgShadowAccuracy*10000) / 10000,
		EstimatedSavedReqMin: round2(estimatedSavedReqMin),
		Benefits: schemas.CacheBenefits{
			UpstreamRequestsAvoided:    upstreamRequestsAvoided,
			TotalRequestsObserved:      totalRequestsObserved,
			TrafficReductionPct:        round2(trafficReductionPct),
			TotalTimeSavedMS:           round2(totalTimeSavedMS),
			AvgBaselineLatencyMS:       round2(avgBaselineMS),
			AvgServedLatencyMS:         round2(avgServedMS),
			LatencyReductionPct:        round2(latencyReductionPct),
			AvgProxyOverheadMS:         round2(avgProxyOverheadMS),
			P95ProxyOverheadMS:         round2(p95ProxyOverheadMS),
			BandwidthSavedBytes:        bandwidthSavedBytes,
			PotentialSavedReqPerMin:    round2(potentialSavedReqPerMin),
			PotentialTimeSavedMSPerMin: round2(potentialTimeSavedMSPerMin),
			PotentialSuggestionsCount:  potentialSuggestionsCount,
		},
		RecentBreakerEvents: breakerEvents,
	}, nil
}

// --- Internal Helpers ---

func (m *Manager) ListRulesetHistory(ctx context.Context, limit int, serviceID, ruleID string) (*schemas.ListRulesetHistoryResponse, error) {
	ver, err := m.repo.GetRulesetVersion(ctx)
	if err != nil {
		return nil, err
	}
	entries, err := m.repo.ListRulesetHistory(ctx, limit, serviceID, ruleID)
	if err != nil {
		return nil, err
	}
	return &schemas.ListRulesetHistoryResponse{
		CurrentRulesetVersion: ver,
		Entries:               entries,
	}, nil
}

func (m *Manager) recordHistory(ctx context.Context, entry schemas.RulesetHistoryEntry) {
	if err := m.repo.RecordRulesetHistory(ctx, entry); err != nil {
		log.Printf("[LIFECYCLE] failed to record ruleset history v%d (%s): %v", entry.RulesetVersion, entry.Action, err)
	}
}

func diffRules(before, after *schemas.CacheRule) []schemas.RulesetFieldChange {
	if after == nil {
		return nil
	}
	changes := make([]schemas.RulesetFieldChange, 0)
	if before == nil {
		changes = append(changes,
			schemas.RulesetFieldChange{Field: "phase", To: after.Phase},
			schemas.RulesetFieldChange{Field: "ttl_seconds", To: fmt.Sprintf("%ds", after.TTLSeconds)},
			schemas.RulesetFieldChange{Field: "enable_background_refresh", To: fmt.Sprintf("%t", after.EnableBackgroundRefresh)},
		)
		if after.EnableBackgroundRefresh {
			changes = append(changes, schemas.RulesetFieldChange{Field: "refresh_interval_seconds", To: fmt.Sprintf("%ds", after.RefreshIntervalSeconds)})
		}
		if after.StaleIfErrorSeconds > 0 {
			changes = append(changes, schemas.RulesetFieldChange{Field: "stale_if_error_seconds", To: fmt.Sprintf("%ds", after.StaleIfErrorSeconds)})
		}
		if len(after.CacheKeyHeaders) > 0 {
			changes = append(changes, schemas.RulesetFieldChange{Field: "cache_key_headers", To: strings.Join(after.CacheKeyHeaders, ", ")})
		}
		if !after.ShouldIncludeRequestBody() {
			changes = append(changes, schemas.RulesetFieldChange{Field: "include_request_body", To: "false"})
		}
		if len(after.CacheKeyBodyFields) > 0 {
			changes = append(changes, schemas.RulesetFieldChange{Field: "cache_key_body_fields", To: strings.Join(after.CacheKeyBodyFields, ", ")})
		}
		if len(after.IgnoredResponseHeaders) > 0 {
			changes = append(changes, schemas.RulesetFieldChange{Field: "ignored_response_headers", To: strings.Join(after.IgnoredResponseHeaders, ", ")})
		}
		return changes
	}

	if before.Phase != after.Phase {
		changes = append(changes, schemas.RulesetFieldChange{Field: "phase", From: before.Phase, To: after.Phase})
	}
	if before.TTLSeconds != after.TTLSeconds {
		changes = append(changes, schemas.RulesetFieldChange{
			Field: "ttl_seconds",
			From:  fmt.Sprintf("%ds", before.TTLSeconds),
			To:    fmt.Sprintf("%ds", after.TTLSeconds),
		})
	}
	if before.EnableBackgroundRefresh != after.EnableBackgroundRefresh {
		changes = append(changes, schemas.RulesetFieldChange{
			Field: "enable_background_refresh",
			From:  fmt.Sprintf("%t", before.EnableBackgroundRefresh),
			To:    fmt.Sprintf("%t", after.EnableBackgroundRefresh),
		})
	}
	if before.RefreshIntervalSeconds != after.RefreshIntervalSeconds {
		changes = append(changes, schemas.RulesetFieldChange{
			Field: "refresh_interval_seconds",
			From:  fmt.Sprintf("%ds", before.RefreshIntervalSeconds),
			To:    fmt.Sprintf("%ds", after.RefreshIntervalSeconds),
		})
	}
	if before.StaleIfErrorSeconds != after.StaleIfErrorSeconds {
		changes = append(changes, schemas.RulesetFieldChange{
			Field: "stale_if_error_seconds",
			From:  fmt.Sprintf("%ds", before.StaleIfErrorSeconds),
			To:    fmt.Sprintf("%ds", after.StaleIfErrorSeconds),
		})
	}
	if math.Abs(before.CanarySampleRate-after.CanarySampleRate) > 1e-6 {
		changes = append(changes, schemas.RulesetFieldChange{
			Field: "canary_sample_rate",
			From:  fmt.Sprintf("%.1f%%", before.CanarySampleRate*100),
			To:    fmt.Sprintf("%.1f%%", after.CanarySampleRate*100),
		})
	}
	if math.Abs(before.MaxDriftRate-after.MaxDriftRate) > 1e-6 {
		changes = append(changes, schemas.RulesetFieldChange{
			Field: "max_drift_rate",
			From:  fmt.Sprintf("%.1f%%", before.MaxDriftRate*100),
			To:    fmt.Sprintf("%.1f%%", after.MaxDriftRate*100),
		})
	}
	beforeHdrs := strings.Join(before.CacheKeyHeaders, ", ")
	afterHdrs := strings.Join(after.CacheKeyHeaders, ", ")
	if beforeHdrs != afterHdrs {
		if beforeHdrs == "" {
			beforeHdrs = "none"
		}
		if afterHdrs == "" {
			afterHdrs = "none"
		}
		changes = append(changes, schemas.RulesetFieldChange{
			Field: "cache_key_headers",
			From:  beforeHdrs,
			To:    afterHdrs,
		})
	}
	if before.ShouldIncludeRequestBody() != after.ShouldIncludeRequestBody() {
		changes = append(changes, schemas.RulesetFieldChange{
			Field: "include_request_body",
			From:  fmt.Sprintf("%t", before.ShouldIncludeRequestBody()),
			To:    fmt.Sprintf("%t", after.ShouldIncludeRequestBody()),
		})
	}
	beforeBodyFields := strings.Join(before.CacheKeyBodyFields, ", ")
	afterBodyFields := strings.Join(after.CacheKeyBodyFields, ", ")
	if beforeBodyFields != afterBodyFields {
		if beforeBodyFields == "" {
			beforeBodyFields = "full body"
		}
		if afterBodyFields == "" {
			afterBodyFields = "full body"
		}
		changes = append(changes, schemas.RulesetFieldChange{
			Field: "cache_key_body_fields",
			From:  beforeBodyFields,
			To:    afterBodyFields,
		})
	}
	beforeIgnored := strings.Join(before.IgnoredResponseHeaders, ", ")
	afterIgnored := strings.Join(after.IgnoredResponseHeaders, ", ")
	if beforeIgnored != afterIgnored {
		if beforeIgnored == "" {
			beforeIgnored = "none"
		}
		if afterIgnored == "" {
			afterIgnored = "none"
		}
		changes = append(changes, schemas.RulesetFieldChange{
			Field: "ignored_response_headers",
			From:  beforeIgnored,
			To:    afterIgnored,
		})
	}
	if before.PurgeEpoch != after.PurgeEpoch {
		changes = append(changes, schemas.RulesetFieldChange{
			Field: "purge_epoch",
			From:  fmt.Sprintf("%d", before.PurgeEpoch),
			To:    fmt.Sprintf("%d", after.PurgeEpoch),
		})
	}
	if before.StatusReason != after.StatusReason {
		fromReason := before.StatusReason
		if fromReason == "" {
			fromReason = "none"
		}
		toReason := after.StatusReason
		if toReason == "" {
			toReason = "cleared"
		}
		changes = append(changes, schemas.RulesetFieldChange{
			Field: "status_reason",
			From:  fromReason,
			To:    toReason,
		})
	}
	return changes
}

func summarizeRuleChanges(fallback string, changes []schemas.RulesetFieldChange) string {
	if len(changes) == 0 {
		return fallback
	}
	parts := make([]string, 0, len(changes))
	for _, c := range changes {
		if c.From != "" {
			parts = append(parts, fmt.Sprintf("%s: %s -> %s", c.Field, c.From, c.To))
		} else {
			parts = append(parts, fmt.Sprintf("%s: %s", c.Field, c.To))
		}
	}
	return strings.Join(parts, ", ")
}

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
