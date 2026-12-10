export type RulePhase = 'shadow' | 'live' | 'paused';

export type AuthSafety =
  | 'public'
  | 'shared_behind_auth'
  | 'personalized_private'
  | 'unverified_auth'
  | 'explicit_no_cache';

export type SuggestionStatus = 'pending' | 'shadow' | 'live' | 'dismissed';

export interface ErrorResponse {
  error: string;
}

export interface HealthResponse {
  status: string;
}

export interface ServiceRoute {
  service_id: string;
  upstream: string;
  host?: string;
  path_prefix?: string;
  strip_prefix?: boolean;
}

export interface CreateServiceRequest {
  service_id: string;
  upstream: string;
  host?: string;
  path_prefix?: string;
  strip_prefix?: boolean;
}

export interface CacheRule {
  rule_id: string;
  version: number;
  service_id: string;
  method: string;
  path_pattern: string;
  route_template: string;
  cache_key_headers?: string[];
  include_request_body?: boolean;
  cache_key_body_fields?: string[];
  ignored_response_headers?: string[];
  ttl_seconds: number;
  enable_background_refresh: boolean;
  refresh_interval_seconds: number;
  stale_if_error_seconds: number;
  canary_sample_rate: number;
  max_drift_rate: number;
  phase: RulePhase;
  purge_epoch: number;
  status_reason?: string;
  created_at: string;
  updated_at: string;
}

export interface RuleRuntimeStats {
  rule_id: string;
  shadow_match: number;
  shadow_mismatch: number;
  shadow_accuracy: number;
  canary_match: number;
  canary_mismatch: number;
  canary_error: number;
  canary_drift: number;
  hit_l1: number;
  hit_l2: number;
  miss: number;
  stale: number;
  hit_rate: number;
  avg_latency_ms: number;
  avg_hit_latency_ms: number;
  avg_miss_latency_ms: number;
  baseline_upstream_ms: number;
  requests_saved: number;
  total_time_saved_ms: number;
  bytes_saved: number;
  updated_at: string;
}

export interface RuleWithStats {
  rule: CacheRule;
  stats: RuleRuntimeStats;
}

export interface Advice {
  rationale: string;
  risk_notes?: string[];
  recommended_action?: string;
  provider: string;
  generated_at: string;
}

export interface EndpointProfile {
  id: string;
  service_id: string;
  method: string;
  route_template: string;
  total_requests: number;
  distinct_keys: number;
  distinct_auth_identities: number;
  auth_safety: AuthSafety;
  auth_safety_note?: string;
  hash_changes_observed: number;
  stability_p10_seconds: number;
  stability_p50_seconds: number;
  stability_p90_seconds: number;
  latency_p50_ms: number;
  latency_p95_ms: number;
  proxy_overhead_p50_ms?: number;
  proxy_overhead_p95_ms?: number;
  requests_per_minute: number;
  cacheable_status_ratio: number;
  error_rate: number;
  avg_response_bytes: number;
  first_seen: string;
  last_seen: string;
  sample_paths?: string[];
  detected_vary_headers?: string[];
  ignored_response_headers?: string[];
  suggested_ignored_response_headers?: string[];
  has_request_body?: boolean;
  proxy_ids?: string[];
  block_reason?: string;
  hidden?: boolean;
}

export interface Suggestion {
  id: string;
  endpoint_id: string;
  service_id: string;
  method: string;
  route_template: string;
  path_pattern: string;
  cache_key_headers?: string[];
  include_request_body?: boolean;
  cache_key_body_fields?: string[];
  ignored_response_headers?: string[];
  suggested_ttl_seconds: number;
  enable_background_refresh: boolean;
  refresh_interval_seconds: number;
  simulated_hit_rate: number;
  simulated_staleness_rate: number;
  estimated_load_reduction_pct: number;
  estimated_latency_saved_ms: number;
  confidence_score: number;
  auth_safety: AuthSafety;
  auth_safety_note?: string;
  rationale: string;
  status: SuggestionStatus;
  rule_id?: string;
  advice?: Advice | null;
  created_at: string;
  updated_at: string;
}

