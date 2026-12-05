# CaaS — Cache-as-a-Service Architecture & Design Specification

**Date:** 2026-12-05  
**Status:** Draft for Review  

---

## 1. Vision & Problem Statement

Traditional HTTP caching layers (Varnish, NGINX, CDN edge caches) require engineering teams to manually know *which* endpoints are safe to cache, *what* TTL fits each endpoint's mutation cadence, *when* proactive refresh is worthwhile, and *how* to avoid caching user-specific data. For large or legacy API estates, auditing dozens of services and maintaining cache configs by hand is slow and risky.

**CaaS** is a zero-code-change caching layer that sits in front of API services—either as a **centralized reverse-proxy gateway** or as a **per-service sidecar**. Unlike static caching proxies, CaaS continuously listens to live API traffic, analyzes how and when responses change for the same request, automatically detects auth/personalization safety, suggests concrete caching scenarios (TTL + proactive refresh/SWR + simulated impact), validates them risk-free in **Shadow mode**, serves them in **Live mode**, and continuously guards Live rules with **canary drift detection** and an **automatic circuit breaker**.

### Lessons Carried Forward from Prior Attempts
- From `cachy`: tracking consecutive identical response hashes per request to measure natural stability windows.
- From `cachyV2`: Listen → Shadow → Live per-rule rollout, sensitive-field masking, L1+L2 caching, proactive background refresh, and observability.
- Key improvements in `caas`:
  - **Unified proxy binary** (eliminates the extra `cachy-proxy → cachy-tap` network hop and supports both gateway and sidecar topologies).
  - **Real Control Plane & Statistical Analyzer** (automatic route parameterization, auth-variance safety detection, stability quantile TTL estimation, impact simulation, optional LLM advisor, and a built-in Web Dashboard).
  - **Pluggable, lightweight-first infrastructure** (batched HTTP + SQLite + L1 in-memory out of the box; optional Kafka, PostgreSQL, and L2 Redis for production scale).
  - **Production-grade data-plane correctness** (strict L1 TTL checks, byte-bounded LRU, lock-free precompiled rule snapshots, singleflight stampede protection, serve-stale-on-error, outbound pull/stream CP sync, and live canary drift circuit breaking).

---

## 2. High-Level Architecture

```mermaid
flowchart LR
    Client["API Clients"] --> Proxy["caas-proxy - Go Unified Data Plane"]
    Proxy -->|"Miss / Shadow / Canary / Refresh"| Upstream["Upstream API Services"]
    Proxy <-->|"Optional L2"| Redis[("Redis - Optional L2")]

    Proxy -.->|"Batched TrafficEvents - HTTP or Kafka"| Ingest["Ingestion Pipeline"]
    Proxy <-->|"Outbound Sync - SSE / Poll, Rules & Purges"| CPAPI["Control Plane API"]

    subgraph CP ["caas-cp - Go Control Plane"]
        Ingest --> Analyzer["Statistical Analyzer - Normalizer, Auth Safety, Stability, Simulator"]
        Analyzer --> Store[("SQLite dev / PostgreSQL prod")]
        Analyzer -.->|"Aggregated Profiles Only"| LLM["Optional LLM Advisor"]
        Store <--> Lifecycle["Rule Lifecycle & Circuit Breaker"]
        Lifecycle <--> CPAPI
    end

    UI["caas-ui - React / TS Web Dashboard"] <--> CPAPI
    Prom["Prometheus / Grafana"] -.->|"Scrape /metrics"| Proxy
    Prom -.->|"Scrape /metrics"| CPAPI
```

### Deployment Modes (Same Proxy Binary)

| Mode | Topology | Routing |
|---|---|---|
| **Sidecar Mode** | One `caas-proxy` deployed next to one legacy service | Single `default_upstream` (e.g., `http://localhost:3000`) |
| **Gateway Mode** | Shared `caas-proxy` tier in front of multiple APIs | Multi-service route table matched by `Host` header or path prefix (with optional prefix stripping), configured via YAML and/or Control Plane |

---

## 3. Data Plane: `caas-proxy` (Go)

`caas-proxy` is a single low-latency Go binary responsible for **routing**, **traffic observation**, **cache serving**, **shadow validation**, and **live canary sampling**.

