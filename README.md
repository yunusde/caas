# CaaS — Adaptive Cache-as-a-Service

**CaaS** is a zero-code, adaptive HTTP caching platform built in Go and React. It sits in front of your upstream APIs, observes live traffic safely (never storing raw bodies or auth tokens), automatically discovers cacheable endpoints, validates candidate cache policies in **Shadow Mode**, promotes them to **Live Mode**, and protects data freshness with a **canary drift circuit breaker**.

---

## Key Features

- **Automatic Endpoint Discovery & Parameterization** — Normalizes concrete paths (e.g., `/catalog/products/42` → `/catalog/products/{id}`), measures response stability windows, and simulates TTL hit-rate vs. staleness trade-offs.
- **Auth-Safety Verification** — Cross-checks response hashes across distinct authenticated identities (using salted HMAC fingerprints) to distinguish `public`, `shared_behind_auth`, `personalized_private`, and `explicit_no_cache` endpoints, automatically blocking personalized responses from shared caching.
- **Shadow Validation & Safe Promotion** — Test any cache rule in Shadow Mode against real traffic before serving a single cached response; compare cached hashes against live upstream responses until accuracy converges.
- **Live Canary Drift Circuit Breaker** — Continuously samples live cache hits against upstream responses and automatically demotes drifting rules back to Shadow Mode with full audit alerts.
- **Two-Tier Caching & Stale-While-Revalidate** — Byte-bounded in-memory L1 LRU cache with optional shared Redis L2, request coalescing (`singleflight`), proactive background refresh, and `stale-if-error` fallback.
- **Connected Proxy & Upstream Management UI** — Inspect live `caas-proxy` instances, monitor ruleset sync convergence and L1/L2 cache usage, pause/resume caching (bypass mode), flush caches, force resyncs, and add/edit/override upstream routes live via SSE.
- **Operational Safety & Observability** — Monotonic ruleset versioning with full audit history, one-click emergency **Pause All** kill-switch, and pre-provisioned Prometheus & Grafana dashboards.

---

## Architecture

```text
                  ┌──────────────────────────────────────┐
                  │         caas-ui (React/Vite)         │
                  │  Dashboard · Rules · Proxies · Audit │
                  └──────────────────┬───────────────────┘
                                     │ REST API
                                     ▼
┌──────────────┐  Traffic Events  ┌──────────────────────┐  SSE / Sync   ┌───────────────┐
│  caas-proxy  │ ───────────────► │       caas-cp        │ ────────────► │  caas-proxy   │
│  (L1 + L2)   │  (HTTP / Kafka)  │  Analyzer · Lifecycle│  Rules &      │  (Data Plane) │
└──────┬───────┘                  │  SQLite / PostgreSQL │  Upstreams    └───────┬───────┘
       │                          └──────────────────────┘                       │
       └─────────────────────────────► Upstream APIs ◄───────────────────────────┘
```

### Repository Layout

| Directory | Description |
|---|---|
| `caas-proxy/` | Data-plane HTTP reverse proxy (gateway/sidecar router, L1/L2 cache, shadow/canary evaluator, SSE ruleset sync, Kafka/HTTP event dispatcher). |
| `caas-cp/` | Control Plane server (traffic analyzer, suggestion generator, optional LLM advisor, rule lifecycle & circuit breaker, proxy registry, SQLite/PostgreSQL storage, REST + SSE API). |
| `caas-ui/` | React + TypeScript + Tailwind operator dashboard. |
| `caas-shared/` | Shared Go schemas, path normalizer, rule matcher, and cache key generator. |
| `demo-upstream/` | 6-archetype mock upstream API and traffic generator (`traffic_gen.sh`) for local demos and drift testing. |
| `deploy/` | `docker-compose` stacks (lightweight and full production-like), configs, and Prometheus/Grafana provisioning. |
| `docs/` | [Architecture Spec](docs/architecture-spec.md), [API Contract](docs/api-contract.md), and [Implementation Plan](docs/implementation-plan.md). |

---

## Quick Start

### Option 1 — Lightweight Docker Stack (SQLite + L1 Cache + Prometheus + Grafana)

```bash
make up-docker
```

### Option 2 — Full Production-Like Docker Stack (+ Redis L2, Kafka, PostgreSQL)

```bash
make up-docker-full
```

### Option 3 — Hybrid Local Mode (Apps on host, Prometheus & Grafana in Docker)

```bash
make up-local
```

### Generate Demo Traffic

```bash
make traffic
```

Trigger live canary drift on `/catalog/rates` to watch the circuit breaker auto-demote a live rule:

```bash
make flip-rates
```

### Service Endpoints

| Service | URL | Purpose |
|---|---|---|
| **CaaS Dashboard** | `http://localhost:3001` | Web UI (Overview, Suggestions, Shadow, Live Rules, Endpoints, Connected Proxies, Ruleset History) |
| **caas-proxy** | `http://localhost:8080` | Data-plane HTTP proxy |
| **caas-proxy (admin)** | `http://localhost:9090` | `/health`, `/metrics`, `/rules`, `POST /flush` |
| **caas-cp** | `http://localhost:8085` | Control Plane REST API, SSE sync, `/metrics` |
| **demo-upstream** | `http://localhost:3000` | Demo API + `POST /admin/flip-rates` |
| **Prometheus** | `http://localhost:9091` | Metrics scraping |
| **Grafana** | `http://localhost:3002` | Pre-provisioned CaaS dashboard (`admin` / `admin`) |

Additional ports in `make up-docker-full`: Redis (`localhost:6379`), PostgreSQL (`localhost:5432`), Kafka (`localhost:9092`, host listener `localhost:29092`).

---

## End-to-End Walkthrough

1. Start the stack (`make up-docker` or `make up-docker-full`) and run `make traffic`.
2. Open **http://localhost:3001**:
   - **Suggestions Inbox** surfaces cacheable endpoints (`/catalog/config`, `/catalog/rates`, `/catalog/products/{id}`, `/catalog/featured`) while automatically blocking personalized (`/users/me`), volatile (`/live/ticker`), and excluded (`/auth/session`) routes.
   - Click **Test in Shadow** on a suggestion, wait for Shadow accuracy to stabilize, then click **Promote to Live**.
   - Verify cached responses via `curl -i http://localhost:8080/catalog/rates` (`X-CaaS-Cache: HIT-L1`).
3. Open **Connected Proxies** in the sidebar to:
   - Monitor each proxy's online/SSE status, ruleset version convergence, uptime, and L1/L2 cache usage.
   - **Pause Caching** (per-proxy bypass mode), **Flush Cache**, **Force Resync**, or **Disconnect** a proxy.
   - **Add**, **Edit**, **Override**, or **Remove** upstream routes and push them live to all connected proxies via SSE.
4. Run `make flip-rates` to induce upstream drift on `/catalog/rates` and observe the circuit breaker automatically demote the rule back to Shadow Mode.

---

## Development & Testing

```bash
# Run all Go unit tests and UI TypeScript typecheck
make test

# Build the production UI bundle
make build-ui

# Inspect container logs (override SERVICES='caas-cp caas-proxy')
make logs-docker
make logs-docker-full

# Tear down stacks and delete volumes
make clean-docker
make clean-docker-full
```

---

## Documentation

- [Architecture Specification](docs/architecture-spec.md)
- [Control Plane API Contract](docs/api-contract.md)
- [Deployment & Observability Guide](deploy/README.md)
- [Demo Upstream & Traffic Generation Use Cases](demo-upstream/README.md)
