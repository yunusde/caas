# `demo-upstream` & Traffic Generation Use Cases

`demo-upstream` is a mock HTTP API server paired with a concurrent traffic generator ([`traffic_gen.sh`](traffic_gen.sh)) designed to exercise every stage of the CaaS lifecycle: **endpoint discovery**, **path parameterization**, **auth-safety classification**, **Shadow validation**, **Live caching**, **explicit safety bypass**, and **Canary drift circuit breaking**.

---

## Traffic Generation Use Cases

When [`traffic_gen.sh`](traffic_gen.sh) runs against `caas-proxy`, each worker executes a weighted 10-step rotation across 7 endpoints (6 core archetypes + 1 safety-bypass route), rotating across 4 simulated user identities (`Bearer user-alice`, `Bearer user-bob`, `Bearer user-charlie`, `Bearer user-dave`).

### Summary Matrix

| # | Use Case / Archetype | Endpoint | Weight | Auth | Latency | Stability Behavior | Expected CaaS Outcome |
|---|---|---|---:|---|---:|---|---|
| 1 | **Static Slow Config** | `GET /catalog/config` | 10% | Public | ~120ms | Static JSON (never changes) | Suggested with long TTL; ~100% Shadow accuracy → fast Live hits |
| 2 | **Periodic Data & Canary Drift** | `GET /catalog/rates` | 20% | Public | ~150ms | Deterministic 45s windows (flippable to volatile) | Suggested ~20–30s TTL + SWR; promotes to Live; auto-demotes on drift after `--flip-rates` |
| 3 | **Parameterized Collection** | `GET /catalog/products/{id}` | 20% | Public | ~140ms | 50 IDs (`1..50`), each deterministic for 90s | Auto-parameterized to `/catalog/products/{id}`; per-ID stability tracked |
| 4 | **Shared Behind Auth** | `GET /catalog/featured` | 20% | Bearer (4 users) | ~130ms | Identical JSON across all authenticated users | Classified `shared_behind_auth` via cross-user hash verification → safely suggested |
| 4b | **Shared Behind Auth (POST JSON, Partial Body Effect)** | `POST /catalog/featured/query` | weight 2 | Bearer (4 users) | ~130ms | Identical JSON across users for same `(category, region, limit)`; ignores volatile `request_id`, `client_timestamp`, `trace_note` | Tests POST caching, canonical JSON hashing, and `cache_key_body_fields` (`$.category`, `$.region`, `$.limit`) |
| 4c | **POST Search with Body + Vary Headers** (`search`) | `POST /catalog/search` | weight 2 | Public | ~135ms | Deterministic 60s windows; varies by JSON body (`category`, `limit`) + `Accept-Language` & `X-Currency` (`Vary` set; noisy `X-Request-Id` ignored) | Auto-suggested POST rule with canonical body hash + auto-detected `cache_key_headers: ["Accept-Language", "X-Currency"]` |
| 5 | **Personalized Private** | `GET /users/me` | 10% | Bearer (4 users) | ~80ms | Deterministic per user, unique per token | Classified `personalized_private` → **blocked** from shared caching |
| 6 | **Always-Volatile Stream** | `GET /live/ticker` | 10% | Public | ~40ms | Unique `seq`, `nonce`, `timestamp`, and price every request | Classified **volatile** (~0% stability) → not suggested |
| 7 | **Explicit Safety Bypass** | `GET /auth/session` | 10% | Public | ~25ms | Unique `session_id`; sends `Set-Cookie` + `Cache-Control: private, no-store` | Classified `explicit_no_cache` → bypassed & excluded from suggestions |

---

### Detailed Use Cases

#### 1. Static Cacheable Endpoint (`GET /catalog/config`)
- **Purpose:** Baseline happy-path caching and latency savings.
- **Behavior:** Returns a static catalog configuration payload after ~120ms of simulated upstream latency.
- **What it proves:** CaaS discovers the endpoint, recommends a long TTL, achieves ~100% Shadow match accuracy, and drops response latency from ~120ms to sub-2ms on Live L1/L2 hits.