### 3.1 Request Processing Pipeline

```text
Incoming HTTP Request
  1. Resolve Target Service (Host / Path-Prefix route table, or default_upstream)
  2. Compute Route Match (lock-free atomic snapshot: Exclusions -> Static Rules -> Dynamic CP Rules)
  3. Safety Pre-Check:
       - If matched Exclusion -> Bypass (still observable unless marked untraceable)
       - If request has Cache-Control: no-store -> Bypass cache
  4. Execute by Rule Phase:
       - [No Rule / Listen]: Forward to upstream -> record TrafficEvent asynchronously
       - [Shadow]:
           Check cache (L1 -> L2) AND forward to upstream.
           Return upstream response untouched to client.
           Compare cached hash vs upstream hash -> increment shadow match/mismatch metrics & report.
           If cache miss & response is cache-safe -> populate cache.
       - [Live]:
           Check L1 (with strict TTL expiry) -> if miss, check L2 Redis (promote to L1 on hit).
           - HIT:
               Serve cached response immediately (header: X-CaaS-Cache: HIT-L1 | HIT-L2).
               If background refresh enabled & age >= refresh_threshold -> trigger deduplicated async refresh.
               If canary sampling triggers (e.g. 1-5% random draw) -> trigger async canary verification against upstream.
           - MISS:
               Coalesce concurrent identical misses via singleflight.Group.
               Call upstream:
                 - 2xx & response cache-safe -> store in L1 (+ L2) -> return (X-CaaS-Cache: MISS).
                 - 5xx / network error & stale entry exists & stale_if_error enabled -> serve stale (X-CaaS-Cache: STALE).
                 - Otherwise -> return upstream response/error as-is.
  5. Event Tap (non-blocking, bounded ring buffer):
       - Runs on upstream-bound requests (Listen, Shadow, Live Miss).
       - Background refreshes and canary checks carry `X-CaaS-Internal: refresh|canary` so they are never double-counted as client traffic.
```

### 3.2 Data-Plane Guarantees & Improvements over `cachyV2`

1. **Byte-Bounded L1 Cache with Strict TTL**:
   - Entries store `{Status, Headers, Body, BodyHash, CreatedAt, ExpiresAt, StaleUntil, SizeBytes}`.
   - On `Get`, if `now > ExpiresAt`, treat as expired (miss for normal read; optionally eligible for `stale-if-error` until `StaleUntil`).
   - Evicts LRU entries strictly by total byte footprint (`l1_max_size_mb`), not a hardcoded item count.
2. **Thread-Safe Precompiled Rule Matcher**:
   - Rules and exclusions are compiled once into an immutable `RuleSnapshot` (pre-compiling all `~` regexes) and swapped atomically via `atomic.Pointer[RuleSnapshot]`.
   - Zero lock contention and zero regex compilation on the hot request path.
   - Matching precedence: **Exclusions > Static Config Rules > Dynamic CP Rules** (within each group, exact > prefix/wildcard > regex, or explicit priority).
3. **Cache Stampede Protection (`singleflight`)**:
   - Concurrent cache misses for the same cache key coalesce into a single upstream request; all waiting callers share the result.
4. **Response Cache-Safety Enforcement**:
   - Unless explicitly overridden on a rule, `caas-proxy` **never caches** responses that:
     - Have a non-2xx status (configurable allowed statuses, default `[200]`)
     - Include `Set-Cookie` headers
     - Include `Cache-Control: private` or `Cache-Control: no-store`
     - Exceed `max_cacheable_body_bytes` (e.g., default 5 MB)
5. **Deterministic Cache Key**:
   ```text
   key = service_id + ":" + rule_version + ":" + sha256(
       UPPER(method) + ":" + path + "?" + sorted(query_params) + "#" + sorted(declared_headers)
   )
   ```
   - Including `rule_version` (or `purge_epoch`) in the key gives instant, O(1) logical invalidation when a rule's TTL/config changes or an operator triggers a rule purge—no need to scan Redis keys!
