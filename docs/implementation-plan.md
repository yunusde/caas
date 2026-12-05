# CaaS — Phased Implementation Plan

**Date:** 2026-12-05  
**Companion Spec:** [architecture-spec.md](./architecture-spec.md)

---

## Repository Structure (`/Users/yunus.demir/Desktop/projects/caas`)

```text
caas/
├── go.work
├── docs/
│   ├── architecture-spec.md
│   └── implementation-plan.md
├── caas-shared/                 # Shared Go contracts, cache keying, rule matching, route normalizer
│   ├── schemas/                 # TrafficEvent, CacheRule, EndpointProfile, Suggestion, Sync payloads
│   ├── keys/                    # Deterministic SHA-256 cache key builder
│   ├── rules/                   # Lock-free precompiled RuleSnapshot matcher (exact, wildcard, regex)
│   └── normalize/               # Path parameterization & cardinality-based template inference
├── caas-proxy/                  # Unified Data Plane binary (Go)
│   ├── config/                  # YAML + env config loader (sidecar & gateway modes)
│   ├── router/                  # Host / path-prefix service router
│   ├── cache/                   # Byte-bounded L1 LRU with strict TTL + optional L2 Redis + singleflight
│   ├── proxy/                   # ReverseProxy, Listen/Shadow/Live pipeline, SWR, stale-if-error, canary
│   ├── privacy/                 # Sensitive JSON masker & salted HMAC auth_fingerprint
│   ├── events/                  # Bounded ring buffer + pluggable EventSink (HTTP batcher, Kafka)
│   ├── sync/                    # Outbound SSE + polling CP sync client & local rule backup
│   └── metrics/                 # Prometheus metrics
├── caas-cp/                     # Control Plane & Analyzer binary (Go)
│   ├── config/                  # YAML + env config loader
│   ├── store/                   # Repository interface + SQLite (default) + PostgreSQL adapter
│   ├── ingest/                  # HTTP batch ingest handler + optional Kafka consumer
│   ├── analyzer/                # Stability window tracker, auth-safety classifier, TTL/SWR estimator, simulator
│   ├── advisor/                 # Optional LLM Advisor interface (Noop + Gemini/OpenAI-compatible)
│   ├── lifecycle/               # State machine, rule versioning, purge epochs, canary circuit breaker
│   ├── api/                     # REST API + SSE hub + embedded UI static server
│   └── metrics/                 # Prometheus metrics
├── caas-ui/                     # Web Dashboard (React + TypeScript + Vite)
│   ├── src/
│   │   ├── api/                 # Typed REST client
│   │   ├── pages/               # Overview, Suggestions, Shadow, Live Rules, Endpoints Explorer
│   │   └── components/          # Safety badges, stability charts, rule editors, alert banners
├── demo-upstream/               # Realistic 6-archetype mock API + behavior-flip endpoint + traffic generator
└── deploy/
    ├── docker-compose.yml       # Default lightweight stack (proxy + cp + demo-upstream)
    ├── docker-compose.full.yml  # Full production-like stack (+ Redis, Kafka, Postgres, Prometheus, Grafana)
    └── observability/           # Prometheus scrape config & Grafana dashboard
```

---

## Milestones & Acceptance Criteria

### Milestone 1: Shared Core (`caas-shared`)
- Define wire schemas (`TrafficEvent`, `CacheRule`, `SyncRequest`/`SyncResponse`, `Suggestion`, `EndpointProfile`).
- Implement deterministic `GenerateCacheKey` (`service_id`, `rule_version`, `purge_epoch`, method, path, sorted query, declared headers).
- Implement precompiled `RuleSnapshot` matcher (exclusions > static > dynamic; exact, suffix `*`, and `~` regex; thread-safe atomic swap).
- Implement `PathNormalizer` (numeric IDs, UUIDs, hex tokens, dates, plus adaptive cardinality collapsing and explicit template overrides).
- **Verification**: Comprehensive Go unit tests covering key determinism, regex/wildcard/exclusion precedence, concurrent matcher reads/swaps (`-race`), and path normalization edge cases.

### Milestone 2: Unified Data Plane (`caas-proxy`)
- Implement service router supporting sidecar (`default_upstream`) and gateway (`Host` / `path_prefix` + optional `strip_prefix`) modes.
- Implement byte-bounded L1 LRU cache with strict `ExpiresAt` enforcement, `StaleUntil` support, and `singleflight` miss coalescing.
- Implement optional L2 Redis adapter behind `L2Store` interface (graceful bypass on Redis error).
- Implement full Listen → Shadow → Live proxy handler:
  - Cache-safety guardrails (`Set-Cookie`, `Cache-Control: private|no-store`, status filtering, max body size).
  - Proactive background refresh (deduplicated via `sync.Map`, tagged `X-CaaS-Internal: refresh`).
  - `stale-if-error` fallback on upstream 5xx/timeouts.
  - Low-rate async canary sampling (`X-CaaS-Internal: canary`) reporting match/mismatch deltas.
