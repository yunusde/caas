package schemas

import "time"

const (
	PhaseShadow = "shadow"
	PhaseLive   = "live"
	PhasePaused = "paused"
)

const (
	AuthSafetyPublic           = "public"
	AuthSafetySharedBehindAuth = "shared_behind_auth"
	AuthSafetyPersonalized     = "personalized_private"
	AuthSafetyUnverified       = "unverified_auth"
	AuthSafetyExplicitNoCache  = "explicit_no_cache"
)

const (
	SuggestionPending   = "pending"
	SuggestionShadow    = "shadow"
	SuggestionLive      = "live"
	SuggestionDismissed = "dismissed"
)

const (
	InternalHeader        = "X-CaaS-Internal"
	InternalHeaderRefresh = "refresh"
	InternalHeaderCanary  = "canary"
)

// TrafficEvent is emitted asynchronously by caas-proxy for upstream-bound client traffic.
// Raw response bodies and raw auth tokens are never included.
type TrafficEvent struct {
	ServiceID        string            `json:"service_id"`
	ProxyID          string            `json:"proxy_id"`
	Timestamp        time.Time         `json:"timestamp"`
	TraceID          string            `json:"trace_id"`
	Method           string            `json:"method"`
	Path             string            `json:"path"`
	Query            string            `json:"query,omitempty"`
	AuthFingerprint  string            `json:"auth_fingerprint,omitempty"`
	HasAuthHeader    bool              `json:"has_auth_header"`
	RequestHeaders   map[string]string `json:"request_headers,omitempty"`
	RequestBody      string            `json:"request_body,omitempty"`
	RequestBodyHash  string            `json:"request_body_hash,omitempty"`
	ResponseStatus   int               `json:"response_status"`
	ResponseHash     string            `json:"response_hash"`
	ResponseBodyHash string            `json:"response_body_hash,omitempty"`
	ResponseHeaders  map[string]string `json:"response_headers,omitempty"`
	ResponseSize     int               `json:"response_size_bytes"`
	ResponseCacheCtl string            `json:"response_cache_control,omitempty"`
	ResponseVary     string            `json:"response_vary,omitempty"`
	HasSetCookie     bool              `json:"has_set_cookie"`
	LatencyMS        int64             `json:"latency_ms"`
	ProxyOverheadMS  float64           `json:"proxy_overhead_ms,omitempty"`
}

type TrafficEventBatch struct {
	ProxyID string         `json:"proxy_id"`
	Events  []TrafficEvent `json:"events"`
}

// ServiceRoute defines an upstream API service managed in gateway or sidecar mode.
type ServiceRoute struct {
	ServiceID   string `json:"service_id" yaml:"service_id"`
	Upstream    string `json:"upstream" yaml:"upstream"`
	Host        string `json:"host,omitempty" yaml:"host,omitempty"`
	PathPrefix  string `json:"path_prefix,omitempty" yaml:"path_prefix,omitempty"`
	StripPrefix bool   `json:"strip_prefix,omitempty" yaml:"strip_prefix,omitempty"`
}

// ExclusionRule defines requests that must always bypass caching.
type ExclusionRule struct {
	ServiceID   string `json:"service_id,omitempty" yaml:"service_id,omitempty"`
	Method      string `json:"method" yaml:"method"`
	PathPattern string `json:"path_pattern" yaml:"path_pattern"`
}