6. **Non-Blocking Event Capture & Privacy**:
   - Events enter a bounded in-memory ring buffer (default `10,000` events; drops oldest on overflow, increments `caas_proxy_events_dropped_total`). Proxy latency is never coupled to Control Plane or Kafka availability.
   - Raw response bodies are **never** sent to the Control Plane—only `response_hash` (SHA-256 hex) and `response_size_bytes`.
   - Sensitive request JSON fields (configured via JSON paths like `$.password`, `$.card.cvv`) are replaced with their hash before leaving the proxy.
   - Auth identity is represented solely by a **salted HMAC fingerprint**:
     `auth_fingerprint = HMAC-SHA256(proxy_salt, normalized_auth_header_or_cookie)[:16]`
     Raw `Authorization` / `Cookie` values are stripped from `request_headers` before emission.

### 3.3 Outbound Proxy ↔ Control Plane Sync

Unlike `cachyV2`'s CP-to-sidecar webhook push (which breaks behind NAT/load balancers/K8s pod churn), `caas-proxy` initiates all Control Plane connections **outbound**:
- **Registration + Versioned Sync**: Proxy opens a persistent SSE stream (`GET /api/v1/proxy/sync/stream`) with automatic fallback to periodic versioned polling (`POST /api/v1/proxy/sync` every `5s`).
- Each sync carries `{ proxy_id, service_ids, current_ruleset_version, shadow_stats_delta, canary_stats_delta }`.
- When the CP's `ruleset_version` is newer (or a purge epoch bumped), CP returns the updated ruleset + service routes + purge epochs.
- Proxy persists the last known ruleset locally (disk file and/or Redis if configured) so it restarts cleanly even if the Control Plane is temporarily unreachable.

---

## 4. Control Plane & Intelligence Engine: `caas-cp` (Go)

`caas-cp` ingests traffic events, discovers endpoints, evaluates safety and stability, generates actionable cache suggestions, optionally enriches them via an LLM advisor, manages the rule lifecycle, and runs the live circuit breaker.

### 4.1 Pluggable Infrastructure Interfaces

| Layer | Interface | Default (Dev / Single-Node) | Production / Scale Adapter |
|---|---|---|---|
| **Event Transport** | `EventSink` / `EventSource` | Batched HTTP JSON/NDJSON (`POST /api/v1/proxy/ingest`, flushed every 500ms or 200 events) | Kafka (`traffic-events` topic) |
| **Control Plane DB** | `Repository` | Embedded SQLite (WAL mode) | PostgreSQL |
| **L2 Cache (Proxy)** | `L2Store` | Disabled (L1 in-memory only) | Redis (shared across proxy replicas) |
| **AI Enrichment** | `Advisor` | Disabled (`NoopAdvisor`) | Pluggable LLM provider (Gemini / OpenAI-compatible) |

### 4.2 Automatic Path Parameterization (Route Normalizer)

Real APIs produce concrete paths like `/api/v1/products/4821` and `/api/v1/products/9912`. Grouping by exact URL fragments data; grouping naively by prefix hides per-resource differences.

CaaS separates two concepts:
- **Route Template** (unit of discovery & rules): e.g., `GET /api/v1/products/{id}`
- **Concrete Key** (unit of hash-stability measurement): e.g., `GET /api/v1/products/4821?currency=USD`

**Normalization Rules (applied in order per service):**
1. **Explicit/OpenAPI overrides** (if operator registered route templates for the service).
2. **Deterministic segment classifiers**:
   - Pure numeric IDs (`^\d+$`) → `{id}`
   - UUIDs (`^[0-9a-fA-F]{8}-...$`) → `{uuid}`
   - Hex tokens / Mongo ObjectIDs (`^[0-9a-fA-F]{16,}$`) → `{hex}`
   - ISO dates (`^\d{4}-\d{2}-\d{2}$`) → `{date}`
3. **Adaptive cardinality collapsing** (prefix-tree / trie):
   - If a path segment position under the same parent prefix accumulates `> K` (e.g., 25) distinct literal values that aren't common REST verbs/nouns, automatically collapse that child level into `{param}` and merge stats.

### 4.3 Auth-Variance & Personalization Safety Detector

