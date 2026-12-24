#!/usr/bin/env bash
# Reproducible resource benchmarks for Spaces.
# Measures what the current tree can actually exercise (build, startup, idle
# RSS/CPU, static delivery, DB size, Go benchmarks if defined) and prints an
# explicit NOT MEASURED placeholder for scenarios that still need an
# authenticated fixture or Go benchmark functions. No numbers are invented.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT_FILE=""
usage() {
  cat <<'EOF'
Usage: bench.sh [--out REPORT.md]

Environment:
  GO                    path to go binary (default: go on PATH, else SDK fallback)
  SPACES_BENCH_TOKEN    optional MCP/API bearer token to measure /api/v1/projects
  SPACES_BENCH_IMAGE    optional image tag for production image size (default: spaces:test)
EOF
}
while [ "$#" -gt 0 ]; do
  case "$1" in
    --out) OUT_FILE="${2:?}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

GO="${GO:-}"
if [ -z "$GO" ]; then
  if command -v go >/dev/null 2>&1; then GO="$(command -v go)"
  elif [ -x /home/dev/.local/go-sdk/go/bin/go ]; then GO=/home/dev/.local/go-sdk/go/bin/go
  else echo "bench: go not found (set GO=...)" >&2; exit 1
  fi
fi
for cmd in curl awk sed stat du grep mktemp; do
  command -v "$cmd" >/dev/null 2>&1 || { echo "bench: missing $cmd" >&2; exit 1; }
done

if [ -d /tmp/opencode ] && [ -w /tmp/opencode ]; then
  TMP_BASE=/tmp/opencode
else
  TMP_BASE="${TMPDIR:-/tmp}"
fi
WORK="$(mktemp -d "$TMP_BASE/spaces-bench.XXXXXX")"
if [ -n "${SPACES_BENCH_PORT:-}" ]; then
  PORT="$SPACES_BENCH_PORT"
else
  PORT="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()' 2>/dev/null || echo $((20000 + RANDOM % 20000)))"
fi
cleanup() {
  if [ -n "${SERVER_PID:-}" ]; then
    kill -TERM "$SERVER_PID" 2>/dev/null || true
    wait "$SERVER_PID" 2>/dev/null || true
  fi
  rm -rf -- "$WORK"
}
trap cleanup EXIT

ENV_INFO="$(uname -sm), $(nproc) CPUs, MemAvailable=$(awk '/^MemAvailable:/ {print $2" kB"}' /proc/meminfo), go=$("$GO" version | awk '{print $3}'), commit=$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || echo unknown)"
TIMESTAMP="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
NOT_MEASURED="NOT MEASURED (no benchmark/fixture yet)"

rows=()
add() { rows+=("| $1 | $2 | $3 |"); }
note() { echo "bench: $*" >&2; }

# --- 1. Build artifacts, cache and temporary RAM ----------------------------
note "building static binary..."
build_start="$(date +%s%3N)"
(cd "$ROOT" && CGO_ENABLED=0 "$GO" build -trimpath -ldflags="-s -w" -o "$WORK/spaces" ./cmd/spaces)
build_ms=$(( $(date +%s%3N) - build_start ))
binary_bytes="$(stat -c %s "$WORK/spaces")"
cache_dir="$("$GO" env GOCACHE)"
cache_bytes="$(du -sk "$cache_dir" 2>/dev/null | awk '{print $1 * 1024}' || echo 0)"
if command -v /usr/bin/time >/dev/null 2>&1; then
  /usr/bin/time -v -o "$WORK/build-time.txt" env -C "$ROOT" \
    GOCACHE="$WORK/gocache" CGO_ENABLED=0 "$GO" build -o /dev/null ./cmd/spaces 2>/dev/null || true
  build_rss="$(awk -F: '/Maximum resident set size/ {gsub(/[^0-9]/, "", $2); print $2" kB"}' "$WORK/build-time.txt")"
  [ -n "$build_rss" ] || build_rss="$NOT_MEASURED"
else
  build_rss="NOT MEASURED (/usr/bin/time -v unavailable; use /proc VmHWM for the server)"
fi
add "Build (static binary)" "${build_ms} ms, ${binary_bytes} bytes (CGO_ENABLED=0)" "$ENV_INFO"
add "Build temporary RAM" "$build_rss" "$ENV_INFO"
add "Build artifacts/cache" "binary=${binary_bytes} B, GOCACHE=${cache_bytes} B" "$ENV_INFO"

if command -v docker >/dev/null 2>&1; then
  image="${SPACES_BENCH_IMAGE:-spaces:test}"
  image_bytes="$(docker image inspect "$image" --format '{{.Size}}' 2>/dev/null || true)"
  if [ -n "$image_bytes" ]; then
    add "Production image size" "${image} = ${image_bytes} bytes" "$ENV_INFO"
  else
    add "Production image size" "${NOT_MEASURED} (build $image first)" "$ENV_INFO"
  fi
else
  add "Production image size" "${NOT_MEASURED} (docker unavailable)" "$ENV_INFO"
fi

# --- 2. Live server: startup, idle RSS/CPU, static delivery, DB size --------
note "starting server on 127.0.0.1:${PORT}..."
SPACES_ADDR="127.0.0.1:${PORT}" \
SPACES_DATA_DIR="$WORK/data" \
SPACES_DEV="true" \
  "$WORK/spaces" > "$WORK/server.log" 2>&1 &
SERVER_PID=$!

start_ms="$(date +%s%3N)"
ready="false"
for _ in $(seq 1 100); do
  if curl -fsS "http://127.0.0.1:${PORT}/readyz" >/dev/null 2>&1; then
    ready="true"; break
  fi
  sleep 0.1