// CacheRule defines a shadow, live, or paused caching policy for an endpoint pattern.
type CacheRule struct {
	RuleID                  string    `json:"rule_id" yaml:"rule_id"`
	Version                 int64     `json:"version" yaml:"version"`
	ServiceID               string    `json:"service_id" yaml:"service_id"`
	Method                  string    `json:"method" yaml:"method"`
	PathPattern             string    `json:"path_pattern" yaml:"path_pattern"`
	RouteTemplate           string    `json:"route_template" yaml:"route_template"`
	CacheKeyHeaders         []string  `json:"cache_key_headers,omitempty" yaml:"cache_key_headers,omitempty"`
	IncludeRequestBody      *bool     `json:"include_request_body,omitempty" yaml:"include_request_body,omitempty"`
	CacheKeyBodyFields      []string  `json:"cache_key_body_fields,omitempty" yaml:"cache_key_body_fields,omitempty"`
	IgnoredResponseHeaders  []string  `json:"ignored_response_headers,omitempty" yaml:"ignored_response_headers,omitempty"`
	TTLSeconds              int       `json:"ttl_seconds" yaml:"ttl_seconds"`
	EnableBackgroundRefresh bool      `json:"enable_background_refresh" yaml:"enable_background_refresh"`
	RefreshIntervalSeconds  int       `json:"refresh_interval_seconds" yaml:"refresh_interval_seconds"`
	StaleIfErrorSeconds     int       `json:"stale_if_error_seconds" yaml:"stale_if_error_seconds"`
	CanarySampleRate        float64   `json:"canary_sample_rate" yaml:"canary_sample_rate"`
	MaxDriftRate            float64   `json:"max_drift_rate" yaml:"max_drift_rate"`
	Phase                   string    `json:"phase" yaml:"phase"`
	PurgeEpoch              int64     `json:"purge_epoch" yaml:"purge_epoch"`
	StatusReason            string    `json:"status_reason,omitempty" yaml:"status_reason,omitempty"`
	CreatedAt               time.Time `json:"created_at" yaml:"created_at"`
	UpdatedAt               time.Time `json:"updated_at" yaml:"updated_at"`
}

// ShouldIncludeRequestBody reports whether the request body should be hashed into the cache key.
// Defaults to true when unset (nil); empty request bodies have no effect on the cache key.
func (r CacheRule) ShouldIncludeRequestBody() bool {
	return r.IncludeRequestBody == nil || *r.IncludeRequestBody
}

// RuleTelemetryDelta aggregates shadow, canary, and cache-hit outcomes reported by proxies.
type RuleTelemetryDelta struct {
	RuleID         string `json:"rule_id"`
	ServiceID      string `json:"service_id"`
	RouteTemplate  string `json:"route_template"`
	ShadowMatch    int64  `json:"shadow_match"`
	ShadowMismatch int64  `json:"shadow_mismatch"`
	CanaryMatch    int64  `json:"canary_match"`
	CanaryMismatch int64  `json:"canary_mismatch"`
	CanaryError    int64  `json:"canary_error"`
	HitL1          int64  `json:"hit_l1"`
	HitL2          int64  `json:"hit_l2"`
	Miss           int64  `json:"miss"`
	Stale          int64  `json:"stale"`
	TotalLatencyMS int64  `json:"total_latency_ms"`
	HitLatencyMS   int64  `json:"hit_latency_ms"`
	MissLatencyMS  int64  `json:"miss_latency_ms"`
	BytesSaved     int64  `json:"bytes_saved"`
	RequestCount   int64  `json:"request_count"`
}

// EndpointHeaderPolicy defines per-endpoint ignored response headers synced to proxies
// so response hash calculation applies even before a CacheRule exists.
type EndpointHeaderPolicy struct {
	ServiceID              string   `json:"service_id"`
	Method                 string   `json:"method"`
	PathPattern            string   `json:"path_pattern"`
	RouteTemplate          string   `json:"route_template"`
	IgnoredResponseHeaders []string `json:"ignored_response_headers,omitempty"`
}

type SyncRequest struct {
	ProxyID                string               `json:"proxy_id"`
	ServiceIDs             []string             `json:"service_ids,omitempty"`
	Routes                 []ServiceRoute       `json:"routes,omitempty"`
	DefaultServiceID       string               `json:"default_service_id,omitempty"`
	DefaultUpstream        string               `json:"default_upstream,omitempty"`
	CurrentRulesetVersion  int64                `json:"current_ruleset_version"`
	TelemetryDeltas        []RuleTelemetryDelta `json:"telemetry_deltas,omitempty"`
	ListenAddr             string               `json:"listen_addr,omitempty"`
	AdminAddr              string               `json:"admin_addr,omitempty"`
	SyncMode               string               `json:"sync_mode,omitempty"`
	CacheL1Bytes           int64                `json:"cache_l1_bytes,omitempty"`
	CacheL1MaxBytes        int64                `json:"cache_l1_max_bytes,omitempty"`
	CacheL1Items           int                  `json:"cache_l1_items,omitempty"`
	CacheL2Enabled         bool                 `json:"cache_l2_enabled,omitempty"`
	CachingDisabled        bool                 `json:"caching_disabled,omitempty"`
	IgnoredResponseHeaders []string             `json:"ignored_response_headers,omitempty"`
	LastFlushEpoch         int64                `json:"last_flush_epoch,omitempty"`
	StartedAt              *time.Time           `json:"started_at,omitempty"`
}