export interface CircuitBreakerEvent {
  id: string;
  rule_id: string;
  service_id: string;
  route_template: string;
  from_phase: string;
  to_phase: string;
  reason: string;
  drift_rate: number;
  sample_count: number;
  timestamp: string;
}

export interface CacheBenefits {
  upstream_requests_avoided: number;
  total_requests_observed: number;
  traffic_reduction_pct: number;
  total_time_saved_ms: number;
  avg_baseline_latency_ms: number;
  avg_served_latency_ms: number;
  latency_reduction_pct: number;
  avg_proxy_overhead_ms: number;
  p95_proxy_overhead_ms: number;
  bandwidth_saved_bytes: number;
  potential_saved_req_per_min: number;
  potential_time_saved_ms_per_min: number;
  potential_suggestions_count: number;
}

export interface OverviewStats {
  connected_proxies: number;
  services_count: number;
  discovered_endpoints: number;
  pending_suggestions: number;
  shadow_rules_count: number;
  live_rules_count: number;
  overall_hit_rate: number;
  total_cache_hits: number;
  total_cache_misses: number;
  avg_shadow_accuracy: number;
  estimated_saved_req_per_min: number;
  benefits: CacheBenefits;
  recent_breaker_events: CircuitBreakerEvent[];
}

export interface StabilitySample {
  concrete_key: string;
  stable_seconds: number;
  hit_count: number;
  hash_changed: boolean;
  observed_at: string;
}

export interface ConcreteKeySummary {
  concrete_key: string;
  current_hash: string;
  current_run_hits: number;
  current_stable_seconds: number;
  distinct_auth_count: number;
  first_seen: string;
  last_seen: string;
}

export interface ObservedEventSample {
  timestamp: string;
  concrete_key: string;
  status_code: number;
  latency_ms: number;
  response_size_bytes: number;
  response_hash: string;
  hash_changed: boolean;
  auth_fingerprint?: string;
  cache_control?: string;
  has_set_cookie?: boolean;
}

export interface TTLSimulationPoint {
  ttl_seconds: number;
  hit_rate: number;
  staleness_rate: number;
  load_reduction_pct: number;
  latency_saved_ms: number;
}

export interface AuthDiagnostics {
  saw_auth: boolean;
  saw_explicit_no_cache: boolean;
  distinct_auth_users: number;
  max_distinct_auth_on_key: number;
  cross_user_pairs: number;
  cross_user_matches: number;
  cross_user_mismatches: number;
  agreement_rate: number;
}

export interface ObservedResponseHeader {
  name: string;
  observations: number;
  distinct_values: number;
  same_body_comparisons: number;
  same_body_changes: number;
  change_rate: number;
  overall_change_rate: number;
  sample_value?: string;
  suggested_ignore: boolean;
}

export interface EndpointDetailResponse {
  endpoint: EndpointProfile;
  suggestion?: Suggestion | null;
  rule?: RuleWithStats | null;
  stability_samples?: StabilitySample[];
  status_code_counts?: Record<string, number>;
  auth_diagnostics?: AuthDiagnostics | null;
  ttl_simulations?: TTLSimulationPoint[];
  concrete_keys?: ConcreteKeySummary[];
  recent_events?: ObservedEventSample[];
  breaker_events?: CircuitBreakerEvent[];
  observed_response_headers?: ObservedResponseHeader[];
}

export interface ShadowSuggestionRequest {
  ttl_seconds?: number;
  enable_background_refresh?: boolean;
  refresh_interval_seconds?: number;
  stale_if_error_seconds?: number;
  canary_sample_rate?: number;
  max_drift_rate?: number;
  cache_key_headers?: string[];
  include_request_body?: boolean;
  cache_key_body_fields?: string[];
  ignored_response_headers?: string[];
}

