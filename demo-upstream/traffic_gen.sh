#!/usr/bin/env bash
set -euo pipefail

# CaaS Demo Traffic Generator
# Generates realistic concurrent traffic through caas-proxy across all 6 archetypes
# plus /auth/session so CaaS discovers endpoints, verifies shared_behind_auth vs
# personalized_private, validates Shadow accuracy, serves Live hits, and detects
# Canary Drift after /admin/flip-rates.

PROXY_URL="${PROXY_URL:-http://localhost:8080}"
UPSTREAM_ADMIN_URL="${UPSTREAM_ADMIN_URL:-http://localhost:3000}"
CONCURRENCY="${CONCURRENCY:-4}"
ROUNDS="${ROUNDS:-0}"         # 0 = run continuously until Ctrl+C
SLEEP_SEC="${SLEEP_SEC:-0.15}"

TOKENS=(
  "Bearer user-alice"
  "Bearer user-bob"
  "Bearer user-charlie"
  "Bearer user-dave"
)

usage() {
  cat <<EOF
Usage: $(basename "$0") [options]

Environment variables (or flags):
  PROXY_URL           Target caas-proxy URL (default: http://localhost:8080)
  UPSTREAM_ADMIN_URL  demo-upstream admin URL (default: http://localhost:3000)
  CONCURRENCY         Number of concurrent worker loops (default: 4)
  ROUNDS              Iterations per worker; 0 = infinite (default: 0)
  SLEEP_SEC           Delay between requests per worker in seconds (default: 0.15)

Options:
  --proxy URL         Override PROXY_URL
  --concurrency N     Override CONCURRENCY
  --rounds N          Override ROUNDS
  --sleep SEC         Override SLEEP_SEC
  --flip-rates        Trigger POST \$UPSTREAM_ADMIN_URL/admin/flip-rates and exit
  --status            Query GET \$UPSTREAM_ADMIN_URL/admin/status and exit
  -h, --help          Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --proxy)
      PROXY_URL="$2"
      shift 2
      ;;
    --concurrency)
      CONCURRENCY="$2"
      shift 2
      ;;
    --rounds)
      ROUNDS="$2"
      shift 2
      ;;
    --sleep)
      SLEEP_SEC="$2"
      shift 2
      ;;
    --flip-rates)
      echo "Flipping /catalog/rates volatility via ${UPSTREAM_ADMIN_URL}/admin/flip-rates ..."
      curl -fsS -X POST "${UPSTREAM_ADMIN_URL}/admin/flip-rates"
      echo
      exit 0
      ;;
    --status)
      curl -fsS "${UPSTREAM_ADMIN_URL}/admin/status"
      echo
      exit 0
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

PIDS=()
cleanup() {
  echo ""
  echo "[traffic_gen] Stopping ${#PIDS[@]} workers..."
  for pid in "${PIDS[@]:-}"; do
    kill "$pid" 2>/dev/null || true
  done
  wait 2>/dev/null || true
  echo "[traffic_gen] Stopped."
}
trap cleanup INT TERM

hit() {
  local path="$1"
  local auth="${2:-}"
  if [[ -n "$auth" ]]; then
    curl -sS -o /dev/null --max-time 5 -H "Authorization: ${auth}" "${PROXY_URL}${path}" || true
  else
    curl -sS -o /dev/null --max-time 5 "${PROXY_URL}${path}" || true
  fi
}

worker_loop() {
  local worker_id="$1"
  local iter=0
  local token_count="${#TOKENS[@]}"

  while true; do
    iter=$((iter + 1))
    local tok_idx=$(( (iter + worker_id) % token_count ))
    local auth="${TOKENS[$tok_idx]}"

    # Mix hot product IDs (1..10) and full catalog (1..50) so per-key stability
    # converges fast while still exercising all 50 parameterized IDs.
    local prod_id
    if (( iter % 3 == 0 )); then
      prod_id=$(( (RANDOM % 50) + 1 ))
    else
      prod_id=$(( (RANDOM % 10) + 1 ))
    fi

    # Weighted rotation hitting all 6 archetypes + /auth/session.
    case $(( (iter + worker_id) % 10 )) in
      0|5)
        # Archetype 2: 45s stable rates (higher frequency for Shadow & Live Canary demo)
        hit "/catalog/rates"
        ;;
      1)
        # Archetype 1: Static slow config
        hit "/catalog/config"
        ;;
      2|6)
        # Archetype 3: Parameterized products 1..50
        hit "/catalog/products/${prod_id}"
        ;;
      3|7)
        # Archetype 4: Shared behind Auth (same payload across all 4 users)
        hit "/catalog/featured" "${auth}"
        ;;
      4)
        # Archetype 5: Personalized Private (different payload per user -> blocked)
        hit "/users/me" "${auth}"
        ;;
      8)
        # Archetype 6: Volatile every request -> blocked
        hit "/live/ticker"
        ;;
      9)
        # Safety bypass: Set-Cookie + Cache-Control: private, no-store
        hit "/auth/session"
        ;;
    esac

    if (( ROUNDS > 0 && iter >= ROUNDS )); then
      break
    fi
    sleep "${SLEEP_SEC}"
  done
}

echo "[traffic_gen] Target proxy: ${PROXY_URL}"
echo "[traffic_gen] Concurrency:  ${CONCURRENCY} workers (rounds=${ROUNDS}, sleep=${SLEEP_SEC}s)"
echo "[traffic_gen] Archetypes:   /catalog/config, /catalog/rates, /catalog/products/{1..50}, /catalog/featured (4 users), /users/me (4 users), /live/ticker, /auth/session"
echo "[traffic_gen] Tip: run '$(basename "$0") --flip-rates' after promoting /catalog/rates to Live to trigger Canary Drift!"
echo "[traffic_gen] Press Ctrl+C to stop."

for ((w = 1; w <= CONCURRENCY; w++)); do
  worker_loop "$w" &
  PIDS+=("$!")
done

if (( ROUNDS > 0 )); then
  wait "${PIDS[@]}"
  echo "[traffic_gen] Completed ${ROUNDS} rounds across ${CONCURRENCY} workers."
else
  # Periodic heartbeat while workers run continuously.
  start_ts=$(date +%s)
  while true; do
    sleep 15
    elapsed=$(( $(date +%s) - start_ts ))
    sample_hdr=$(curl -sSI --max-time 3 "${PROXY_URL}/catalog/rates" 2>/dev/null | tr -d '\r' | grep -i '^X-CaaS-Cache:' || echo "X-CaaS-Cache: (none)")
    echo "[traffic_gen] Running ${elapsed}s | /catalog/rates probe -> ${sample_hdr}"
  done
fi