type SyncResponse struct {
	RulesetVersion         int64                  `json:"ruleset_version"`
	Changed                bool                   `json:"changed"`
	Rules                  []CacheRule            `json:"rules,omitempty"`
	Services               []ServiceRoute         `json:"services,omitempty"`
	EndpointPolicies       []EndpointHeaderPolicy `json:"endpoint_policies,omitempty"`
	CachingDisabled        bool                   `json:"caching_disabled,omitempty"`
	IgnoredResponseHeaders []string               `json:"ignored_response_headers,omitempty"`
	FlushEpoch             int64                  `json:"flush_epoch,omitempty"`
	ServerTime             time.Time              `json:"server_time"`
}

const (
	ProxyStatusOnline  = "online"
	ProxyStatusOffline = "offline"
)

// ProxyInfo describes a connected or recently seen caas-proxy instance managed by caas-cp.
type ProxyInfo struct {
	ProxyID               string         `json:"proxy_id"`
	Status                string         `json:"status"`
	SSEConnected          bool           `json:"sse_connected"`
	SyncMode              string         `json:"sync_mode,omitempty"`
	ListenAddr            string         `json:"listen_addr,omitempty"`
	AdminAddr             string         `json:"admin_addr,omitempty"`
	ServiceIDs            []string       `json:"service_ids,omitempty"`
	Routes                []ServiceRoute `json:"routes,omitempty"`
	DefaultServiceID      string         `json:"default_service_id,omitempty"`
	DefaultUpstream       string         `json:"default_upstream,omitempty"`
	CurrentRulesetVersion int64          `json:"current_ruleset_version"`
	LatestRulesetVersion  int64          `json:"latest_ruleset_version"`
	InSync                  bool                     `json:"in_sync"`
	CachingDisabled         bool                     `json:"caching_disabled"`
	IgnoredResponseHeaders  []string                 `json:"ignored_response_headers,omitempty"`
	ObservedResponseHeaders []ObservedResponseHeader `json:"observed_response_headers,omitempty"`
	FlushEpoch              int64                    `json:"flush_epoch"`
	LastFlushEpoch        int64          `json:"last_flush_epoch"`
	CacheL1Bytes          int64          `json:"cache_l1_bytes"`
	CacheL1MaxBytes       int64          `json:"cache_l1_max_bytes"`
	CacheL1Items          int            `json:"cache_l1_items"`
	CacheL2Enabled        bool           `json:"cache_l2_enabled"`
	StartedAt             *time.Time     `json:"started_at,omitempty"`
	FirstSeen             time.Time      `json:"first_seen"`
	LastSeen              time.Time      `json:"last_seen"`
	SyncCount             int64          `json:"sync_count"`
}

type Advice struct {
	Rationale         string    `json:"rationale"`
	RiskNotes         []string  `json:"risk_notes,omitempty"`
	RecommendedAction string    `json:"recommended_action,omitempty"`
	Provider          string    `json:"provider"`
	GeneratedAt       time.Time `json:"generated_at"`
}

