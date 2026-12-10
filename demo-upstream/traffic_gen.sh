#!/usr/bin/env bash
set -euo pipefail

# CaaS Demo Traffic Generator
# Generates realistic concurrent traffic through caas-proxy across all 6 archetypes
# plus /auth/session so CaaS discovers endpoints, verifies shared_behind_auth vs
# personalized_private, validates Shadow accuracy, serves Live hits, and detects
# Canary Drift after /admin/flip-rates.

PROXY_URL="${PROXY_URL:-http://localhost:8080}"
UPSTREAM_ADMIN_URL="${UPSTREAM_ADMIN_URL:-http://localhost:3000}"
CONCURRENCY="${CONCURRENCY:-10}"
ROUNDS="${ROUNDS:-0}"         # 0 = run continuously until Ctrl+C
SLEEP_SEC="${SLEEP_SEC:-0.15}"
USE_CASES="${USE_CASES:-all}"

ALL_USE_CASES=(config dated rates products featured featured-post search users ticker session)

FEATURED_CATEGORIES=(compute storage networking)
FEATURED_REGIONS=(us-east eu-central)
FEATURED_LIMITS=(3 4)
SEARCH_LANGS=(en tr)
SEARCH_CURRENCIES=(USD EUR)

TOKENS=(
  "Bearer user-alice"
  "Bearer user-bob"
  "Bearer user-charlie"
  "Bearer user-dave"
)

list_use_cases() {
  cat <<EOF
Available use cases:
  config         GET  /catalog/config          Static slow config (~120ms, public)
  dated          GET  /catalog/dated           30s static payload + per-second Date header (~90ms, public)
  rates          GET  /catalog/rates           45s stable rates / Canary Drift target (~150ms, public)
  products       GET  /catalog/products/{id}   Parameterized catalog 1..50 (~140ms, public)
  featured       GET  /catalog/featured        Shared behind Auth across 4 users (~130ms, auth)
  featured-post  POST /catalog/featured/query  Shared behind Auth with JSON body; only category/region/limit affect output (~130ms, auth)
  search         POST /catalog/search          Public POST search with JSON body + Accept-Language & X-Currency Vary headers (~135ms, public)
  users          GET  /users/me                Personalized private per user (~80ms, auth)
  ticker         GET  /live/ticker             Volatile every request (~40ms, public)
  session        GET  /auth/session            Safety bypass: Set-Cookie + private, no-store (~25ms)
  all            All of the above (default weighted rotation)
EOF
}

usage() {
  cat <<EOF
Usage: $(basename "$0") [options]

Environment variables (or flags):
  PROXY_URL           Target caas-proxy URL (default: http://localhost:8080)
  UPSTREAM_ADMIN_URL  demo-upstream admin URL (default: http://localhost:3000)
  CONCURRENCY         Number of concurrent worker loops (default: 4)
  ROUNDS              Iterations per worker; 0 = infinite (default: 0)
  SLEEP_SEC           Delay between requests per worker in seconds (default: 0.15)
  USE_CASES           Comma-separated use cases to run, or 'all' (default: all)

Options:
  --proxy URL         Override PROXY_URL
  --concurrency N     Override CONCURRENCY
  --rounds N          Override ROUNDS
  --sleep SEC         Override SLEEP_SEC
  --only LIST         Comma-separated use cases to run (repeatable; alias: --use-cases)
  --use-cases LIST    Alias for --only
  --list              List available use cases and exit
  --flip-rates        Trigger POST \$UPSTREAM_ADMIN_URL/admin/flip-rates and exit
  --status            Query GET \$UPSTREAM_ADMIN_URL/admin/status and exit
  -h, --help          Show this help message

Examples:
  $(basename "$0") --only rates
  $(basename "$0") --only config,products,featured --rounds 50
  USE_CASES=users,ticker make traffic
EOF
}

CLI_USE_CASES=""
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
    --only|--use-cases)
      if [[ -n "$CLI_USE_CASES" ]]; then
        CLI_USE_CASES="${CLI_USE_CASES},$2"
      else
        CLI_USE_CASES="$2"
      fi
      shift 2
      ;;
    --list)
      list_use_cases
      exit 0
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

