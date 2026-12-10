package schemas

import "time"

// ErrorResponse is the standard JSON error payload returned by caas-cp REST endpoints.
type ErrorResponse struct {
	Error string `json:"error"`
}

// CreateServiceRequest registers or updates a routed upstream service.
type CreateServiceRequest struct {
	ServiceID   string `json:"service_id"`
	Upstream    string `json:"upstream"`
	Host        string `json:"host,omitempty"`
	PathPrefix  string `json:"path_prefix,omitempty"`
	StripPrefix bool   `json:"strip_prefix,omitempty"`
}

// ShadowSuggestionRequest moves a pending suggestion into Shadow mode with optional overrides.
type ShadowSuggestionRequest struct {
	TTLSeconds              *int     `json:"ttl_seconds,omitempty"`
	EnableBackgroundRefresh *bool    `json:"enable_background_refresh,omitempty"`
	RefreshIntervalSeconds  *int     `json:"refresh_interval_seconds,omitempty"`
	StaleIfErrorSeconds     *int     `json:"stale_if_error_seconds,omitempty"`
	CanarySampleRate        *float64 `json:"canary_sample_rate,omitempty"`
	MaxDriftRate            *float64 `json:"max_drift_rate,omitempty"`
	CacheKeyHeaders         []string `json:"cache_key_headers,omitempty"`
	IncludeRequestBody      *bool    `json:"include_request_body,omitempty"`
	CacheKeyBodyFields      []string `json:"cache_key_body_fields,omitempty"`
	IgnoredResponseHeaders  []string `json:"ignored_response_headers,omitempty"`
}

// CreateRuleRequest creates a cache rule directly via REST API.
type CreateRuleRequest struct {
	ServiceID               string   `json:"service_id"`
	Method                  string   `json:"method"`
	PathPattern             string   `json:"path_pattern"`
	RouteTemplate           string   `json:"route_template,omitempty"`
	CacheKeyHeaders         []string `json:"cache_key_headers,omitempty"`
	IncludeRequestBody      *bool    `json:"include_request_body,omitempty"`
	CacheKeyBodyFields      []string `json:"cache_key_body_fields,omitempty"`
	IgnoredResponseHeaders  []string `json:"ignored_response_headers,omitempty"`
	TTLSeconds              int      `json:"ttl_seconds"`
	EnableBackgroundRefresh bool     `json:"enable_background_refresh"`
	RefreshIntervalSeconds  int      `json:"refresh_interval_seconds,omitempty"`
	StaleIfErrorSeconds     int      `json:"stale_if_error_seconds,omitempty"`
	CanarySampleRate        float64  `json:"canary_sample_rate,omitempty"`
	MaxDriftRate            float64  `json:"max_drift_rate,omitempty"`
	Phase                   string   `json:"phase,omitempty"` // defaults to shadow
}

// UpdateRuleRequest patches mutable fields of an existing cache rule.
type UpdateRuleRequest struct {
	TTLSeconds              *int     `json:"ttl_seconds,omitempty"`
	EnableBackgroundRefresh *bool    `json:"enable_background_refresh,omitempty"`
	RefreshIntervalSeconds  *int     `json:"refresh_interval_seconds,omitempty"`
	StaleIfErrorSeconds     *int     `json:"stale_if_error_seconds,omitempty"`
	CanarySampleRate        *float64 `json:"canary_sample_rate,omitempty"`
	MaxDriftRate            *float64 `json:"max_drift_rate,omitempty"`
	CacheKeyHeaders         []string `json:"cache_key_headers,omitempty"`
	IncludeRequestBody      *bool    `json:"include_request_body,omitempty"`
	CacheKeyBodyFields      []string `json:"cache_key_body_fields,omitempty"`
	IgnoredResponseHeaders  []string `json:"ignored_response_headers,omitempty"`
	StatusReason            *string  `json:"status_reason,omitempty"`
}

// RollbackRuleRequest demotes a live rule back to shadow or paused.
type RollbackRuleRequest struct {
	TargetPhase string `json:"target_phase,omitempty"` // shadow (default) | paused
	Reason      string `json:"reason,omitempty"`
}