#### 2. Windowed Stability & Live Canary Drift (`GET /catalog/rates`)
- **Purpose:** Demonstrates periodic TTL recommendation, SWR, and automated circuit-breaker protection when upstream behavior changes unexpectedly.
- **Behavior:** By default (`stable_45s` mode), responses are deterministic within 45-second UTC buckets (`unix / 45`). When toggled via `POST /admin/flip-rates`, every request returns a unique `seq`, `nonce`, and shifting exchange rates (`volatile` mode).
- **Traffic shaping:** Allocated **20%** of traffic (2 of every 10 slots) so Shadow validation converges rapidly and Live Canary sampling detects drift quickly after a flip.
- **What it proves:**
  1. Normal operation: CaaS measures the 45s stability window, suggests a shorter TTL + SWR, validates in Shadow, and serves Live cache hits.
  2. Drift scenario: Triggering `--flip-rates` causes async canary checks on Live hits to mismatch upstream; `caas-cp` trips the circuit breaker, auto-demotes the rule back to `shadow`, and surfaces an alert.

#### 3. Path Parameterization & Hot/Tail Key Distribution (`GET /catalog/products/{id}`)
- **Purpose:** Validates automatic URL path normalization and per-key stability tracking across a resource collection.
- **Behavior:** Serves 50 deterministic products (`id` `1..50`), each stable within a 90-second bucket (`unix / 90`), with ~140ms latency. Out-of-range IDs return `404`.
- **Traffic shaping:** Allocated **20%** of traffic. Two-thirds of requests (`iter % 3 != 0`) target hot IDs `1..10`, while one-third (`iter % 3 == 0`) sample uniformly across `1..50`. This mirrors real-world skewed access patterns so per-key stability converges quickly while still exercising all 50 IDs.
- **What it proves:** CaaS collapses concrete paths (`/catalog/products/7`, `/catalog/products/42`, ...) into a single parameterized route `/catalog/products/{id}` without conflating distinct products' response hashes.

#### 4. Shared Content Behind Authentication (`GET /catalog/featured`)
- **Purpose:** Demonstrates safe caching of authenticated endpoints whose payloads do not vary by user.
- **Behavior:** Requires an `Authorization` header (returns `401` with `WWW-Authenticate: Bearer realm="caas-demo"` if absent) and returns the same curated campaign payload for all users after ~130ms.
- **Traffic shaping:** Allocated **20%** of traffic, rotating across all 4 bearer tokens (`user-alice`, `user-bob`, `user-charlie`, `user-dave`).
- **What it proves:** CaaS hashes responses per salted user identity fingerprint, confirms identical payloads across multiple distinct users, classifies the route as `shared_behind_auth`, and safely recommends shared caching.

#### 4b. Shared Content Behind Auth via POST JSON (`POST /catalog/featured/query`, `--only featured-post`)
- **Purpose:** Demonstrates non-REST `POST`-for-read caching where only a subset of JSON request body fields determines the response.
- **Behavior:** Requires an `Authorization` header (~130ms latency) and accepts a JSON body:
  - **Effective fields:** `category`, `region`, `limit` — determine the returned curated items and metadata.
  - **Non-effective (volatile) fields:** `request_id`, `client_timestamp`, `trace_note` — accepted in the request body but ignored by the upstream handler.
- **Traffic shaping:** Rotates across 4 bearer tokens, a small set of `(category, region, limit)` combinations, and per-request volatile metadata fields (while alternating JSON key order).
- **What it proves:** Shared caching behind auth over `POST` with JSON bodies, canonical JSON hashing (key-order insensitive), and selective body keying (`cache_key_body_fields`: `$.category`, `$.region`, `$.limit`) to ignore volatile metadata fields.

#### 5. Personalized Private Data Leak Prevention (`GET /users/me`)
- **Purpose:** Verifies that user-specific authenticated responses are never leaked across users in a shared cache.
- **Behavior:** Requires an `Authorization` header and derives a unique profile (`user_id`, `username`, `email`, `tier`, `credit_usd`, `private_token`, `preferences`) from the SHA-256 hash of the bearer token (~80ms latency).
- **Traffic shaping:** Allocated **10%** of traffic across the same 4 bearer tokens.
- **What it proves:** Even though each individual user gets a stable response, cross-user hash comparison detects divergence across identities, classifying the endpoint as `personalized_private` and blocking it from shared caching.

#### 6. Real-Time Volatile Data (`GET /live/ticker`)
- **Purpose:** Confirms CaaS avoids recommending caches for endpoints that change on every request.
- **Behavior:** Returns an atomic sequence number, nanosecond nonce, timestamp, and sinusoidal price/volume on every request (~40ms latency).
- **What it proves:** Stability analysis observes near-zero hash repetition and suppresses cache suggestions.