if [[ -n "$CLI_USE_CASES" ]]; then
  USE_CASES="$CLI_USE_CASES"
fi

SELECTED_CASES=()
SCHEDULE=()
HAS_RATES=0

add_selected_case() {
  local name="$1"
  local existing
  for existing in "${SELECTED_CASES[@]:-}"; do
    if [[ "$existing" == "$name" ]]; then
      return 0
    fi
  done
  SELECTED_CASES+=("$name")
  case "$name" in
    rates)
      HAS_RATES=1
      SCHEDULE+=("rates" "rates")
      ;;
    products)
      SCHEDULE+=("products" "products")
      ;;
    featured)
      SCHEDULE+=("featured" "featured")
      ;;
    featured-post)
      SCHEDULE+=("featured-post" "featured-post")
      ;;
    search)
      SCHEDULE+=("search" "search")
      ;;
    config|dated|users|ticker|session)
      SCHEDULE+=("$name")
      ;;
  esac
}

parse_use_cases() {
  local raw="$1"
  local IFS=','
  local token cleaned
  for token in $raw; do
    cleaned="$(printf '%s' "$token" | tr '[:upper:]' '[:lower:]' | tr -d '[:space:]')"
    [[ -z "$cleaned" ]] && continue
    case "$cleaned" in
      all)
        for uc in "${ALL_USE_CASES[@]}"; do
          add_selected_case "$uc"
        done
        ;;
      config|dated|rates|products|featured|featured-post|search|users|ticker|session)
        add_selected_case "$cleaned"
        ;;
      *)
        echo "Unknown use case: '$token'" >&2
        echo "" >&2
        list_use_cases >&2
        exit 1
        ;;
    esac
  done

  if [[ "${#SCHEDULE[@]}" -eq 0 ]]; then
    echo "No valid use cases selected." >&2
    list_use_cases >&2
    exit 1
  fi
}

parse_use_cases "$USE_CASES"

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

hit_post_json() {
  local path="$1"
  local body="$2"
  local auth="${3:-}"
  if [[ -n "$auth" ]]; then
    curl -sS -o /dev/null --max-time 5 -X POST \
      -H "Content-Type: application/json" \
      -H "Authorization: ${auth}" \
      -d "${body}" \
      "${PROXY_URL}${path}" || true
  else
    curl -sS -o /dev/null --max-time 5 -X POST \
      -H "Content-Type: application/json" \
      -d "${body}" \
      "${PROXY_URL}${path}" || true
  fi
}