// PurgeRuleResponse confirms a rule's purge_epoch bump.
type PurgeRuleResponse struct {
	RuleID         string `json:"rule_id"`
	PurgeEpoch     int64  `json:"purge_epoch"`
	RulesetVersion int64  `json:"ruleset_version"`
}

// PauseAllRulesRequest triggers an emergency kill-switch pausing all active rules.
type PauseAllRulesRequest struct {
	ServiceID string `json:"service_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// PauseAllRulesResponse confirms how many active rules were paused and the new ruleset version.
type PauseAllRulesResponse struct {
	PausedCount    int    `json:"paused_count"`
	LivePaused     int    `json:"live_paused"`
	ShadowPaused   int    `json:"shadow_paused"`
	RulesetVersion int64  `json:"ruleset_version"`
	Reason         string `json:"reason"`
}

// ListServicesResponse wraps registered services.
type ListServicesResponse struct {
	Services []ServiceRoute `json:"services"`
}

// ListEndpointsResponse wraps discovered endpoint profiles.
type ListEndpointsResponse struct {
	Endpoints []EndpointProfile `json:"endpoints"`
}

// StabilitySample represents one point in an endpoint's stability history.
type StabilitySample struct {
	ConcreteKey   string    `json:"concrete_key"`
	StableSeconds float64   `json:"stable_seconds"`
	HitCount      int       `json:"hit_count"`
	HashChanged   bool      `json:"hash_changed"`
	ObservedAt    time.Time `json:"observed_at"`
}

// ConcreteKeySummary describes live stability tracking state for one concrete URL+query key.
type ConcreteKeySummary struct {
	ConcreteKey          string    `json:"concrete_key"`
	CurrentHash          string    `json:"current_hash"`
	CurrentRunHits       int       `json:"current_run_hits"`
	CurrentStableSeconds float64   `json:"current_stable_seconds"`
	DistinctAuthCount    int       `json:"distinct_auth_count"`
	FirstSeen            time.Time `json:"first_seen"`
	LastSeen             time.Time `json:"last_seen"`
}

// ObservedEventSample is a privacy-safe recent upstream request observed for an endpoint.
type ObservedEventSample struct {
	Timestamp       time.Time `json:"timestamp"`
	ConcreteKey     string    `json:"concrete_key"`
	StatusCode      int       `json:"status_code"`
	LatencyMS       int64     `json:"latency_ms"`
	ResponseSize    int       `json:"response_size_bytes"`
	ResponseHash    string    `json:"response_hash"`
	HashChanged     bool      `json:"hash_changed"`
	AuthFingerprint string    `json:"auth_fingerprint,omitempty"`
	CacheControl    string    `json:"cache_control,omitempty"`
	HasSetCookie    bool      `json:"has_set_cookie,omitempty"`
}

// TTLSimulationPoint projects cache hit rate and staleness for a candidate TTL bucket.
type TTLSimulationPoint struct {
	TTLSeconds       int     `json:"ttl_seconds"`
	HitRate          float64 `json:"hit_rate"`
	StalenessRate    float64 `json:"staleness_rate"`
	LoadReductionPct float64 `json:"load_reduction_pct"`
	LatencySavedMS   float64 `json:"latency_saved_ms"`
}

// AuthDiagnostics summarizes cross-user response hash verification for an endpoint.
type AuthDiagnostics struct {
	SawAuth              bool    `json:"saw_auth"`
	SawExplicitNoCache   bool    `json:"saw_explicit_no_cache"`
	DistinctAuthUsers    int     `json:"distinct_auth_users"`
	MaxDistinctAuthOnKey int     `json:"max_distinct_auth_on_key"`
	CrossUserPairs       int64   `json:"cross_user_pairs"`
	CrossUserMatches     int64   `json:"cross_user_matches"`
	CrossUserMismatches  int64   `json:"cross_user_mismatches"`
	AgreementRate        float64 `json:"agreement_rate"`
}

// ObservedResponseHeader summarizes an upstream response header observed on an endpoint
// or proxy along with its change rate across requests.
type ObservedResponseHeader struct {
	Name                string  `json:"name"`
	Observations        int64   `json:"observations"`
	DistinctValues      int     `json:"distinct_values"`
	SameBodyComparisons int64   `json:"same_body_comparisons"`
	SameBodyChanges     int64   `json:"same_body_changes"`
	ChangeRate          float64 `json:"change_rate"`
	OverallChangeRate   float64 `json:"overall_change_rate"`
	SampleValue         string  `json:"sample_value,omitempty"`
	SuggestedIgnore     bool    `json:"suggested_ignore"`
}

// EndpointDetailResponse provides deep inspection data for a single endpoint profile.
type EndpointDetailResponse struct {
	Endpoint                EndpointProfile          `json:"endpoint"`
	Suggestion              *Suggestion              `json:"suggestion,omitempty"`
	Rule                    *RuleWithStats           `json:"rule,omitempty"`
	StabilitySamples        []StabilitySample        `json:"stability_samples,omitempty"`
	StatusCodeCounts        map[string]int64         `json:"status_code_counts,omitempty"`
	AuthDiagnostics         *AuthDiagnostics         `json:"auth_diagnostics,omitempty"`
	TTLSimulations          []TTLSimulationPoint     `json:"ttl_simulations,omitempty"`
	ConcreteKeys            []ConcreteKeySummary     `json:"concrete_keys,omitempty"`
	RecentEvents            []ObservedEventSample    `json:"recent_events,omitempty"`
	BreakerEvents           []CircuitBreakerEvent    `json:"breaker_events,omitempty"`
	ObservedResponseHeaders []ObservedResponseHeader `json:"observed_response_headers,omitempty"`
}

// ListSuggestionsResponse wraps generated cache suggestions.
type ListSuggestionsResponse struct {
	Suggestions []Suggestion `json:"suggestions"`
}

// ListRulesResponse wraps all cache rules with accumulated runtime stats.
type ListRulesResponse struct {
	RulesetVersion int64           `json:"ruleset_version"`
	Rules          []RuleWithStats `json:"rules"`
}

// ListBreakerEventsResponse wraps recent circuit-breaker transitions.
type ListBreakerEventsResponse struct {
	Events []CircuitBreakerEvent `json:"events"`
}

// ListRulesetHistoryResponse wraps the chronological audit log of ruleset version changes.
type ListRulesetHistoryResponse struct {
	CurrentRulesetVersion int64                 `json:"current_ruleset_version"`
	Entries               []RulesetHistoryEntry `json:"entries"`
}

// SyncStreamEvent is sent as JSON on SSE `data:` lines from /api/v1/proxy/sync/stream.
type SyncStreamEvent struct {
	Type           string    `json:"type"` // ruleset_updated | purge | resync | flush_cache | proxy_config_updated
	RulesetVersion int64     `json:"ruleset_version"`
	TargetProxyID  string    `json:"target_proxy_id,omitempty"`
	Timestamp      time.Time `json:"timestamp"`
}

// ListProxiesResponse wraps all known connected and recently seen proxies.
type ListProxiesResponse struct {
	LatestRulesetVersion int64       `json:"latest_ruleset_version"`
	Proxies              []ProxyInfo `json:"proxies"`
}

// UpdateProxyRequest updates operator-controlled runtime settings for a single proxy instance.
type UpdateProxyRequest struct {
	CachingDisabled        *bool     `json:"caching_disabled,omitempty"`
	IgnoredResponseHeaders *[]string `json:"ignored_response_headers,omitempty"`
}

// ProxyActionResponse confirms a management action triggered on a proxy instance.
type ProxyActionResponse struct {
	ProxyID         string `json:"proxy_id"`
	Action          string `json:"action"`
	FlushEpoch      int64  `json:"flush_epoch"`
	CachingDisabled bool   `json:"caching_disabled"`
	RulesetVersion  int64  `json:"ruleset_version"`
}

// UpdateEndpointRequest updates operator-controlled visibility, proxy-only behavior,
// and per-endpoint ignored response headers.
type UpdateEndpointRequest struct {
	Hidden                 *bool     `json:"hidden,omitempty"`
	IgnoredResponseHeaders *[]string `json:"ignored_response_headers,omitempty"`
}