export interface CreateRuleRequest {
  service_id: string;
  method: string;
  path_pattern: string;
  route_template?: string;
  cache_key_headers?: string[];
  include_request_body?: boolean;
  cache_key_body_fields?: string[];
  ignored_response_headers?: string[];
  ttl_seconds: number;
  enable_background_refresh: boolean;
  refresh_interval_seconds?: number;
  stale_if_error_seconds?: number;
  canary_sample_rate?: number;
  max_drift_rate?: number;
  phase?: RulePhase;
}

export interface UpdateRuleRequest {
  ttl_seconds?: number;
  enable_background_refresh?: boolean;
  refresh_interval_seconds?: number;
  stale_if_error_seconds?: number;
  canary_sample_rate?: number;
  max_drift_rate?: number;
  cache_key_headers?: string[];
  include_request_body?: boolean;
  cache_key_body_fields?: string[];
  ignored_response_headers?: string[];
  status_reason?: string;
}

export interface RollbackRuleRequest {
  target_phase?: 'shadow' | 'paused';
  reason?: string;
}

export interface PurgeRuleResponse {
  rule_id: string;
  purge_epoch: number;
  ruleset_version: number;
}

export interface PauseAllRulesRequest {
  service_id?: string;
  reason?: string;
}

export interface PauseAllRulesResponse {
  paused_count: number;
  live_paused: number;
  shadow_paused: number;
  ruleset_version: number;
  reason: string;
}

export interface ListServicesResponse {
  services: ServiceRoute[];
}

export interface ListEndpointsResponse {
  endpoints: EndpointProfile[];
}

export interface ListSuggestionsResponse {
  suggestions: Suggestion[];
}

export interface ListRulesResponse {
  ruleset_version: number;
  rules: RuleWithStats[];
}

export interface ListBreakerEventsResponse {
  events: CircuitBreakerEvent[];
}

export interface RulesetFieldChange {
  field: string;
  from?: string;
  to?: string;
}

export interface RulesetHistoryEntry {
  id: string;
  ruleset_version: number;
  action: string;
  actor: string;
  rule_id?: string;
  rule_version?: number;
  service_id?: string;
  method?: string;
  route_template?: string;
  summary: string;
  changes?: RulesetFieldChange[];
  timestamp: string;
}

export interface ListRulesetHistoryResponse {
  current_ruleset_version: number;
  entries: RulesetHistoryEntry[];
}

export type ProxyStatus = 'online' | 'offline';

export interface ProxyInfo {
  proxy_id: string;
  status: ProxyStatus;
  sse_connected: boolean;
  sync_mode?: string;
  listen_addr?: string;
  admin_addr?: string;
  service_ids?: string[];
  routes?: ServiceRoute[];
  default_service_id?: string;
  default_upstream?: string;
  current_ruleset_version: number;
  latest_ruleset_version: number;
  in_sync: boolean;
  caching_disabled: boolean;
  ignored_response_headers?: string[];
  observed_response_headers?: ObservedResponseHeader[];
  flush_epoch: number;
  last_flush_epoch: number;
  cache_l1_bytes: number;
  cache_l1_max_bytes: number;
  cache_l1_items: number;
  cache_l2_enabled: boolean;
  started_at?: string;
  first_seen: string;
  last_seen: string;
  sync_count: number;
}

export interface ListProxiesResponse {
  latest_ruleset_version: number;
  proxies: ProxyInfo[];
}

export interface UpdateProxyRequest {
  caching_disabled?: boolean;
  ignored_response_headers?: string[];
}

export interface UpdateEndpointRequest {
  hidden?: boolean;
  ignored_response_headers?: string[];
}

export interface ProxyActionResponse {
  proxy_id: string;
  action: string;
  flush_epoch: number;
  caching_disabled: boolean;
  ruleset_version: number;
}