worker_loop() {
  local worker_id="$1"
  local iter=0
  local token_count="${#TOKENS[@]}"
  local schedule_len="${#SCHEDULE[@]}"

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

    local slot_idx=$(( (iter + worker_id) % schedule_len ))
    local use_case="${SCHEDULE[$slot_idx]}"

    case "$use_case" in
      rates)
        # Archetype 2: 45s stable rates (higher frequency for Shadow & Live Canary demo)
        hit "/catalog/rates"
        ;;
      config)
        # Archetype 1: Static slow config
        hit "/catalog/config"
        ;;
      dated)
        # Archetype 1b: 30s static payload with per-second Date response header
        hit "/catalog/dated"
        ;;
      products)
        # Archetype 3: Parameterized products 1..50
        hit "/catalog/products/${prod_id}"
        ;;
      featured)
        # Archetype 4: Shared behind Auth (same payload across all 4 users)
        hit "/catalog/featured" "${auth}"
        ;;
      featured-post)
        # Archetype 4b: Shared behind Auth via POST JSON (only category/region/limit affect response;
        # request_id, client_timestamp, trace_note vary per request and do not affect outcome)
        local cat="${FEATURED_CATEGORIES[$(( (iter + worker_id) % ${#FEATURED_CATEGORIES[@]} ))]}"
        local reg="${FEATURED_REGIONS[$(( iter % ${#FEATURED_REGIONS[@]} ))]}"
        local lim="${FEATURED_LIMITS[$(( (iter / 2) % ${#FEATURED_LIMITS[@]} ))]}"
        local req_id="req-$(date +%s)-${worker_id}-${iter}-${RANDOM}"
        local ts_now
        ts_now="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
        local payload
        if (( iter % 2 == 0 )); then
          payload="{\"category\":\"${cat}\",\"region\":\"${reg}\",\"limit\":${lim},\"request_id\":\"${req_id}\",\"client_timestamp\":\"${ts_now}\",\"trace_note\":\"w${worker_id}-i${iter}\"}"
        else
          # Alternate key ordering to exercise canonical JSON body hashing.
          payload="{\"limit\":${lim},\"trace_note\":\"w${worker_id}-i${iter}\",\"region\":\"${reg}\",\"request_id\":\"${req_id}\",\"category\":\"${cat}\",\"client_timestamp\":\"${ts_now}\"}"
        fi
        hit_post_json "/catalog/featured/query" "${payload}" "${auth}"
        ;;
      search)
        # Archetype 4c: Public POST search with canonical JSON body + Accept-Language & X-Currency Vary headers
        local s_cat="${FEATURED_CATEGORIES[$(( (iter + worker_id) % ${#FEATURED_CATEGORIES[@]} ))]}"
        local s_lim="${FEATURED_LIMITS[$(( iter % ${#FEATURED_LIMITS[@]} ))]}"
        local s_lang="${SEARCH_LANGS[$(( (iter + worker_id) % ${#SEARCH_LANGS[@]} ))]}"
        local s_cur="${SEARCH_CURRENCIES[$(( (iter / 2) % ${#SEARCH_CURRENCIES[@]} ))]}"
        local s_payload
        if (( iter % 2 == 0 )); then
          s_payload="{\"category\":\"${s_cat}\",\"limit\":${s_lim}}"
        else
          s_payload="{\"limit\":${s_lim},\"category\":\"${s_cat}\"}"
        fi
        curl -sS -o /dev/null --max-time 5 -X POST \
          -H "Content-Type: application/json" \
          -H "Accept-Language: ${s_lang}" \
          -H "X-Currency: ${s_cur}" \
          -H "X-Request-Id: search-${worker_id}-${iter}-${RANDOM}" \
          -d "${s_payload}" \
          "${PROXY_URL}/catalog/search" || true
        ;;
      users)
        # Archetype 5: Personalized Private (different payload per user -> blocked)
        hit "/users/me" "${auth}"
        ;;
      ticker)
        # Archetype 6: Volatile every request -> blocked
        hit "/live/ticker"
        ;;
      session)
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

SELECTED_LABEL="$(IFS=,; echo "${SELECTED_CASES[*]}")"
echo "[traffic_gen] Target proxy: ${PROXY_URL}"
echo "[traffic_gen] Concurrency:  ${CONCURRENCY} workers (rounds=${ROUNDS}, sleep=${SLEEP_SEC}s)"
echo "[traffic_gen] Use cases:    ${SELECTED_LABEL}"
if (( HAS_RATES == 1 )); then
  echo "[traffic_gen] Tip: run '$(basename "$0") --flip-rates' after promoting /catalog/rates to Live to trigger Canary Drift!"
fi
echo "[traffic_gen] Press Ctrl+C to stop."

for ((w = 1; w <= CONCURRENCY; w++)); do
  worker_loop "$w" &
  PIDS+=("$!")
done

if (( ROUNDS > 0 )); then
  wait "${PIDS[@]}"
  echo "[traffic_gen] Completed ${ROUNDS} rounds across ${CONCURRENCY} workers (${SELECTED_LABEL})."
else
  # Periodic heartbeat while workers run continuously.
  start_ts=$(date +%s)
  while true; do
    sleep 15
    elapsed=$(( $(date +%s) - start_ts ))
    if (( HAS_RATES == 1 )); then
      sample_hdr=$(curl -sSI --max-time 3 "${PROXY_URL}/catalog/rates" 2>/dev/null | tr -d '\r' | grep -i '^X-CaaS-Cache:' || echo "X-CaaS-Cache: (none)")
      echo "[traffic_gen] Running ${elapsed}s | /catalog/rates probe -> ${sample_hdr}"
    else
      echo "[traffic_gen] Running ${elapsed}s | active use cases: ${SELECTED_LABEL}"
    fi
  done
fi