For every `(route_template, concrete_key)` pair, the analyzer tracks observed `(auth_fingerprint → response_hash)` tuples within a sliding time window:

| Observed Pattern | Classification | Suggestion Policy |
|---|---|---|
| No `Authorization` / `Cookie` seen | `public` | Eligible for shared cache suggestion |
| Multiple distinct `auth_fingerprint`s hit the **same concrete key** within a short window and get the **same `response_hash`** (≥ 99% agreement) | `shared_behind_auth` | Eligible for shared cache suggestion (annotated: *"Verified shared across N distinct auth identities"*) |
| Different `auth_fingerprint`s hit the **same concrete key** and receive **different `response_hash`es** | `personalized_private` | **Blocked** from shared cache suggestions; shown in UI with warning *"User-specific response detected"* |
| Auth header present, but `< 3` distinct `auth_fingerprint`s observed per concrete key | `unverified_auth` | **Held** (cannot prove non-personalized yet); surfaced as *"Needs more distinct users to verify safety"* |
| Upstream sets `Set-Cookie` or `Cache-Control: private / no-store` | `explicit_no_cache` | **Blocked** unless operator manually overrides |

### 4.4 Stability-Based TTL & Proactive Refresh Algorithm

For each `concrete_key` under a `route_template`, the analyzer maintains a lightweight streaming state:

```text
KeyStabilityState {
    last_hash       string
    run_start       time.Time   // first timestamp this hash was seen
    run_last        time.Time   // latest timestamp this hash was seen
    run_count       int
}
```

When a new `TrafficEvent` arrives for `concrete_key`:
- **Same hash (`event.response_hash == state.last_hash`)**:
  - Update `run_last = event.timestamp`, `run_count++`.
- **Hash changed (`event.response_hash != state.last_hash`)**:
  - Record an **observed stability interval** for the parent `route_template`:
    - `stable_duration = run_last - run_start` (confirmed stable duration)
    - `change_window = event.timestamp - run_start` (upper bound before change)
  - Reset `last_hash = event.response_hash`, `run_start = event.timestamp`, `run_last = event.timestamp`, `run_count = 1`.
- **Long-lived unchanged runs** (static / slowly changing endpoints):
  - Periodically checkpoint ongoing unchanged runs (`now - run_start`) as right-censored stability observations so endpoints that *never* change are still recognized as highly cacheable!

#### Generating a Suggestion for a `route_template`

A route template becomes a candidate when minimum observation thresholds are met (e.g., `>= 30` requests, `>= 5 minutes` observation span, `auth_safety ∈ {public, shared_behind_auth}`, error rate `< 5%`, `>= 80%` cacheable status codes):

1. **Suggested TTL (`ttl_seconds`)**:
   - If hash changes were observed:
     - Take conservative lower quantile of stability durations: `raw_ttl = p10(stable_durations) * 0.7` (safety margin).
     - Round down to a clean operational bucket (e.g., `5s, 10s, 15s, 30s, 60s, 120s, 300s, 600s, 1800s, 3600s`).
     - If `raw_ttl < 5s`, mark endpoint as **Volatile / Not Recommended**.
   - If **zero** hash changes were observed across the observation window `W`:
     - Suggest `ttl = min(W * 0.5, 3600s)` with note *"No response changes observed over window W"*.
2. **Proactive Background Refresh / SWR Suggestion**:
   - Enable `enable_background_refresh = true` with `refresh_interval_seconds = floor(ttl_seconds * 0.8)` when:
     - Endpoint upstream latency is noticeable (`p95_latency_ms >= 80ms`), AND
     - Traffic rate is high enough that refresh overhead is negligible (`requests_per_ttl >= 5`).
3. **Impact Simulation**:
   - Replays the recent ring of events for the route template against the proposed `ttl_seconds` (per concrete key) to compute:
     - **Simulated Cache Hit Rate (%)**
     - **Simulated Staleness / Mismatch Rate (%)** (how often a cached response would have differed from the actual observed response!)
     - **Estimated Upstream Load Reduction (%)**
     - **Estimated Latency Saved** (`p50/p95` before vs. projected after, plus total upstream ms saved/minute)
