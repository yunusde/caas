# CaaS Control Plane REST API Contract (v1)

Canonical Go structs live in [caas-shared/schemas/schemas.go](../caas-shared/schemas/schemas.go) and [caas-shared/schemas/api.go](../caas-shared/schemas/api.go).  
All endpoints serve `application/json` (except `/api/v1/proxy/sync/stream` which is `text/event-stream` and `/metrics` which is Prometheus text).  
CORS headers (`Access-Control-Allow-Origin: *`, methods `GET, POST, PATCH, DELETE, OPTIONS`, headers `Content-Type`) are enabled on `/api/v1/*` for local Vite dev.

All errors return `{ "error": "<message>" }` with appropriate HTTP 4xx/5xx status.

---

## 1. Proxy Data-Plane Endpoints

### `POST /api/v1/proxy/ingest`
Ingest a batch of observed `TrafficEvent`s from `caas-proxy`.
- **Request**: `TrafficEventBatch` `{ "proxy_id": string, "events": TrafficEvent[] }`
- **Response** (`202 Accepted`): `{ "accepted": number }`

### `POST /api/v1/proxy/sync`
Heartbeat, flush rule telemetry deltas (shadow, canary, live hits), and pull latest ruleset if version changed.
- **Request**: `SyncRequest`
  ```json
  {
    "proxy_id": "proxy-edge-1",
    "service_ids": ["catalog-api", "users-api"],
    "current_ruleset_version": 3,
    "telemetry_deltas": [
      {
        "rule_id": "...",
        "service_id": "catalog-api",
        "route_template": "/catalog/rates",
        "shadow_match": 12,
        "shadow_mismatch": 0,
        "canary_match": 4,
        "canary_mismatch": 0,
        "canary_error": 0,
        "hit_l1": 120,
        "hit_l2": 0,
        "miss": 3,
        "stale": 0,
        "total_latency_ms": 180,
        "request_count": 123
      }
    ]
  }
  ```
- **Response** (`200 OK`): `SyncResponse`
  ```json
  {
    "ruleset_version": 4,
    "changed": true,
    "rules": [ /* CacheRule[] */ ],
    "services": [ /* ServiceRoute[] */ ],
    "server_time": "2026-12-05T23:50:00Z"
  }
  ```

### `GET /api/v1/proxy/sync/stream?proxy_id=<id>`
Server-Sent Events (`text/event-stream`) stream notifying connected proxies immediately when `ruleset_version` increments (rule upsert, promote, demote, delete, or purge).
- **Event format**:
  ```text
  event: sync
  data: {"type":"ruleset_updated","ruleset_version":4,"timestamp":"2026-12-05T23:50:00Z"}
  ```

---

## 2. Operator & Dashboard Endpoints

### `GET /api/v1/health`
- **Response** (`200 OK`): `{ "status": "ok" }`

### `GET /api/v1/overview`
- **Response** (`200 OK`): `OverviewStats`
  - `connected_proxies`, `services_count`, `discovered_endpoints`, `pending_suggestions`, `shadow_rules_count`, `live_rules_count`, `overall_hit_rate` (`0..1`), `total_cache_hits`, `total_cache_misses`, `avg_shadow_accuracy` (`0..1`), `estimated_saved_req_per_min`, `benefits` (`CacheBenefits`: `upstream_requests_avoided`, `total_requests_observed`, `traffic_reduction_pct`, `total_time_saved_ms`, `avg_baseline_latency_ms`, `avg_served_latency_ms`, `latency_reduction_pct`, `bandwidth_saved_bytes`, `potential_saved_req_per_min`, `potential_time_saved_ms_per_min`, `potential_suggestions_count`), `recent_breaker_events` (`CircuitBreakerEvent[]`).

### `GET /api/v1/services`
- **Response** (`200 OK`): `ListServicesResponse` `{ "services": ServiceRoute[] }`

### `POST /api/v1/services`
- **Request**: `CreateServiceRequest`
- **Response** (`201 Created`): `ServiceRoute`

### `GET /api/v1/endpoints`
Optional query params: `?service_id=...&auth_safety=...`
- **Response** (`200 OK`): `ListEndpointsResponse` `{ "endpoints": EndpointProfile[] }`

### `GET /api/v1/endpoints/{id}`
- **Response** (`200 OK`): `EndpointDetailResponse` `{ "endpoint": EndpointProfile, "suggestion": Suggestion|null, "rule": RuleWithStats|null, "stability_samples": StabilitySample[], "status_code_counts": Record<string, number>, "auth_diagnostics": AuthDiagnostics|null, "ttl_simulations": TTLSimulationPoint[], "concrete_keys": ConcreteKeySummary[], "recent_events": ObservedEventSample[], "breaker_events": CircuitBreakerEvent[] }`

### `GET /api/v1/suggestions`
Optional query params: `?status=pending|shadow|live|dismissed&service_id=...`
- **Response** (`200 OK`): `ListSuggestionsResponse` `{ "suggestions": Suggestion[] }` (sorted by impact descending).

### `POST /api/v1/suggestions/{id}/shadow`
Create (or transition) a `CacheRule` in `shadow` phase from a suggestion.
- **Request**: `ShadowSuggestionRequest` (all fields optional; defaults taken from suggestion, `canary_sample_rate: 0.05`, `max_drift_rate: 0.05`, `stale_if_error_seconds: 60`)
- **Response** (`201 Created`): `RuleWithStats`

### `POST /api/v1/suggestions/{id}/dismiss`
Mark suggestion as `dismissed`.
- **Response** (`200 OK`): `Suggestion`

### `POST /api/v1/suggestions/{id}/advise`
Trigger (or refresh) the optional LLM Advisor for a suggestion.
- **Response** (`200 OK`): `Suggestion`

### `GET /api/v1/rules`
Optional query params: `?phase=shadow|live|paused&service_id=...`
- **Response** (`200 OK`): `ListRulesResponse` `{ "ruleset_version": number, "rules": RuleWithStats[] }`

### `POST /api/v1/rules`
Manually create a cache rule.
- **Request**: `CreateRuleRequest`
- **Response** (`201 Created`): `RuleWithStats`

### `PATCH /api/v1/rules/{id}`
Update TTL, background refresh, canary rate, drift threshold, or cache key headers. Bumps `rule.version` and `ruleset_version`.
- **Request**: `UpdateRuleRequest`
- **Response** (`200 OK`): `RuleWithStats`

### `DELETE /api/v1/rules/{id}`
Delete a rule and bump `ruleset_version`.
- **Response** (`204 No Content`)

### `POST /api/v1/rules/{id}/promote`
Human approval gate: promotes a `shadow` (or `paused`) rule to `live`. Bumps `ruleset_version`.
- **Response** (`200 OK`): `RuleWithStats`

### `POST /api/v1/rules/{id}/rollback`
Demotes a `live` rule back to `shadow` (default) or `paused`. Bumps `ruleset_version`.
- **Request**: `RollbackRuleRequest` (optional body)
- **Response** (`200 OK`): `RuleWithStats`

### `POST /api/v1/rules/{id}/purge`
Increments `rule.purge_epoch` and `ruleset_version` so all connected proxies immediately invalidate entries for this rule.
- **Response** (`200 OK`): `PurgeRuleResponse`

### `GET /api/v1/circuit-breaker/events`
- **Response** (`200 OK`): `ListBreakerEventsResponse` `{ "events": CircuitBreakerEvent[] }`