// EndpointProfile captures aggregated traffic, stability, and safety statistics for a route template.
type EndpointProfile struct {
	ID                     string    `json:"id"`
	ServiceID              string    `json:"service_id"`
	Method                 string    `json:"method"`
	RouteTemplate          string    `json:"route_template"`
	TotalRequests          int64     `json:"total_requests"`
	DistinctKeys           int       `json:"distinct_keys"`
	DistinctAuthIdentities int       `json:"distinct_auth_identities"`
	AuthSafety             string    `json:"auth_safety"`
	AuthSafetyNote         string    `json:"auth_safety_note,omitempty"`
	HashChangesObserved    int64     `json:"hash_changes_observed"`
	StabilityP10Seconds    float64   `json:"stability_p10_seconds"`
	StabilityP50Seconds    float64   `json:"stability_p50_seconds"`
	StabilityP90Seconds    float64   `json:"stability_p90_seconds"`
	LatencyP50MS           float64   `json:"latency_p50_ms"`
	LatencyP95MS           float64   `json:"latency_p95_ms"`
	ProxyOverheadP50MS     float64   `json:"proxy_overhead_p50_ms"`
	ProxyOverheadP95MS     float64   `json:"proxy_overhead_p95_ms"`
	RequestsPerMinute      float64   `json:"requests_per_minute"`
	CacheableStatusRatio   float64   `json:"cacheable_status_ratio"`
	ErrorRate              float64   `json:"error_rate"`
	AvgResponseBytes       int64     `json:"avg_response_bytes"`
	FirstSeen              time.Time `json:"first_seen"`
	LastSeen               time.Time `json:"last_seen"`
	SamplePaths            []string  `json:"sample_paths,omitempty"`
	DetectedVaryHeaders             []string  `json:"detected_vary_headers,omitempty"`
	IgnoredResponseHeaders          []string  `json:"ignored_response_headers,omitempty"`
	SuggestedIgnoredResponseHeaders []string  `json:"suggested_ignored_response_headers,omitempty"`
	HasRequestBody                  bool      `json:"has_request_body,omitempty"`
	ProxyIDs               []string  `json:"proxy_ids,omitempty"`
	BlockReason            string    `json:"block_reason,omitempty"`
	Hidden                 bool      `json:"hidden,omitempty"`
}

// Suggestion represents a recommended cache rule with simulated impact metrics.
type Suggestion struct {
	ID                        string    `json:"id"`
	EndpointID                string    `json:"endpoint_id"`
	ServiceID                 string    `json:"service_id"`
	Method                    string    `json:"method"`
	RouteTemplate             string    `json:"route_template"`
	PathPattern               string    `json:"path_pattern"`
	CacheKeyHeaders           []string  `json:"cache_key_headers,omitempty"`
	IncludeRequestBody        *bool     `json:"include_request_body,omitempty"`
	CacheKeyBodyFields        []string  `json:"cache_key_body_fields,omitempty"`
	IgnoredResponseHeaders    []string  `json:"ignored_response_headers,omitempty"`
	SuggestedTTLSeconds       int       `json:"suggested_ttl_seconds"`
	EnableBackgroundRefresh   bool      `json:"enable_background_refresh"`
	RefreshIntervalSeconds    int       `json:"refresh_interval_seconds"`
	SimulatedHitRate          float64   `json:"simulated_hit_rate"`
	SimulatedStalenessRate    float64   `json:"simulated_staleness_rate"`
	EstimatedLoadReductionPct float64   `json:"estimated_load_reduction_pct"`
	EstimatedLatencySavedMS   float64   `json:"estimated_latency_saved_ms"`
	ConfidenceScore           int       `json:"confidence_score"`
	AuthSafety                string    `json:"auth_safety"`
	AuthSafetyNote            string    `json:"auth_safety_note,omitempty"`
	Rationale                 string    `json:"rationale"`
	Status                    string    `json:"status"`
	RuleID                    string    `json:"rule_id,omitempty"`
	Advice                    *Advice   `json:"advice,omitempty"`
	CreatedAt                 time.Time `json:"created_at"`
	UpdatedAt                 time.Time `json:"updated_at"`
}