4. **Confidence Score (`0–100`)**:
   - Weighted function of: sample count, observation duration relative to suggested TTL, number of distinct concrete keys, low simulated staleness rate, and auth-safety verification.

### 4.5 Optional LLM Advisor Layer

When enabled via configuration (`llm.enabled: true`), `caas-cp` can pass a compact JSON **EndpointProfile** (strictly aggregated stats—zero raw tokens, PII, or response payloads) to an LLM adapter:
- Generates a concise **plain-English rationale** for why the rule is suggested.
- Flags **semantic risks** pure stats can miss (e.g., path names like `/checkout/quote`, `/inventory/reserve`, or `/permissions` that might warrant shorter TTLs or operator double-checking).
- Suggests human-friendly rule descriptions and tuning advice.

The statistical engine always runs first and works completely standalone without any LLM configured.

---

## 5. Rule Lifecycle & Automatic Circuit Breaker

```mermaid
stateDiagram-v2
    [*] --> Discovered : Traffic observed
    Discovered --> Blocked : Personalized / Volatile / Set-Cookie
    Discovered --> Suggested : Meets stability, safety & impact thresholds

    Suggested --> Dismissed : Operator dismisses
    Suggested --> Shadow : Auto-enter Shadow or Operator clicks Test in Shadow

    Shadow --> Live : Operator approves & promotes to Live
    Shadow --> Suggested : Operator edits TTL or pauses

    Live --> Shadow : Auto Circuit Breaker - canary drift or error spike
    Live --> Paused : Operator rolls back or disables

    Paused --> Shadow : Operator re-tests
    Paused --> Live : Operator re-enables
    Dismissed --> Suggested : Re-opened manually
```

### Live Canary Verification & Circuit Breaker
- While a rule is **Live**, `caas-proxy` samples `canary_sample_rate` (default `2%`, configurable `0%–10%`) of cache hits.
- On a sampled hit:
  1. Client receives the cached response immediately (zero client latency penalty).
  2. An asynchronous goroutine sends a copy of the request (with `X-CaaS-Internal: canary`) to the upstream service.
  3. Compares `sha256(upstream_body)` against `cached.BodyHash` and reports `canary_match` / `canary_mismatch` to the Control Plane (and Prometheus).
- **Also checked on every Background Refresh**: if the refreshed response differs *earlier* than expected consistently across refreshes, record drift.
- **Auto-Demotion Trigger**: If within a sliding evaluation window (e.g., `>= 20` canary checks in 5 minutes), `mismatch_rate > rule.max_drift_rate` (default `5%`) OR cache/upstream error anomalies spike:
  1. Control Plane automatically transitions the rule from `live` → `shadow` (status reason: `auto_demoted_drift`).
  2. Increments `ruleset_version` and pushes the update over the sync stream within seconds.
  3. Surfaces a prominent alert in the Dashboard with the mismatch timeline so an operator can inspect why upstream behavior changed (and optionally re-suggest a shorter TTL).

---

## 6. API Contracts & Configuration Schemas

### 6.1 `caas-proxy.yaml`

```yaml
proxy_id: "proxy-edge-1"            # defaults to hostname
listen_addr: ":8080"
admin_addr: ":9090"

# Sidecar mode (single upstream):
# default_upstream: "http://localhost:3000"
# default_service_id: "product-service"

# Gateway mode (multi-service routing):
services:
  - service_id: "catalog-api"
    upstream: "http://demo-upstream:3000"
    match:
      path_prefix: "/catalog"
      strip_prefix: false
  - service_id: "users-api"
    upstream: "http://demo-upstream:3000"
    match:
      path_prefix: "/users"

control_plane:
  url: "http://caas-cp:8085"
  sync_mode: "sse"                  # sse | poll
  poll_interval: "5s"
  rules_backup_path: "/tmp/caas-rules-backup.json"

events:
  transport: "http"                 # http | kafka
  batch_size: 200
  flush_interval: "500ms"
  buffer_size: 10000
  # kafka:
  #   brokers: ["kafka:9092"]
  #   topic: "caas-traffic-events"

privacy:
  auth_salt: "${CAAS_AUTH_SALT}"    # random per-deployment secret for HMAC auth_fingerprint
  sensitive_fields:
    - "$.password"
    - "$.card.cvv"
    - "$.token"

cache:
  l1_max_size_mb: 256
  max_body_size_kb: 5120
  # redis:                          # optional L2
  #   addr: "redis:6379"
  #   db: 0

exclusions:
  - method: "*"
    path_pattern: "/auth/*"
  - method: "*"
    path_pattern: "~^/oauth/.*"
```