#### 7. HTTP Header Safety Bypass (`GET /auth/session`)
- **Purpose:** Verifies strict compliance with non-cacheable HTTP response semantics.
- **Behavior:** Issues a unique `session_id`, sets `Set-Cookie: caas_session=...; Path=/; HttpOnly; SameSite=Lax`, and sets `Cache-Control: private, no-store` (~25ms latency).
- **What it proves:** `caas-proxy` and `caas-cp` immediately bypass and exclude session/cookie-bearing and `no-store` responses from caching and suggestions.

---

## Traffic Generator Usage

Run via the root `Makefile` or invoke [`traffic_gen.sh`](traffic_gen.sh) directly:

```bash
# Continuous demo traffic (4 workers, 0.15s sleep, infinite rounds)
make traffic
# or:
./demo-upstream/traffic_gen.sh
```

### Common Scenarios

| Scenario | Command |
|---|---|
| **Continuous local demo** (prints `/catalog/rates` `X-CaaS-Cache` probe every 15s) | `./demo-upstream/traffic_gen.sh` |
| **List available use-case names** | `./demo-upstream/traffic_gen.sh --list` |
| **Single use case** (e.g., only `/catalog/rates`) | `./demo-upstream/traffic_gen.sh --only rates` |
| **Multiple specific use cases** | `./demo-upstream/traffic_gen.sh --only config,products,featured --rounds 50` |
| **Filter via environment variable with `make`** | `USE_CASES=users,ticker make traffic` |
| **Bounded burst / smoke test** (e.g., 4 workers × 50 rounds = 200 requests) | `./demo-upstream/traffic_gen.sh --concurrency 4 --rounds 50 --sleep 0.05` |
| **Higher load test** | `./demo-upstream/traffic_gen.sh --concurrency 12 --sleep 0.05` |
| **Target a non-default proxy URL** | `./demo-upstream/traffic_gen.sh --proxy http://localhost:8080` |
| **Trigger Canary Drift** (toggle `/catalog/rates` between `stable_45s` and `volatile`) | `./demo-upstream/traffic_gen.sh --flip-rates` (or `make flip-rates`) |
| **Check upstream state & request count** | `./demo-upstream/traffic_gen.sh --status` |

### Configuration Reference

All options can be passed via CLI flags or environment variables:

| Env Var | Flag | Default | Description |
|---|---|---|---|
| `PROXY_URL` | `--proxy URL` | `http://localhost:8080` | Target `caas-proxy` base URL |
| `UPSTREAM_ADMIN_URL` | *(env only)* | `http://localhost:3000` | `demo-upstream` base URL for `--flip-rates` and `--status` |
| `CONCURRENCY` | `--concurrency N` | `4` | Number of concurrent worker loops |
| `ROUNDS` | `--rounds N` | `0` | Requests per worker (`0` = run until `Ctrl+C`) |
| `SLEEP_SEC` | `--sleep SEC` | `0.15` | Delay between requests per worker in seconds |
| `USE_CASES` | `--use-cases LIST` | `all` | Comma-separated subset (`config,rates,products,featured,featured-post,search,users,ticker,session`) |
| `USE_CASES` | `--only LIST` / `--use-cases LIST` | `all` | Comma-separated use cases (`config`, `rates`, `products`, `featured`, `featured-post`, `users`, `ticker`, `session`, or `all`). Repeatable on CLI. |

---

## Admin & Control Endpoints on `demo-upstream`

| Endpoint | Method | Description |
|---|---|---|
| `/admin/flip-rates` | `POST` | Toggles `/catalog/rates` between `stable_45s` and `volatile` mode. Accepts optional `?volatile=true` or `?volatile=false` to set state explicitly. |
| `/admin/status` | `GET` | Returns current `rates_volatile`, `mode`, `uptime_seconds`, and total `requests_served`. |
| `/health` | `GET` | Liveness check (`{"status":"ok"}`). |

### Running `demo-upstream` Standalone

```bash
cd demo-upstream
go run . -addr :3000                 # default (with simulated latencies)
go run . -addr :3000 -disable-latency # disable simulated latencies (or DISABLE_LATENCY=true)
```
