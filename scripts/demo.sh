#!/usr/bin/env bash
# End-to-end demo against the ALREADY-INGESTED archived window (2023-08 Pacific-NW smoke). Zero live dependencies, zero cost:
#   - Postgres (project-local) with the stored observations + forecasts
#   - bin/api, with the AI briefing pointed at a LOCAL deterministic stand-in (bin/demollm), never the paid RunPod endpoint
#   - baked smoke-raster + wind assets (data/demo_assets, from data/hrrr_crop), served by the API
#   - the built frontend, served by `vite preview` (it proxies /api and injects the tenant key from frontend/.env.local)
# The only network the browser touches is the OpenFreeMap basemap tiles (the map still works without them, on a blank background).
#
#   scripts/demo.sh            start everything, print the URL, Ctrl-C stops it all
#   scripts/demo.sh capture    same, then run the Playwright capture into outputs/demo/ and exit
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"; cd "$ROOT"
source scripts/localpg.sh   # the demo ALWAYS uses the local Postgres (archived window), whatever .env points at
MODE="${1:-run}"; RUN="$ROOT/data/demo"; mkdir -p "$RUN"
API=127.0.0.1:8090; LLM=127.0.0.1:8099; WEB=4173
pids=()
cleanup() { for p in "${pids[@]:-}"; do kill "$p" 2>/dev/null || true; done; }
trap cleanup EXIT INT TERM
busy() { lsof -nP -iTCP:"$1" -sTCP:LISTEN >/dev/null 2>&1; }
for p in 8090 8099 "$WEB"; do busy "$p" && { echo "port $p is already in use; stop the other process first" >&2; exit 1; }; done

echo "== Postgres"
scripts/pg.sh status >/dev/null 2>&1 || scripts/pg.sh start >/dev/null
echo "== build (Go binaries, frontend)"
go build -o bin/ingest ./cmd/ingest && go build -o bin/api ./cmd/api && go build -o bin/demollm ./cmd/demollm
bin/ingest migrate >/dev/null
( cd frontend && { [ -d node_modules ] || npm install --ignore-scripts --no-audit --no-fund >/dev/null; } && npm run build --silent >/dev/null )

echo "== demo raster/wind assets"
# Baked once from the Phase 0 .npz archive copies (not the rolling Zarr cache) and reused; re-baked only if missing or incomplete.
if .venv/bin/python - <<'PY' 2>/dev/null
import json, sys
m = json.load(open("data/demo_assets/manifest.json"))
ok = m.get("complete") and m.get("frame_count") == 169 and all(__import__("os").path.exists("data/demo_assets/" + f[k]) for f in m["frames"] for k in ("smoke", "wind"))
sys.exit(0 if ok else 1)
PY
then echo "   present (169 frames), skipping bake"
else echo "   baking (about 10 s)"; .venv/bin/python worker/hrrr_worker.py bake-demo-raster 2>&1 | tail -2; fi

echo "== data check"
n=$(scripts/pg.sh psql -d plume -tAc "select count(*) from forecasts" | tr -d '[:space:]')
[ "${n:-0}" -gt 0 ] || { echo "no stored forecasts: run bin/forecast run --tenant default first (see README)"; exit 1; }

# tenant key for the dashboard: reuse frontend/.env.local, else create one (written there, never printed)
if ! grep -q '^PLUME_API_KEY=plk_' frontend/.env.local 2>/dev/null; then
  key="$(bin/api keys create --tenant default --name dashboard 2>/dev/null | grep -o 'plk_[A-Za-z0-9_-]*' | head -1)"
  [ -n "$key" ] || { echo "could not create an API key"; exit 1; }
  ( umask 077; printf 'PLUME_API_KEY=%s\nPLUME_API_URL=http://%s\n' "$key" "$API" > frontend/.env.local )
fi

echo "== services"
bin/demollm --addr "$LLM" >"$RUN/demollm.log" 2>&1 & pids+=($!)
PLUME_LLM_BASE_URL="http://$LLM/v1" bin/api serve --addr "$API" >"$RUN/api.log" 2>&1 & pids+=($!)
( cd frontend && exec npx vite preview --host 127.0.0.1 --port "$WEB" --strictPort ) >"$RUN/web.log" 2>&1 & pids+=($!)
for i in $(seq 1 40); do
  curl -fs "http://$API/healthz" >/dev/null 2>&1 && curl -fs "http://127.0.0.1:$WEB/api/v1/sites" >/dev/null 2>&1 && break
  sleep 0.5
done
curl -fs "http://127.0.0.1:$WEB/api/v1/briefing/status" | grep -q '"demo":true' || { echo "services did not come up; see $RUN/*.log"; exit 1; }

echo
echo "  Dashboard:  http://127.0.0.1:$WEB/        (archived 2023-08-29 forecast, labelled as such in the UI)"
echo "  Try:        click a site, drag the time scrubber, ask  \"Brief me on tomorrow's sites\""
echo "  Briefing:   LOCAL stand-in model (bin/demollm); the RunPod endpoint is not contacted. Logs: $RUN/"
if [ "$MODE" = capture ]; then
  ( cd frontend && node scripts/capture.mjs "http://127.0.0.1:$WEB" )
  exit 0
fi
echo "  Ctrl-C to stop."
wait