done
startup_ms=$(( $(date +%s%3N) - start_ms ))
[ "$ready" = "true" ] || { echo "bench: server did not become ready on ${PORT}" >&2; cat "$WORK/server.log"; exit 1; }
kill -0 "$SERVER_PID" 2>/dev/null || { echo "bench: server exited during measurement" >&2; cat "$WORK/server.log"; exit 1; }

read_proc_stat() {
  awk '{print $14 + $15}' "/proc/$1/stat"
}
proc_field() {
  awk -v k="$2:" '$1 == k {print $2}' "/proc/$1/status" 2>/dev/null || true
}
rss_now="$(proc_field "$SERVER_PID" VmRSS)"
hwm="$(proc_field "$SERVER_PID" VmHWM)"
add "Startup time (/readyz)" "${startup_ms} ms" "$ENV_INFO"
add "Idle RSS / peak VmHWM" "${rss_now:-?} / ${hwm:-?}" "$ENV_INFO"

clk="$(getconf CLK_TCK 2>/dev/null || echo 100)"
cpu1="$(read_proc_stat "$SERVER_PID")"
sleep 5
cpu2="$(read_proc_stat "$SERVER_PID")"
idle_cpu="$(awk -v d="$((cpu2 - cpu1))" -v c="$clk" 'BEGIN {printf "%.3f %%", 100 * d / (c * 5)}')"
add "Idle CPU (5 s window)" "$idle_cpu" "$ENV_INFO"

# Static delivery: embedded UI + health endpoints on the management Host.
static_line="$(curl -sS -o /dev/null -w '%{http_code} %{time_total}s %{size_download}B' -H 'Host: spaces.all-the.rest' "http://127.0.0.1:${PORT}/")"
health_line="$(curl -sS -o /dev/null -w '%{http_code} %{time_total}s %{size_download}B' -H 'Host: spaces.all-the.rest' "http://127.0.0.1:${PORT}/healthz")"
ready_line="$(curl -sS -o /dev/null -w '%{http_code} %{time_total}s %{size_download}B' -H 'Host: spaces.all-the.rest' "http://127.0.0.1:${PORT}/readyz")"
add "Static delivery (embedded UI /)" "$static_line" "$ENV_INFO"
add "Health endpoints" "healthz: $health_line; readyz: $ready_line" "$ENV_INFO"

db_bytes="$(stat -c %s "$WORK/data/spaces.db" 2>/dev/null || echo 0)"
wal_bytes="$(stat -c %s "$WORK/data/spaces.db-wal" 2>/dev/null || echo 0)"
shm_bytes="$(stat -c %s "$WORK/data/spaces.db-shm" 2>/dev/null || echo 0)"
add "DB size after startup" "spaces.db=${db_bytes} B, wal=${wal_bytes} B, shm=${shm_bytes} B" "$ENV_INFO"

# Project listing via HTTP (requires an existing API/MCP key).
if [ -n "${SPACES_BENCH_TOKEN:-}" ]; then
  list_line="$(curl -sS -o /dev/null -w '%{http_code} %{time_total}s %{size_download}B' \
    -H 'Host: spaces.all-the.rest' -H "Authorization: Bearer ${SPACES_BENCH_TOKEN}" \
    "http://127.0.0.1:${PORT}/api/v1/projects")"
  add "Project listing (HTTP)" "$list_line" "$ENV_INFO"
else
  add "Project listing (HTTP)" "NOT MEASURED (set SPACES_BENCH_TOKEN for a live fixture)" "$ENV_INFO"
fi

kill -TERM "$SERVER_PID" 2>/dev/null || true
wait "$SERVER_PID" 2>/dev/null || true
SERVER_PID=""

# --- 3. Go benchmarks (streaming, snapshots, dedup, concurrency) ------------
note "running go test -bench..."
bench_out="$WORK/go-bench.txt"
(cd "$ROOT" && "$GO" test -bench=. -benchmem -run='^$' ./...) > "$bench_out" 2>&1 || true

bench_match() {
  # Print the first matching Benchmark line (ns/op and B/op), if any.
  grep -E "^Benchmark${1}[[:space:]]" "$bench_out" | head -n1 || true
}
for spec in \
  "LargeTransfer|large|transfer|upload|Put|blob" \
  "ConcurrentDownloads|concurrent|parallel|download" \
  "Snapshots|snapshot" \
  "Dedup|dedup" \
  "ProjectListing|project|list"; do
  name="${spec%%|*}"
  pattern="${spec#*|}"
  line="$(grep -Ei "^Benchmark.*(${pattern})" "$bench_out" | head -n1 || true)"
  if [ -n "$line" ]; then
    add "Go benchmark: $name" "$line" "$ENV_INFO"
  else
    add "Go benchmark: $name" "$NOT_MEASURED (no matching Go benchmark)" "$ENV_INFO"
  fi
done

REPORT="$(cat <<EOF
# Spaces Benchmark Results (generated by \`scripts/bench.sh\`)

- Timestamp: ${TIMESTAMP}
- Environment: ${ENV_INFO}
- Workdir: ${WORK} (removed on exit)

| Scenario | Measurement | Environment |
|---|---|---|
$(printf '%s\n' "${rows[@]}")
EOF
)"

echo "$REPORT"
if [ -n "$OUT_FILE" ]; then
  printf '%s\n' "$REPORT" > "$OUT_FILE"
  echo "bench: report written to $OUT_FILE" >&2
fi
