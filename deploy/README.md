# CaaS Deployment & Demo Quickstart

This directory contains Docker Compose stacks, proxy/control-plane configurations, and Prometheus/Grafana observability assets for **CaaS (Cache-as-a-Service)**.

---

## 1. Lightweight Default Stack (SQLite + HTTP Events + L1 Cache)

Starts `demo-upstream`, `caas-cp`, `caas-proxy`, `caas-ui`, `prometheus`, and `grafana` with zero external database or broker dependencies:

```bash
cd deploy
docker-compose up --build -d
```

To inspect logs or tear down:

```bash
docker-compose logs -f caas-cp caas-proxy
docker-compose down -v
```

### Ports (Lightweight Stack)

| Service | Port | Purpose |
|---|---|---|
| `caas-proxy` | `http://localhost:8080` | Data-plane HTTP reverse proxy (gateway mode) |
| `caas-proxy` (admin) | `http://localhost:9090` | `/health`, `/metrics`, `/rules`, `POST /flush` |
| `caas-cp` | `http://localhost:8085` | Control Plane REST API, SSE sync, `/metrics` |
| `caas-ui` | `http://localhost:3001` | CaaS Web Dashboard |
| `demo-upstream` | `http://localhost:3000` | 6-archetype mock API + `/admin/flip-rates` |
| `prometheus` | `http://localhost:9091` | Scrapes `caas-proxy:9090` and `caas-cp:8085` every 5s |
| `grafana` | `http://localhost:3002` | Pre-provisioned CaaS Overview dashboard (`admin`/`admin`, anonymous access enabled) |

---

## 2. Full Production-Like Stack (+ Redis L2, Kafka, PostgreSQL, Prometheus, Grafana)

Starts the full stack backed by Redis L2 cache, Kafka traffic-event streaming, PostgreSQL storage, and pre-provisioned Prometheus & Grafana dashboards:

```bash
cd deploy
docker-compose -f docker-compose.full.yml up --build -d
```

To stop and clean up:

```bash
docker-compose -f docker-compose.full.yml down -v
```

### Additional Ports (Full Stack)

| Service | Port | Purpose |
|---|---|---|
| `redis` | `localhost:6379` | Shared L2 cache across proxy replicas |
| `postgres` | `localhost:5432` | Control Plane persistence (`caas`/`caas`, db `caas`) |
| `kafka` | `localhost:9092` | `caas-traffic-events` topic (KRaft single-node) |
| `prometheus` | `http://localhost:9091` | Scrapes `caas-proxy:9090` and `caas-cp:8085` |
| `grafana` | `http://localhost:3002` | Pre-provisioned CaaS Overview dashboard (`admin`/`admin`) |

---

## 3. End-to-End Demo Walkthrough

1. **Start traffic through `caas-proxy`**:
   ```bash
   ../demo-upstream/traffic_gen.sh
   ```
   (Supports `PROXY_URL`, `CONCURRENCY`, `ROUNDS`, `SLEEP_SEC`.)

2. **Watch automatic discovery & safety classification** in `http://localhost:3001` (or `curl http://localhost:8085/api/v1/suggestions`):
   - `GET /catalog/config` → suggested long TTL (`public`)
   - `GET /catalog/rates` → suggested ~20–30s TTL + SWR (`public`)
   - `GET /catalog/products/{id}` → auto-parameterized across IDs `1..50` (`public`)
   - `GET /catalog/featured` → verified `shared_behind_auth` across 4 users and safely suggested
   - `GET /users/me` → classified `personalized_private` and **blocked** from shared caching
   - `GET /live/ticker` → classified **volatile** and not suggested
   - `GET /auth/session` → excluded & sets `Set-Cookie` + `Cache-Control: private, no-store`

3. **Validate in Shadow & Promote to Live**:
   - Click **Test in Shadow** on `/catalog/rates` (and `/catalog/config`).
   - Watch Shadow accuracy climb toward ~100% under **Shadow Validation**.
   - Click **Promote to Live** and verify sub-2ms `X-CaaS-Cache: HIT-L1` responses:
     ```bash
     curl -i http://localhost:8080/catalog/rates
     ```

4. **Trigger Live Canary Drift & Circuit-Breaker Auto-Demotion**:
   ```bash
   ../demo-upstream/traffic_gen.sh --flip-rates
   # or directly:
   curl -X POST http://localhost:3000/admin/flip-rates
   ```
   `/catalog/rates` switches from 45s stability windows to changing on every single request. As `caas-proxy` runs async canary checks on Live cache hits, `caas-cp` detects drift exceeding `max_drift_rate` and automatically demotes `/catalog/rates` back to `shadow`, surfacing a Circuit-Breaker alert in the dashboard and incrementing `caas_cp_circuit_breaker_trips_total`.

   Toggle it back to stable mode anytime with another `POST /admin/flip-rates`.
