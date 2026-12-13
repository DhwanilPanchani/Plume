# Plume — decision-grade wildfire-smoke forecasting

Calibrated exceedance probabilities of PM2.5 thresholds for specific sites.
Root: /Users/dhwanilpanchani/Documents/My-Projects/Plume. Mac M2 (arm64), 16GB.

## Stack (decided)
- Go: ingest orchestration, API, alert engine
- Python: GRIB decoding, features, ML
- Postgres + PostGIS: storage. Row-level security per tenant from the first schema (Phase 1); every tenant table gets RLS policies in its initial migration
- Raster storage: local Zarr/COG files on disk with rolling retention. NO object storage (S3/GCS/etc.) or any cloud service
- TypeScript + MapLibre/WebGL: frontend
- A2UI briefing: LLM only selects/arranges UI components by ID, never outputs or computes numbers

## Ground rules
a. Zero cloud spend EXCEPT one sanctioned paid component: RunPod Serverless (min-workers=0), ONLY for the A2UI briefing, bounded by the user's existing credit balance and the in-app spend guard. Everything else: no paid APIs/cloud. Network only to NOAA/NASA/EPA/OpenAQ (+RunPod endpoint, OpenFreeMap tiles, npm).
b. Secrets only in .env / frontend/.env.local (local-dev only, gitignored, never committed). Never print or log them. Check keys by name only.
c. Installs: isolated env inside the project (.venv), pinned versions, official sources only
   (Homebrew/conda-forge/PyPI), verify package names, no sudo, no curl|bash. Nothing outside
   the project dir without asking the user.
d. Memory: stay under ~12GB RSS. Lazy/chunked loading (xarray + dask).
e. Ask the user only when truly blocked; otherwise decide and record assumptions.
f. No live 24/7 collectors; use archive backfill.
g. End each phase with a SUMMARY block.
h. Do NOT git commit. The user commits manually.

## Layout
spike/ (Phase 0 code, NOTES.md decisions, REPORT.md results); data/, outputs/, .venv/ (all gitignored)
Live: https://plume-wildfire.vercel.app (Vercel) -> Render API -> Neon. GitHub Actions `live-refresh` runs 4x/day (01:30/07:30/13:30/19:30 UTC); run history in the repo's Actions tab. The public site shows the archived `demo` tenant (pre-recorded briefing), not live forecasts.

## Phase 0 (feasibility spike)
Did a quantile model (HRRR-Smoke + recent sensors) beat raw HRRR and persistence on held-out sites/times? CA+OR+WA, ~50 EPA monitors, leads 1/3/6/12h, 2GB cap, GO criteria predeclared in spike/NOTES.md.

## Phase 0 findings (details: spike/REPORT.md)
- Frozen log-ratio LightGBM (lags + HRRR-Smoke) beat persistence out-of-time (2021-08 -> 2022-09), 9-29% pinball gain at 1-12h, 80% coverage ~75-77%; HRRR adds 6-19% over lag-only at 3-12h, none at 1h. Onset alerts are weak (do not claim).
- HRRR MASSDEN archive units changed between 2021-12-15 (ug/m3) and 2022-01-15 (true kg/m3): normalise per file (x1e9 if field max < 0.01).
- Phase 0c (2023-08, frozen pipeline untouched): PASS on all three criteria again (beats persistence 13-31%, HRRR adds 15-22% over lag-only at 6-12h); unit fix fired 224/224 as expected.

## Phase 1 (done): ingestion + storage -- see README.md
- bin/ingest (Go) + worker/ (Python) -> Postgres 18/PostGIS in envs/pg (scripts/pg.sh start; 127.0.0.1:54329). Zarr cache data/zarr/hrrr, 30-day rolling.
- Unit fix is per-file by magnitude + per-batch sentinel (field-max AND a pool of reliable clean reference sites; flaky/stuck sensors skipped) that quarantines, never silently writes. Download budget: default 2GB/invocation (HRRR+obs).
- Tests: scripts/test.sh (= go test ./..., ALWAYS against local Postgres via .env.localpg, never whatever .env points at); pytest worker/tests ; PYTHONPATH=model pytest model/tests

## Phase 2 (done): model + service -- see README.md
- model/plume_model (LightGBM log-ratio quantile + CQR per lead), bin/forecast (train/serve/predict/backtest) -> forecasts, backtest_runs (RLS). Models in data/models, CURRENT=v1.
- CQR lifted 80% coverage 76-79% -> 80-81% on held-out 2023-08; one window only. Backtest matches Phase 0c (pinball within ~2%). Onset still weak.

## Phase 3 (done): API + alerts -- see README.md
- bin/api (REST, per-tenant hashed API keys, RLS via store.WithTenant), bin/forecast run -> internal/alerts (dedup/re-arm, signed webhook, 3 attempts w/ exp. backoff, alerts table, append-only audit_log). Migration 0003. `bin/api redeliver --tenant T --alert N` retries failed webhooks.
## Phase 4 (done): dashboard in frontend/ (Vite+React+MapLibre+deck.gl), see README.md
- Dev: API key only in frontend/.env.local, injected by Vite proxy, never in bundle. Hosted: VITE_API_BASE_URL + VITE_DEMO_API_KEY at build time = DEMO tenant key only (public in bundle; build guard enforces). Tests: cd frontend && npm test.

## Phase 5 (done): A2UI briefing + spend guard + demo -- see README.md
- internal/llm: RunPod client, Postgres-enforced caps (PLUME_LLM_MAX_CALLS_PER_DAY etc., kill switch PLUME_LLM_DISABLED=1), llm_calls cost audit (migration 0004). LLM output = component IDs only, strictly validated (Go + browser) else default dashboard.
- scripts/demo.sh runs everything offline against the archive (local stand-in LLM, no spend). Archived smoke+wind radar is built (data/demo_assets, /v1/raster).

## Conventions
- Thresholds (PM2.5 µg/m³) configurable; verify against current EPA AQI breakpoints.
- Keep code small and readable. Record assumptions in NOTES.md.