- Implement privacy pipeline (sensitive JSON field hashing + salted HMAC `auth_fingerprint` + stripping raw `Authorization`/`Cookie` headers).
- Implement bounded ring-buffer event dispatcher with batched HTTP `EventSink` (and Kafka `EventSink` stub/adapter).
- Implement outbound CP sync client (SSE + polling fallback + local JSON backup file).
- Expose Admin API (`/health`, `/metrics`, `/rules`, `/flush`).
- **Verification**: Go unit + integration tests with `httptest` upstream covering L1 TTL expiry, byte eviction, singleflight coalescing, shadow hash comparison, canary sampling, stale-if-error, privacy redaction, and race detection (`go test -race ./...`).

### Milestone 3: Control Plane, Statistical Analyzer & Circuit Breaker (`caas-cp`)
- Implement `Repository` interface with embedded SQLite (WAL mode) default implementation.
- Implement HTTP batch ingestion endpoint (`POST /api/v1/proxy/ingest`).
- Implement streaming `Analyzer`:
  - Per-concrete-key hash stability run tracker + periodic right-censored checkpointing for unchanged keys.
  - Auth-variance safety classifier (`public`, `shared_behind_auth`, `personalized_private`, `unverified_auth`, `explicit_no_cache`).
  - Stability quantile TTL estimator (`p10` with safety margin), SWR/background-refresh recommender, confidence scorer, and event-window hit-rate/latency/staleness simulator.
- Implement `LifecycleManager`:
  - State transitions (`suggested` → `shadow` → `live`, `dismiss`, `rollback`, `purge`), monotonic `ruleset_version`, and SSE broadcast hub to connected proxies.
  - Automatic circuit breaker consuming proxy canary mismatch reports and demoting drifting `live` rules back to `shadow` with audit event + alert.
- Implement full Control Plane REST API + Prometheus `/metrics`.
- **Verification**: Unit tests simulating all 6 traffic archetypes (static, periodic, parameterized, shared-behind-auth, personalized, volatile) plus drift-triggered circuit-breaker demotion; API integration tests.

### Milestone 4: Optional LLM Advisor & Production Adapters
- Define `Advisor` interface (`AnalyzeEndpoint(ctx, EndpointProfile) (*Advice, error)`) with `NoopAdvisor` default and a configurable Gemini/OpenAI-compatible HTTP advisor (strictly sending aggregated profiles only).
- Implement optional production infrastructure adapters:
  - Kafka `EventSink` (`caas-proxy`) & Kafka `EventSource` (`caas-cp`).
  - PostgreSQL `Repository` (`caas-cp`).
- **Verification**: Mock-server tests for LLM advisor (including graceful timeout/failure fallback) and `docker-compose.full.yml` smoke test with Redis/Kafka/Postgres.

### Milestone 5: Web Dashboard (`caas-ui`)
- Scaffold Vite + React + TypeScript app in `caas-ui/`.
- Build the 5 views: **Overview**, **Suggestions Inbox**, **Shadow Validation**, **Live Rules & Guardrails**, and **Discovered Endpoints Explorer**.
- Support one-click actions: Test in Shadow (with editable TTL/refresh), Promote to Live, Rollback, Purge Cache, Dismiss, and view AI/statistical rationale + stability breakdown.
- Wire static build embedding into `caas-cp` (plus Vite proxy config for fast local dev).
- **Verification**: TypeScript typecheck (`tsc --noEmit`), production Vite build, and live browser verification of the full UI workflow.

### Milestone 6: Demo Harness & End-to-End Verification
- Build `demo-upstream` with the 6 endpoint archetypes + `/admin/flip-rates` trigger and a configurable traffic generator.
- Create `deploy/docker-compose.yml` (lightweight zero-friction stack) and `deploy/docker-compose.full.yml` (with Redis, Kafka, Postgres, Prometheus, Grafana).
- Run end-to-end verification walkthrough:
  1. Generate traffic → confirm `caas-cp` parameterizes `/catalog/products/{id}`, suggests TTLs for static/periodic/parameterized/shared-behind-auth endpoints, and blocks `/users/me` (`personalized_private`) and `/live/ticker` (`volatile`).
  2. Move suggestions to Shadow → verify `shadow_match` approaches ~100%.
  3. Promote `/catalog/rates` to Live → verify `X-CaaS-Cache: HIT-L1` and latency drop from ~200ms to <2ms.
  4. Call `/admin/flip-rates` → verify canary sampling detects mismatch drift and circuit breaker automatically demotes `/catalog/rates` back to Shadow.