### 6.2 Core Wire Schemas (`caas-shared`)

```go
type TrafficEvent struct {
    ServiceID        string            `json:"service_id"`
    ProxyID          string            `json:"proxy_id"`
    Timestamp        time.Time         `json:"timestamp"`
    TraceID          string            `json:"trace_id"`
    Method           string            `json:"method"`
    Path             string            `json:"path"`
    Query            string            `json:"query"`
    AuthFingerprint  string            `json:"auth_fingerprint,omitempty"` // salted HMAC, never raw token
    HasAuthHeader    bool              `json:"has_auth_header"`
    RequestHeaders   map[string]string `json:"request_headers,omitempty"`  // stripped of auth/cookie
    ResponseStatus   int               `json:"response_status"`
    ResponseHash     string            `json:"response_hash"`              // sha256 hex
    ResponseSize     int               `json:"response_size_bytes"`
    ResponseCacheCtl string            `json:"response_cache_control,omitempty"`
    HasSetCookie     bool              `json:"has_set_cookie"`
    LatencyMS        int64             `json:"latency_ms"`
}

type CacheRule struct {
    RuleID                  string   `json:"rule_id"`
    Version                 int64    `json:"version"`
    ServiceID               string   `json:"service_id"`
    Method                  string   `json:"method"`
    PathPattern             string   `json:"path_pattern"` // exact, /prefix*, or ~regex
    RouteTemplate           string   `json:"route_template"`
    CacheKeyHeaders         []string `json:"cache_key_headers,omitempty"`
    TTLSeconds              int      `json:"ttl_seconds"`
    EnableBackgroundRefresh bool     `json:"enable_background_refresh"`
    RefreshIntervalSeconds  int      `json:"refresh_interval_seconds"`
    StaleIfErrorSeconds     int      `json:"stale_if_error_seconds"`
    CanarySampleRate        float64  `json:"canary_sample_rate"` // e.g. 0.02
    MaxDriftRate            float64  `json:"max_drift_rate"`     // e.g. 0.05
    Phase                   string   `json:"phase"`              // shadow | live | paused
    PurgeEpoch              int64    `json:"purge_epoch"`
}
```

### 6.3 Control Plane REST API

| Endpoint | Method | Description |
|---|---|---|
| `/api/v1/proxy/ingest` | `POST` | Receive batched `TrafficEvent`s from `caas-proxy` |
| `/api/v1/proxy/sync` | `POST` | Heartbeat, telemetry delta report (shadow/canary counters), and versioned ruleset pull |
| `/api/v1/proxy/sync/stream` | `GET` | SSE stream pushing ruleset version bumps and purge notifications |
| `/api/v1/services` | `GET`, `POST` | List or register services & routing configs |
| `/api/v1/endpoints` | `GET` | List discovered route templates with stability stats, auth classification, RPS, latency |
| `/api/v1/endpoints/:id` | `GET` | Detailed stability distribution, hash-change timeline, and concrete key samples |
| `/api/v1/suggestions` | `GET` | List generated cache suggestions ranked by estimated impact (latency/load saved) |
| `/api/v1/suggestions/:id/shadow` | `POST` | Move suggestion into Shadow mode (with optional TTL/refresh overrides) |
| `/api/v1/suggestions/:id/dismiss` | `POST` | Dismiss suggestion |
| `/api/v1/rules` | `GET`, `POST` | List all rules or manually create a rule |
| `/api/v1/rules/:id` | `PATCH`, `DELETE` | Update rule TTL/settings or delete rule |
| `/api/v1/rules/:id/promote` | `POST` | Promote rule from `shadow` → `live` (human approval gate) |
| `/api/v1/rules/:id/rollback` | `POST` | Demote rule from `live` → `shadow` or `paused` |
| `/api/v1/rules/:id/purge` | `POST` | Increment `purge_epoch` to invalidate cached entries across all proxies |
| `/api/v1/overview` | `GET` | Dashboard summary KPIs (hit rate, latency saved, active rules, shadow accuracy, circuit-breaker alerts) |
| `/metrics` | `GET` | Prometheus metrics |