// RuleRuntimeStats holds accumulated telemetry for a rule across connected proxies.
type RuleRuntimeStats struct {
	RuleID             string    `json:"rule_id"`
	ShadowMatch        int64     `json:"shadow_match"`
	ShadowMismatch     int64     `json:"shadow_mismatch"`
	ShadowAccuracy     float64   `json:"shadow_accuracy"`
	CanaryMatch        int64     `json:"canary_match"`
	CanaryMismatch     int64     `json:"canary_mismatch"`
	CanaryError        int64     `json:"canary_error"`
	CanaryDrift        float64   `json:"canary_drift"`
	HitL1              int64     `json:"hit_l1"`
	HitL2              int64     `json:"hit_l2"`
	Miss               int64     `json:"miss"`
	Stale              int64     `json:"stale"`
	HitRate            float64   `json:"hit_rate"`
	AvgLatencyMS       float64   `json:"avg_latency_ms"`
	AvgHitLatencyMS    float64   `json:"avg_hit_latency_ms"`
	AvgMissLatencyMS   float64   `json:"avg_miss_latency_ms"`
	BaselineUpstreamMS float64   `json:"baseline_upstream_ms"`
	RequestsSaved      int64     `json:"requests_saved"`
	TotalTimeSavedMS   float64   `json:"total_time_saved_ms"`
	BytesSaved         int64     `json:"bytes_saved"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type RuleWithStats struct {
	Rule  CacheRule        `json:"rule"`
	Stats RuleRuntimeStats `json:"stats"`
}

type CircuitBreakerEvent struct {
	ID            string    `json:"id"`
	RuleID        string    `json:"rule_id"`
	ServiceID     string    `json:"service_id"`
	RouteTemplate string    `json:"route_template"`
	FromPhase     string    `json:"from_phase"`
	ToPhase       string    `json:"to_phase"`
	Reason        string    `json:"reason"`
	DriftRate     float64   `json:"drift_rate"`
	SampleCount   int64     `json:"sample_count"`
	Timestamp     time.Time `json:"timestamp"`
}

// RulesetFieldChange captures a single field diff within a ruleset version transition.
type RulesetFieldChange struct {
	Field string `json:"field"`
	From  string `json:"from,omitempty"`
	To    string `json:"to,omitempty"`
}

// RulesetHistoryEntry records what changed in a specific ruleset_version bump.
type RulesetHistoryEntry struct {
	ID             string               `json:"id"`
	RulesetVersion int64                `json:"ruleset_version"`
	Action         string               `json:"action"`
	Actor          string               `json:"actor"`
	RuleID         string               `json:"rule_id,omitempty"`
	RuleVersion    int64                `json:"rule_version,omitempty"`
	ServiceID      string               `json:"service_id,omitempty"`
	Method         string               `json:"method,omitempty"`
	RouteTemplate  string               `json:"route_template,omitempty"`
	Summary        string               `json:"summary"`
	Changes        []RulesetFieldChange `json:"changes,omitempty"`
	Timestamp      time.Time            `json:"timestamp"`
}

// CacheBenefits summarizes realized and untapped caching impact across the API estate.
type CacheBenefits struct {
	UpstreamRequestsAvoided    int64   `json:"upstream_requests_avoided"`
	TotalRequestsObserved      int64   `json:"total_requests_observed"`
	TrafficReductionPct        float64 `json:"traffic_reduction_pct"`
	TotalTimeSavedMS           float64 `json:"total_time_saved_ms"`
	AvgBaselineLatencyMS       float64 `json:"avg_baseline_latency_ms"`
	AvgServedLatencyMS         float64 `json:"avg_served_latency_ms"`
	LatencyReductionPct        float64 `json:"latency_reduction_pct"`
	AvgProxyOverheadMS         float64 `json:"avg_proxy_overhead_ms"`
	P95ProxyOverheadMS         float64 `json:"p95_proxy_overhead_ms"`
	BandwidthSavedBytes        int64   `json:"bandwidth_saved_bytes"`
	PotentialSavedReqPerMin    float64 `json:"potential_saved_req_per_min"`
	PotentialTimeSavedMSPerMin float64 `json:"potential_time_saved_ms_per_min"`
	PotentialSuggestionsCount  int     `json:"potential_suggestions_count"`
}

type OverviewStats struct {
	ConnectedProxies     int                   `json:"connected_proxies"`
	ServicesCount        int                   `json:"services_count"`
	DiscoveredEndpoints  int                   `json:"discovered_endpoints"`
	PendingSuggestions   int                   `json:"pending_suggestions"`
	ShadowRulesCount     int                   `json:"shadow_rules_count"`
	LiveRulesCount       int                   `json:"live_rules_count"`
	OverallHitRate       float64               `json:"overall_hit_rate"`
	TotalCacheHits       int64                 `json:"total_cache_hits"`
	TotalCacheMisses     int64                 `json:"total_cache_misses"`
	AvgShadowAccuracy    float64               `json:"avg_shadow_accuracy"`
	EstimatedSavedReqMin float64               `json:"estimated_saved_req_per_min"`
	Benefits             CacheBenefits         `json:"benefits"`
	RecentBreakerEvents  []CircuitBreakerEvent `json:"recent_breaker_events"`
}