### 6.4 Prometheus Metrics (Low-Cardinality Labels)

All path labels use the normalized `route_template` (e.g., `/products/{id}`) rather than raw URLs to prevent Prometheus cardinality explosion:

- `caas_proxy_requests_total{service, method, route, phase, result}` (`hit_l1`, `hit_l2`, `miss`, `stale`, `bypass`, `excluded`)
- `caas_proxy_request_duration_ms{service, method, route, phase, result}` (histogram)
- `caas_proxy_shadow_comparisons_total{service, method, route, outcome}` (`match`, `mismatch`)
- `caas_proxy_canary_comparisons_total{service, method, route, outcome}` (`match`, `mismatch`, `error`)
- `caas_proxy_cache_bytes{layer}` (`l1`)
- `caas_proxy_events_dropped_total`
- `caas_cp_rules_total{service, phase}`
- `caas_cp_circuit_breaker_trips_total{service, route, reason}`

---

## 7. Web Dashboard: `caas-ui` (React + TypeScript)

Served directly by `caas-cp` in production (via `go:embed`) and via Vite dev server during development.

### Core Views
1. **Overview**: Live KPI cards (Overall Hit Rate, Estimated Upstream Requests Saved, Avg Latency Reduction, Active Live / Shadow Rules, Recent Circuit-Breaker Alerts) + traffic & hit-rate time-series charts.
2. **Suggestions Inbox**: Ranked list of discovered cacheable endpoints showing:
   - Route template & service badge
   - Auth-safety badge (`Public`, `Shared behind Auth ✓`, `Personalized ✗`, `Unverified`)
   - Observed stability (`p10 / p50` duration) → Suggested TTL & SWR toggle
   - Simulated impact: Projected Hit Rate %, Upstream Load Reduction %, Latency Saved (ms)
   - Optional AI/LLM rationale & risk note
   - Actions: **Test in Shadow** (editable TTL), **Dismiss**
3. **Shadow Validation**: All rules currently in Shadow mode with live match vs. mismatch counters, accuracy percentage bar, sample count progress, and one-click **Promote to Live**.
4. **Live Rules & Guardrails**: Active rules showing hit rate (L1 vs L2), canary drift rate, background refresh health, and one-click **Purge Cache**, **Edit TTL**, or **Rollback to Shadow**.
5. **Discovered Endpoints Explorer**: Full table of every observed route template (including volatile and blocked/personalized endpoints) with inspection drawer showing why an endpoint was or wasn't recommended.

---

## 8. Demo & End-to-End Verification Harness

To make the entire value proposition immediately observable and testable locally, `caas` will include a `demo-upstream` service and a `traffic-gen` runner exposing 6 realistic API archetypes:

| Endpoint | Behavior | Expected CaaS Behavior |
|---|---|---|
| `GET /catalog/config` | Static JSON, 150ms latency | Suggested long TTL + background refresh; ~99% shadow match → Live |
| `GET /catalog/rates` | Changes every 45s, 200ms latency | Suggested ~20–30s TTL + SWR; high shadow match |
| `GET /catalog/products/{id}` | 50 product IDs, each stable for ~90s, 180ms latency | Auto-parameterized to `/catalog/products/{id}`; per-ID stability tracked; suggested ~45–60s TTL |
| `GET /catalog/featured` | Requires `Authorization` header, returns same catalog to all users | Detected as `shared_behind_auth` → safely suggested |
| `GET /users/me` | Requires `Authorization` header, returns user-specific JSON | Detected as `personalized_private` → **blocked** from shared cache |
| `GET /live/ticker` | Changes every request (random price) | Detected as **volatile** → not suggested |
| `POST /admin/flip-rates` | Flips `/catalog/rates` from 45s stability to changing every request | Triggers **Live Canary Drift** → Circuit Breaker auto-demotes rule back to Shadow! |
