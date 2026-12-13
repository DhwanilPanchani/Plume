<div align="center">

# Plume

**Will the smoke at *this* monitor cross the line in the next few hours?**<br/>
Calibrated exceedance probabilities for wildfire PM2.5, per site, for the next 1, 3, 6 and 12 hours.

<img src="docs/plume-demo.gif" alt="The Plume dashboard: the smoke and wind radar plays over archived HRRR-Smoke output from August 2023, then the map flies to the highest-risk site and shows its forecast fan" width="760"/>

<sub>Radar playing over **archived** HRRR-Smoke output (Aug 2023, not a forecast), then the forecast fan for the highest-risk site.</sub>

[![Live demo](https://img.shields.io/badge/live%20demo-plume--wildfire.vercel.app-2ea44f?style=for-the-badge)](https://plume-wildfire.vercel.app)
[![live-refresh runs](https://img.shields.io/badge/Actions-live--refresh%20run%20history-24292f?style=for-the-badge&logo=githubactions&logoColor=white)](https://github.com/DhwanilPanchani/Plume/actions/workflows/live-refresh.yml)

![Go](https://img.shields.io/badge/Go-API%20%C2%B7%20ingest%20%C2%B7%20alerts-00ADD8?logo=go&logoColor=white)
![Python](https://img.shields.io/badge/Python-GRIB%20%C2%B7%20features%20%C2%B7%20ML-3776AB?logo=python&logoColor=white)
![TypeScript](https://img.shields.io/badge/TypeScript-React%20%C2%B7%20MapLibre%20%C2%B7%20deck.gl-3178C6?logo=typescript&logoColor=white)
![PostgreSQL](https://img.shields.io/badge/PostgreSQL%2018-PostGIS%20%C2%B7%20row--level%20security-4169E1?logo=postgresql&logoColor=white)
![LightGBM](https://img.shields.io/badge/LightGBM-quantiles%20%2B%20conformal-9ACD32)
[![live-refresh status](https://github.com/DhwanilPanchani/Plume/actions/workflows/live-refresh.yml/badge.svg)](https://github.com/DhwanilPanchani/Plume/actions/workflows/live-refresh.yml)

</div>

For a specific site (a monitor next to a school, a plant, a trailhead), Plume answers: *what is the probability that PM2.5 exceeds 35.5 or 55.5 µg/m³ in the next 1, 3, 6 or 12 hours?* It hands that to a facility manager as a map dashboard and as signed-webhook alerts. Region: CA / OR / WA.

> **Read this first.** Plume is a portfolio / feasibility system, not a certified warning service. Every skill number below is measured on archived data, and the public demo shows an **archived** forecast set (issued 2023-08-29 12:00 UTC) with a **pre-recorded** briefing example. The honest limits are [spelled out below](#what-the-model-does-and-does-not-do) and they are part of the project, not fine print.

**It runs on a schedule.** A GitHub Actions workflow (`live-refresh`) is configured to run four times a day, about 90 minutes after each HRRR cycle (01:30, 07:30, 13:30, 19:30 UTC): apply migrations, catch up ingestion, forecast every active site, evaluate alert rules. [The run history is public](https://github.com/DhwanilPanchani/Plume/actions/workflows/live-refresh.yml). The public demo UI reads a separate, frozen `demo` tenant; the scheduled job refreshes the live `default` tenant on the same database.

## Contents

[How it fits together](#how-it-fits-together) · [What the model does and does not do](#what-the-model-does-and-does-not-do) · [Two bugs worth telling](#two-bugs-worth-telling) · [How it was evaluated](#how-it-was-evaluated) · [The briefing, and the one paid component](#the-briefing-and-the-one-paid-component) · [Run it](#run-it) · [Reference](#reference-the-deep-dives)

## How it fits together

Observations and smoke-model output come in, a sentinel decides whether the batch is believable, Postgres stores everything under row-level security, and one model turns it into probabilities. Go owns the plumbing, Python owns GRIB and ML.

```mermaid
flowchart LR
    subgraph SRC["Public data"]
        AN["AirNow / OpenAQ<br/>PM2.5 monitors"]
        HR["NOAA HRRR-Smoke<br/>archive, byte-range GRIB"]
    end
    subgraph ING["Ingest"]
        GO["bin/ingest, Go"]
        PY["worker, Python<br/>GRIB decode + unit fix"]
        SE{"Unit sentinel"}
        QU["Quarantined<br/>nothing written"]
    end
    DB[("Postgres 18 + PostGIS<br/>row-level security")]
    FC["bin/forecast<br/>LightGBM quantiles + CQR"]
    AL["Alert engine<br/>dedup and re-arm"]
    WH["Signed webhook<br/>3 attempts, backoff"]
    API["bin/api, Go<br/>per-tenant keys"]
    UI["Dashboard<br/>React, MapLibre, deck.gl"]

    AN --> GO
    HR --> GO
    GO --> PY
    PY --> GO
    GO --> SE
    SE -->|plausible| DB
    SE -->|implausible| QU
    DB --> FC
    FC -->|forecasts| DB
    FC --> AL
    AL --> WH
    DB --> API
    API --> UI
```

And where it actually runs, including the one place a model is allowed near the UI:

```mermaid
flowchart TB
    CRON["GitHub Actions<br/>cron, 4 times a day"]
    VER["Vercel<br/>static dashboard"]
    REN["Render<br/>Go API"]
    NEO[("Neon<br/>Postgres + PostGIS")]
    REC["Demo tenant<br/>fixed pre-recorded briefing"]
    GUARD{"Spend guard<br/>caps enforced in Postgres"}
    RUN["RunPod Serverless<br/>the one paid component"]
    CHK["Validator<br/>component IDs only"]

    CRON -->|"ingest catchup, then forecast run"| NEO
    VER -->|"HTTPS, demo key"| REN
    REN --> NEO
    REN -->|"demo tenant"| REC
    REN -->|"any other tenant"| GUARD
    GUARD -->|"within caps"| RUN
    RUN --> CHK
    CHK -->|"valid layout, else default dashboard"| REN
```

<details>
<summary><b>Full architecture notes</b> (stack, phases, storage, what is deliberately absent)</summary>

- **Go**: ingestion orchestration, API, alert engine, spend guard. **Python**: GRIB decoding, features, model. **Postgres/PostGIS**: all state; tenant isolation is enforced by row-level security, not handler code. **Rasters**: local Zarr only (no object storage). **Frontend**: Vite, React, TypeScript, MapLibre GL, deck.gl.
- Built in phases: 0 feasibility spike, 1 ingestion, 2 model + service, 3 API + alerts, 4 dashboard, 5 AI briefing + spend guard + demo, then smoke radar and hosting (Vercel for the static dashboard, Render for the API, Neon for Postgres, GitHub Actions for the refresh).
- There is **no always-on collector**. Ingestion is batch: archive backfill, plus the scheduled catch-up job described above.
- **Smoke and wind radar.** The dashboard has an archived HRRR-Smoke layer with wind particles (169 frames, Aug 2023), baked to Web-Mercator PNG and wind JSON and served from `GET /v1/raster/...` out of `data/demo_assets/`. It is a replay of model output, labelled "Not a forecast".
- Original ingestion data flow, for reference:

```
AirNow / OpenAQ API ──► Go (internal/airnow, openaq) ───────────────┐
NOAA HRRR (AWS open data, byte-range via Herbie) ─► Python worker ─► data/zarr/hrrr/*.zarr ─► features ─► Go ─► Postgres (RLS)
                          (decode + unit-normalise only)         (rolling cache)           sentinel check ▲
```

</details>

## What the model does and does not do

Read this before trusting it. Evidence is in `spike/REPORT.md`; every number is on archived data, **three windows only** (2021-08 to 2022-09 out-of-time, a 2023-08 untouched re-test, 50 EPA monitors, CA/OR/WA).

- **Does:** beats persistence on pinball loss at 1-12 h (9-29 % out-of-time; 13-31 % on the 2023-08 re-test), with held-out sites and time blocks. Calibrated exceedance probabilities track the diagonal at 3-12 h on reliability plots. Conformal calibration (CQR) lifted 80 % interval coverage from 76-79 % to 80-81 % on 2023-08 (one window).
- **HRRR-Smoke helps only beyond the nowcast:** +6-19 % over a lag-only model at 3-12 h, **nothing at 1 h**. At 1 h this is essentially "recent sensor readings, well calibrated".
- **Weak at onset, especially at the severe threshold.** When a site is *below* a threshold at issue time and crosses it within the lead, the model catches roughly half of such onsets and about half of its alerts are false. In 2023 at an alert level of P ≥ 0.2: >35.5 hit rate 51-61 % with 47-54 % false alerts; **>55.5 hit rate 38-49 % with 50-60 % false alerts** (counts are small: 39-78 events). In the 2022 window onset results were weaker still (only ~equal to persistence on hit rate). At P ≥ 0.5 the model almost never alerts (hit rate 8-25 %). **Do not present this as an early-warning capability**: it is a calibrated probability of being above a threshold, much better at "stays high / stays low / changes gradually" than at "turns bad suddenly".
- **Other limits:** the horizon is 12 h; one region; skill is measured on archived data only (the scheduled job ingests recent data, but no live-fed forecast has been scored, and there is no always-on streaming collector); uncertainty intervals validated on one held-out window; sensor faults are handled by a sentinel but not eliminated; HRRR archive units changed in Dec 2021 / Jan 2022, so the pipeline normalises per file and quarantines a batch that looks wrong.

## Two bugs worth telling

The unglamorous part of this project is mostly about not believing your own data.

**1. The archive changed its units under us.** HRRR's smoke field (`MASSDEN`) is labelled kg/m³ everywhere, but until about 2021-12 the files actually contain µg/m³, and from about 2022-01 they contain true kg/m³. Read naively, the same field is off by a factor of a billion across that boundary, and nothing errors. The fix is per file and by magnitude, not by date (`worker/plume_worker/units.py`: field max < 0.01 means multiply by 1e9). Every time it fires a JSON log line is written and `hrrr_runs` records the evidence. On the untouched 2023 re-test it fired 224 / 224 times, as predicted.

**2. The safety net was the thing that was wrong.** Because a wrong unit is silent, each batch passes a *sentinel* before any feature is written, and an implausible batch is quarantined, never silently stored. Then the sentinel itself misfired, twice:

- *First false positive.* I had set a lower bound on "clean air" smoke from one site where HRRR's background was ~0.3 µg/m³. Far from any fire HRRR smoke is legitimately ~1e-16, so a perfectly corrected batch got quarantined: the check confused "clean air" with "uncorrected kg/m³" (both are tiny). The fix was a field-level check that really separates the two cases (each file's corrected regional max must be in [1, 1e5] µg/m³).
- *Second false positive.* One reference sensor read exactly 0 for days (dead, not clean), which made it the "cleanest" site, and on those days HRRR really did forecast smoke at that coastal point. The check blamed the units for a local forecast error. The fix: the reference is now a pool of up to 3 *reliable* sites and the verdict uses the pool median, so one site's real over-forecast cannot quarantine a batch while a genuine scale error (which moves every site) still does.

Each fix shipped with a test pair (a clean batch that must *not* quarantine, an implausible one that *must*), and the first was mutation-checked: re-inserting the old rule makes the clean-air test fail.

<details>
<summary><b>The full sentinel write-up</b> (rules, the exact failures, the evidence, the tests)</summary>

### Unit correction and the sentinel
The HRRR archive stores MASSDEN as µg/m³ (despite the kg/m³ label) up to ~2021-12 and as true kg/m³ from ~2022-01. Detection is per file by magnitude (`worker/plume_worker/units.py`: field max < 0.01 ⇒ ×1e9), not by date; each time it fires a JSON log line is written and `hrrr_runs.corrected/unit_scale/stored_max` record the evidence.
Per batch (one UTC day) the sentinel (`internal/sentinel`) checks (a) every file's *corrected* regional max is within [1, 1e5] µg/m³, and (b) on clear hours (obs < 5) at a small pool (3) of the cleanest **reliable** reference sites, the pool's median corrected HRRR p95 is < 20 µg/m³. A candidate is skipped when its own readings look unreliable: fewer than 12 hours, p90 ≥ 10, mean < 0.5 µg/m³, ≥ 50% exact zeros, or a single repeated value (dead/stuck sensor). Both (a) and (b) must pass.
**Implausible ⇒ the batch is quarantined**: runs are marked `quarantined`, *no features are written*, a loud `!!!` banner is printed, a row goes to `ingest_checks`, exit code 3. Override with `--allow-implausible` after inspecting. If no clean reference site/obs exist the result is `unavailable` (loud warning, features still written, unchecked).
Query: `select * from ingest_checks order by id desc;`

### The sentinel bug (found in the first sample backfill, fixed in Phase 1.1)
**What went wrong.** The first sentinel version flagged a batch as "units NOT corrected" when the *median* corrected HRRR smoke at the clean reference site on clear hours fell below 1e-3 µg/m³. I had calibrated that lower bound on one Phase-0 sentinel site, where HRRR's background was ~0.3 µg/m³. But HRRR smoke is legitimately ~1e-16 µg/m³ far from any fire (the real 2021-08-11 batch had its reference site, Hillsboro OR, at a median of 1.0e-16), so a perfectly good, correctly-unit-normalised batch was quarantined. The unit correction itself was never wrong; the *check* confused "clean air" with "uncorrected kg/m³ values" (both are tiny).
**What changed.** (1) Removed the site-median lower bound. (2) Added a field-level check that does separate the two cases: each file's *corrected regional max* must lie in [1, 1e5] µg/m³ (observed: µg/m³-era files max ≥ 25; kg/m³-era files correct to ≥ 190 µg/m³; an uncorrected kg/m³ file would show ~1e-6, a wrongly-scaled µg/m³ file ~1e10). A clean day still has a smoke plume somewhere in CA/OR/WA, near-zero at a site says nothing about units. (3) Kept the upper-bound site check (clear-hour p95 < 20 µg/m³ catches wrongly scaled-up data).
**Tests.** `internal/sentinel` unit tests, plus end-to-end `TestSentinelDoesNotQuarantineNearZeroCleanAir` (fixtures `hrrr_2021_cleanair.grib2` / `hrrr_2022_cleanair.grib2`: compact plume, 1e-16 background; must NOT quarantine, features must be written) and its twin `TestSentinelQuarantinesImplausibleBatch` (reference site reports ~2 µg/m³ under an 80 µg/m³ plume; MUST quarantine). Mutation-checked: re-inserting the old median rule makes the clean-air test fail.
Also fixed while testing this: timestamps scanned from Postgres were in the local time zone and `day()`/run strings were built from local fields (could request the wrong HRRR run); everything is now UTC (`TestDayTruncatesUTCNotLocal`).

### Second sentinel false positive: 2022-09-09/10/17 (fixed in Phase 3)
**What went wrong.** The Phase 2 backfill quarantined three days because site 68 (CTCLUSI Radar Hill, OR) was always picked as *the* reference: its sensor read exactly 0 for days (dead/stuck, not "clean"), making it the "cleanest" site by p90, and on those days HRRR really did forecast smoke (clear-hour p95 21-89 µg/m³) at that coastal point. The units were right (stored max 1e-6..5e-6 kg/m³, ×1e9 on 16/16 files, regional max in the thousands), so the check blamed units for a local forecast error, and I had to force the days with `--allow-implausible`.
**What changed.** The reference is now a pool of up to 3 reliable sites (rules above), and the verdict uses the pool's median p95, so one site's real over-forecast cannot quarantine a batch while a genuine scale error (which moves every site) still does. If no reliable reference exists the result is `unavailable` (warn, features written; the field-max check (a) still applies).
**Result.** Re-ingesting 2022-09-09, -10 and -17 with `--force` and *no* override: `sentinel OK ... pool of 3 reference site(s) [13 98 6] ...` (p95 0.5-1.5 µg/m³), 16/16 runs ok each day. No override is needed any more. Tests: `TestStuckZeroSensorIsSkippedNotTrusted`, `TestOnlyFlakyReferencesIsUnavailableNotImplausible`, `TestOneOverforecastingReferenceDoesNotQuarantineButAScaleErrorDoes`, plus the earlier integration twins.

</details>

## How it was evaluated

The question and the go / no-go criteria were predeclared in `spike/NOTES.md`: *does a quantile model on HRRR-Smoke plus recent sensor readings beat raw HRRR and persistence on held-out sites and times?* It passed them out-of-time, and again on a 2023-08 window run through the frozen pipeline untouched.

The headline on the untouched **2023-08** window (trained on 2021-08, calibrated on 2022-09). Lower pinball loss is better. The right column is how often the 80 % interval contained the observation, before and after conformal calibration:

| lead | pinball: persistence / lag-only / model | 80 % coverage, raw → calibrated |
|---|---|---|
| 1 h | 1.519 / 1.398 / 1.325 | 77.9 % → 80.1 % |
| 3 h | 2.577 / 2.379 / 2.149 | 77.6 % → 80.1 % |
| 6 h | 3.572 / 3.313 / 2.770 | 78.6 % → 80.8 % |
| 12 h | 4.995 / 4.423 / 3.430 | 76.4 % → 80.5 % |

The spike's frozen pinball on the same window was 1.325 / 2.192 / 2.811 / 3.447, and persistence matches to three decimals. Calibration is pinball-neutral (the confidence interval includes 0). **Caveats:** coverage is from one window (n ≈ 2.8k per lead, standard error ≈ 0.8 pp); the calibrator was fit on a different year, so the match is partly luck of similar regimes; onset skill stays weak (35.5 at p0 = 0.2: hit 58 % / false-alarm ratio 56 % vs persistence 38 % / 80 %).

<details>
<summary><b>Model and calibration details</b> (features, CQR, the forecast service, backtests)</summary>

- **`model/plume_model/`** (Python): the frozen Phase 0 spec as a package. `features.py` (one implementation for train and serve; obs stamps are hour-start UTC, features use stamps <= issue-1h), `model.py` (log-ratio LightGBM quantile model, 13 levels, leads 1/3/6/12, per-lead conformal offsets), `scoring.py`, `cli.py`. Unit correction is already applied upstream (per file, in `worker/`); the model only ever sees corrected values.
- **Calibration (CQR)**: score = max(q10 - y, y - q90) in log1p space on a held-out calibration split; per-lead offset = ceil((n+1)(1-a))/n quantile; every quantile level shifts by `offset*(q-0.5)/0.4` (q10/q90 move exactly the CQR amount, others proportionally). Exceedance probabilities interpolate the quantile function in log space and are clipped to [0.02, 0.98] (the model has no information beyond its outer quantiles).
- **Go service** `bin/forecast` (`go build -o bin/forecast ./cmd/forecast`):
  - `train --name V [--windows ..] [--cal-windows ..] [--calibrate-tail-days N]` exports features/obs from Postgres to `data/train/V/` and runs Python training; models in `data/models/V`, default in `data/models/CURRENT`.
  - `predict --site ID --issue T` / `serve --addr 127.0.0.1:8080` (`GET|POST /v1/forecast?site=ID&issue=T`, `/healthz`). The issue time snaps to the latest HRRR cycle with features (error if >24h stale or no obs in the prior 6h). Output: quantiles, calibrated 80% interval, P(>35.5), P(>55.5), plus the uncalibrated values. Results are upserted into `forecasts` (RLS). One tenant per instance, localhost only, no auth (deliberate for now).
  - `backtest --start --end [--model V] [--sites-csv F] [--name S]` replays issue times through the same code path, persists forecasts with a `backtest_run_id`, scores them (pinball, coverage, Brier/BSS, onset, site-day bootstrap) and writes `backtest_runs`.
  - `run --tenant T` forecasts every active site and then evaluates alert rules (this is what the scheduled workflow calls).
- Tables (`0002_forecasts.sql`): `forecasts`, `backtest_runs`; both RLS enabled + forced.
- Tests: `scripts/test.sh` (`go test ./...`, includes a hermetic forecast+backtest test on synthetic data); `PYTHONPATH=model .venv/bin/python -m pytest model/tests`; `PLUME_E2E=1 go test ./tests -run BacktestReproducesSpike` checks the stored real-data backtest against Phase 0c.

</details>

## The briefing, and the one paid component

Plume spends **zero** money except one optional thing: a natural-language briefing on a RunPod Serverless vLLM endpoint, bounded by the account's existing credit balance. Set the endpoint's **min workers to 0** in the RunPod console, otherwise idle workers are billed.

The design rule is that **the model arranges the screen and never supplies a number.** `POST /v1/briefing {"request": "brief me on tomorrow's sites"}`. The model sees the request plus a catalog of components, each parameterised by IDs only: `map-focus{site_id,[lead_h]}`, `ranked-site-list{lead_h,[site_ids]}`, `fan-chart{site_id}`, `alert-summary{alert_id}`. The system prompt forbids any numeric value or text; the only numbers it may write are IDs it was given and a lead hour in {1,3,6,12}.

- **Validated twice before anything renders**: strictly in Go (`internal/llm/a2ui.go`: one JSON object, only catalog types and fields, integers only, IDs must exist for the tenant, leads must be modelled leads, 1-8 components, no duplicates, size cap) and again in the browser (`frontend/src/lib/briefing.ts`). There is deliberately **no free-text field** in the schema, so a model cannot smuggle a figure or a claim into the screen.
- **The public demo does not call a model.** Tenants named in `PLUME_RECORDED_BRIEFING_TENANTS` (default `demo`; `none` disables) are always served ONE fixed, **pre-recorded** briefing (the layout the live model produced for "Which sites are worst in the next 6 hours?": ranked list + map focus + fan chart on Hillsboro - Hare Field). They never reach the model or the spend guard and never get an `llm_calls` row, and the UI labels it "Pre-recorded example". Every other tenant keeps the live, spend-guarded path. The recorded layout was reconstructed from the capture screenshot: the raw model JSON of that call was not persisted.
- Invalid output is retried **once**, with the rejected answer and the validator's message fed back to the model; the retry is a separate paid call that passes the spend guard and has its own `llm_calls` row. The validator is never loosened. If the retry is also invalid (or the cap blocks it), an upstream error occurs, or the call times out ⇒ **the default dashboard is shown**, the failure is logged in `llm_calls`, and none of the model's text reaches the UI.
- The composed screen is made of the real components, which fetch their own data from the API by ID. States with real UI: loading (cancellable; cold starts can take a minute), kill switch, not configured, daily/total budget exhausted, upstream error, validation failure.
- **Lead transitions** (scrubber 1/3/6/12 h): colours, positions and chart marker ease between the real states for readability, but every displayed number is the model's output for the lead named in the label; nothing is interpolated in value.

<details>
<summary><b>The spend guard</b> (caps, kill switch, audit table, privacy)</summary>

Enforced in Postgres (`internal/llm`, `db/migrations/0004_llm.sql`) so a restart or a second API process cannot reset it:

- Before every call the API atomically checks and records the call (one SECURITY DEFINER function under an advisory lock, so concurrent requests cannot overshoot): `PLUME_LLM_MAX_CALLS_PER_DAY` (default 25, UTC day), `PLUME_LLM_MAX_CALLS_TOTAL` (default 200), `PLUME_LLM_MAX_SPEND_USD` (default 5; estimated). A cap of 0 blocks everything; nothing is unlimited.
- The worst case (full timeout x `PLUME_LLM_COST_PER_SEC_USD`, default 0.00031, an estimate: set it to your GPU tier) is reserved before the call and replaced by the measured duration afterwards. No automatic retries.
- **Kill switch:** `PLUME_LLM_DISABLED=1` short-circuits before any network call; the UI shows "AI briefings are switched off".
- Every call, allowed or blocked, is a row in `llm_calls` (model, duration, estimated cost, outcome, error), readable at `GET /v1/llm-calls`. Costs are **estimates**; the RunPod invoice is authoritative.
- Config (in `.env`, never printed or committed): `RUNPOD_API_KEY`, `RUNPOD_ENDPOINT_ID`, `PLUME_LLM_MODEL` (the model name your vLLM worker serves), optional `PLUME_LLM_TIMEOUT_S` (default 90, covers a cold start). The key only ever goes to `api.runpod.ai/v2/<endpoint id>/openai/v1`.
- Privacy: the prompt contains the tenant's site IDs and names, qualitative risk bands (low…severe), alert IDs, and the user's request. No coordinates, probabilities or concentrations.

</details>

## Run it

**The offline demo needs no cloud, no keys, and spends nothing:**

```bash
scripts/demo.sh            # Postgres, API, local stand-in briefing model, built frontend -> http://127.0.0.1:4173/
scripts/demo.sh capture    # same, then Playwright saves screenshots + a short mp4 to outputs/demo/ (gitignored)
```
It runs against the already-ingested archive (forecasts issued 2023-08-29 12:00 UTC; the UI labels them "Archived"). The briefing box talks to `bin/demollm`, a deterministic stand-in on loopback, so **no cloud call is made and nothing is spent**. First-time setup is the one-time setup below plus `cd frontend && npm install --ignore-scripts`. The only outside network the browser touches is the OpenFreeMap basemap (the map degrades to a blank background without it).

**The hosted demo** ([plume-wildfire.vercel.app](https://plume-wildfire.vercel.app)) is the same dashboard built in *hosted mode*:

- `VITE_API_BASE_URL` and `VITE_DEMO_API_KEY` are read at **build time** and used for every API call, instead of the dev proxy. With neither set, the build behaves exactly as local dev does.
- That key is compiled into public JavaScript, so it is **only ever the `demo` tenant's key**. A build guard (`frontend/build/demoKeyGuard.ts`) refuses to bundle the local dashboard key, a missing key, or any key the API does not report as a recorded-briefing (demo) tenant.
- The API listens on `$PORT`, takes its CORS origins from `PLUME_CORS_ORIGIN` (default `*`), and needs only the app database role. `frontend/scripts/hosted-check.mjs` is a browser smoke test for a hosted build (sites, forecasts, briefing, radar).

<details>
<summary><b>One-time setup, backfill, and ingestion operations</b></summary>

### One-time setup
```bash
# Postgres 18 + PostGIS 3.7 live in a project-local conda-forge env (envs/pg); data in data/pgdata; 127.0.0.1:54329 only.
/opt/anaconda3/bin/conda create -y -p envs/pg --override-channels -c conda-forge postgresql=18 postgis
scripts/pg.sh init && scripts/pg.sh start      # generates the LOCAL DB passwords into .env.localpg (never printed)
scripts/pg.sh psql -d postgres -c "CREATE DATABASE plume"
python3.12 -m venv .venv && .venv/bin/pip install -r spike/requirements.lock.txt
go build -o bin/ingest ./cmd/ingest
bin/ingest migrate                             # applies db/migrations/*.sql, sets plume_app's password from .env (or the env)
bin/ingest sites import --csv data/sites.csv   # the 50 Phase-0 sites
```
`scripts/pg.sh stop|status|start` controls the server. Convention: `.env` configures the remote target (e.g. Neon); `.env.localpg` always holds the local Postgres passwords, and `scripts/test.sh`, `scripts/demo.sh` and `scripts/pg.sh` use it. To run a `bin/*` against the local DB by hand: `source scripts/localpg.sh && bin/ingest ...`. `.env` needs `AIRNOW_API_KEY` (and `OPENAQ_API_KEY` for OpenAQ sites).
Optional DB settings for a hosted Postgres (defaults keep the local behaviour): `PLUME_DB_ADMIN_USER` (plume_admin), `PLUME_DB_APP_USER` (plume_app), `PLUME_DB_SSLMODE` (prefer; use `require` when hosted). The first connection is retried ~5 times over ~10 s so a scale-to-zero database can wake up. Caveat: the migrations create and `GRANT` to a role literally named `plume_app`, so a different `PLUME_DB_APP_USER` must already exist with equivalent grants (`ingest migrate` warns).

### Run a backfill
```bash
bin/ingest backfill --start 2021-08-10 --end 2021-08-11            # observations + HRRR, all leads (1,3,6,12h), 4 runs/day
bin/ingest backfill --start 2022-09-11 --end 2022-09-11 --hrrr --max-download-mb 200
bin/ingest catchup --dry-run          # what is missing within the span the DB already covers
bin/ingest catchup --start 2021-08-01 --end 2021-08-31   # fill only missing/failed units (idempotent; safe to re-run or interrupt)
```
What a backfill does, per UTC day: (1) AirNow `aq/data` for days `start-1 … end+1` (lag features need the day before; leads reach the day after), upserted into `observations`;
(2) per day, the worker byte-range-downloads only MASSDEN/COLMD/U10/V10 (~6.5 MB per file instead of ~150 MB), decodes, **normalises units**, writes Zarr; (3) per-site features are extracted;
(4) the **unit sentinel** runs; (5) features are upserted; (6) retention runs. Exit code 3 = some batch was quarantined. `--force` redoes units already done. `--max-download-mb` (default **2000**, env `PLUME_MAX_DOWNLOAD_MB`, never unbounded) is a global per-invocation download budget shared by HRRR and observation fetches (OpenAQ bytes are estimated, AirNow/HRRR are measured). When it is spent the run stops with `download budget exhausted (N of M MB used ...)` and a non-zero exit instead of continuing; the final line reports MB used.
Sample cost: 2 days ≈ 210 MB downloaded, ~75 s, ~0.5 GB peak RSS (Go + Python worker), 26 MB of Zarr per day. The live-refresh job refuses to fetch an HRRR run younger than 90 minutes (`ingest.HRRRPublishLag`), and an observation day is only cached as complete once it has fully passed.

### Retention
Rasters (`data/zarr/hrrr/<YYYYMMDDHH>_f<LL>.zarr` plus one shared `_grid.zarr`) are a rolling cache: after each backfill/catch-up, stores older than **N days before the newest cached run** are deleted (N = `PLUME_RETENTION_DAYS`, default 30, or `bin/ingest retention --days N`). Relative-to-newest means backfilling an old range never deletes itself, but backfilling an older range after a newer one prunes the older one immediately. Features in Postgres are permanent; `hrrr_runs.zarr_path` becomes NULL for pruned stores.

### Add a site
```bash
bin/ingest sites add --source airnow --external-id 060270002 --name "Some AQS site" --lat 36.5 --lon -118.8
bin/ingest sites add --source openaq --external-id <OpenAQ sensor id> --name ... --lat ... --lon ...
bin/ingest sites import --csv my_sites.csv        # columns: site,name,lat,lon  (--source airnow|openaq)
bin/ingest backfill --start ... --end ... --obs   # observations for the new site (already-done AirNow days: add --force)
```
#### Backfilling a new site (bounded)
```bash
bin/ingest backfill --site 101 --dry-run            # plan: how many runs are free / re-downloaded / skipped, estimated MB
bin/ingest backfill --site 101                      # default --lookback-days 14
bin/ingest backfill --site 101 --lookback-days 45 --max-download-mb 400
```
What it does: for runs already ingested and sentinel-passed (`hrrr_runs.status='ok'`): (a) runs still in the live Zarr cache are extracted for this site **for free**; (b) runs no longer cached are re-downloaded **only if** within `--lookback-days` of the newest ingested run (≈6.5 MB per file; the pre-flight estimate must fit `--max-download-mb`); (c) older uncached runs are **skipped and counted** in the log. Then observations are fetched for the span actually covered (AirNow is one bbox call/day, ~1.7 MB, but only this site's rows are stored and the day is *not* marked complete in `ingest_log`, since other sites lack it).
Tradeoff: default 14 days keeps the cost to ≲0.4 GB and the time to minutes; a larger lookback gives the model more history for the site (more training rows) at ~6.5 MB per run-lead (a 30-day lookback ≈ 120 runs × 4 leads ≈ 3 GB). History is never refetched unbounded. Re-downloads are checked against the unit scale recorded at first ingest; a mismatch aborts that run with a loud warning.
AirNow sites are matched on `FullAQSCode` (= `external_id`); the AirNow call is one bbox request per day, so observations for all registered AirNow sites cost the same.

</details>

<details>
<summary><b>API, tenants, alerts and webhooks</b> (endpoints, alert semantics, payload, redelivery, RLS)</summary>

```
scripts/pg.sh start && bin/ingest migrate                       # applies 0003_api_alerts.sql
go build -o bin/api ./cmd/api && go build -o bin/forecast ./cmd/forecast
bin/ingest tenants add --name acme                              # prints the tenant id
bin/api keys create --tenant acme --name ops-laptop             # prints the API key ONCE (stderr says so); only its SHA-256 is stored
bin/api serve --addr 127.0.0.1:8090                             # no TLS in-process: keep on localhost or behind a TLS proxy
bin/forecast run --tenant acme                                  # forecast every active site, then evaluate alert rules (schedule this, e.g. every 6 h)
```
**Auth/tenancy.** `Authorization: Bearer plk_...`; one key = one actor (audit actor is `key:<id>:<name>`). The key resolves to a tenant through one narrow `SECURITY DEFINER` function (`plume_auth_key`), then every query runs inside `store.WithTenant`, so Postgres RLS (not handler code) separates tenants; the app role cannot read `api_keys` rows of other tenants and cannot UPDATE/DELETE `audit_log`. Keys are revoked (`bin/api keys revoke --tenant T --id N`), never erased.

**Endpoints** (JSON; errors are `{"error": ...}`; list endpoints take `?limit=` (≤500) and `?site_id=`):

| | |
|---|---|
| `GET/POST /v1/sites`, `GET/PUT/DELETE /v1/sites/{id}` | `POST {"name","lat","lon","source":"airnow"\|"openaq","external_id"}`. `DELETE` deactivates (history is kept; `PUT {"active":true}` restores). `source`/`external_id` are immutable. |
| `GET /v1/sites/{id}/forecast` | latest stored forecast: per lead 1/3/6/12h, 13 calibrated quantiles, `interval80`, `exceedance` {"35.5","55.5"}, `exceedance_uncalibrated` |
| `GET /v1/forecasts`, `GET /v1/forecasts/latest` | recent live forecasts (newest first) / the latest per site (dashboard) |
| `GET /v1/sites/{id}/observations?until=&hours=` | recent observed PM2.5 for a site |
| `GET/POST /v1/alert-rules`, `PUT/DELETE /v1/alert-rules/{id}` | rule = site + `threshold` (35.5 or 55.5) + `lead_h` (1,3,6,12) + `min_probability` + `rearm_hours` (default 12) |
| `GET /v1/alerts` | fired alerts with delivery status |
| `GET/PUT/DELETE /v1/webhook` | `PUT {"url", "rotate_secret"}`; the signing secret is returned once |
| `GET /v1/audit` | who/what/when for every rule/site/key/webhook change and every alert fired or failed |
| `POST /v1/briefing`, `GET /v1/briefing/status`, `GET /v1/llm-calls` | A2UI briefing, its counters/caps, and the per-call cost audit |
| `GET /v1/raster/{smoke,wind}/...` | the archived radar manifest and frames |

**Caveat for new sites.** Creating a site only registers it. Observations and HRRR features come from ingestion (`bin/ingest backfill --site ID --tenant T`), and forecasts exist only after `bin/forecast run`; until then `GET /v1/sites/{id}/forecast` is 404. Forecasts are read from the `forecasts` table, never computed inside the API process.

```bash
KEY=plk_...; H="Authorization: Bearer $KEY"
curl -s -H "$H" -X POST localhost:8090/v1/sites -d '{"name":"Yreka","lat":41.727,"lon":-122.634,"source":"airnow","external_id":"060930005"}'
curl -s -H "$H" -X PUT  localhost:8090/v1/webhook -d '{"url":"https://example.org/plume-hook"}'      # => signing_secret (shown once)
curl -s -H "$H" -X POST localhost:8090/v1/alert-rules -d '{"site_id":23,"name":"USG within 6h","threshold":35.5,"lead_h":6,"min_probability":0.5}'
curl -s -H "$H" localhost:8090/v1/sites/23/forecast ; curl -s -H "$H" localhost:8090/v1/alerts
```

**Alert semantics** (`internal/alerts`). On every `bin/forecast run` (and `predict`/`serve`), each enabled rule of a site is judged against that site's new forecast at the rule's lead: condition = `P(PM2.5 > threshold) >= min_probability`.
- condition true, rule not firing: **fire**; condition true and already firing: **suppressed**, except one **reminder** (`"repeat": true`) once `rearm_hours` of issue time have passed since the last alert; condition false: the rule **re-arms**, so the next exceedance fires immediately.
- A given issue time is judged once per rule (re-runs do nothing); editing a rule resets its state and re-judges the current forecast.
- The `alerts` row (log of record) and the audit entry are committed *before* delivery. Delivery = signed webhook POST, **3 attempts** with exponential backoff (waits 2 s, then 4 s) on any error or non-2xx; success => `delivered`; third failure => permanently `failed` with `delivery_error` kept and an `alert.delivery_failed` audit entry (never retried forever; use `bin/api redeliver` to try again by hand); no webhook configured => `no_webhook` (in-app only). No email/SMS.
- Webhooks refuse loopback/private/link-local addresses (checked after DNS resolution) and do not follow redirects; for local testing set `PLUME_WEBHOOK_ALLOW_PRIVATE=1` on `bin/forecast`.

**Webhook payload** (`POST`, `Content-Type: application/json`, headers `X-Plume-Event: alert.fired`, `X-Plume-Delivery: <alert id>`, `X-Plume-Signature: sha256=<hex HMAC-SHA256(signing_secret, raw body)>`; respond 2xx):
```json
{"event":"alert.fired","alert_id":2,"tenant_id":"5535a223-3e44-4c63-b243-ea6e4cd53f31",
 "rule":{"id":1,"name":"USG within 6h"},"site":{"id":23,"name":"Yreka","lat":41.72679,"lon":-122.63359},
 "condition":{"pm25_threshold_ugm3":35.5,"lead_h":6,"min_probability":0.5},"probability":0.98,
 "issue_time":"2023-08-29T12:00:00Z","valid_time":"2023-08-29T18:00:00Z","model_version":"v1",
 "fired_at":"2026-12-12T01:37:06.586544Z","repeat":false}
```

**Webhook redelivery.** `bin/api redeliver --tenant NAME --alert N` re-sends the stored payload of a `failed`/`pending` alert through the same SSRF-guarded client (same 3-attempt backoff), sets `X-Plume-Redelivery: true`, and writes `alert.redelivery_requested` and `alert.redelivery_delivered|failed` to `audit_log`. Exits non-zero if still undelivered.

**Tenancy.** Every tenant table (`sites`, `observations`, `hrrr_features`, `forecasts`, `alerts`, `llm_calls`, …) has RLS **enabled and forced**, policy `tenant_id = current_setting('plume.tenant_id')`; the app connects as `plume_app` (no superuser, no BYPASSRLS) and the Go store sets the tenant per transaction. `hrrr_runs`, `ingest_log`, `ingest_checks` are tenant-independent reference/bookkeeping data (no RLS). Create a tenant: `bin/ingest tenants add --name acme`, then pass `--tenant acme` (name or uuid). Migrations (`db/migrations/*.sql`, embedded in the binary, applied in filename order once each) run as the admin role only.

Tests: `tests/api_test.go` (two tenants through the real handler: every endpoint isolated, rules cannot target another tenant's site, keys hashed, audit append-only, RLS verified directly in SQL, every tenant table has forced RLS), alert dedup/re-arm/reminder, webhook 3-attempt backoff (timing and cap), permanent-failure logging, SSRF guard; `tests/forecast_test.go` covers forecast -> alert hook end to end.

</details>

<details>
<summary><b>The dashboard</b> (views, states, accessibility, network)</summary>

Vite + React + TypeScript + MapLibre GL + deck.gl. One tenant key, one tenant.

```
bin/api keys create --tenant default --name dashboard   # copy the key (shown once)
cp frontend/.env.example frontend/.env.local            # set PLUME_API_KEY=<key>; gitignored
scripts/pg.sh start && bin/api serve                     # API on 127.0.0.1:8090
cd frontend && npm install --ignore-scripts && npm run dev   # http://127.0.0.1:5173
```

- In local dev the key never reaches the browser: the Vite dev/preview proxy forwards `/api` to `PLUME_API_URL` and injects `Authorization`. The app has no login of its own. The hosted mode described under [Run it](#run-it) is the only path that puts a key in the bundle, and it is the demo tenant's key by design.
- Views: dark map with sites coloured/sized by `max(0.6*P(>35.5), P(>55.5))` (viridis-like ramp, plus risk-band text), lead scrubber (1/3/6/12 h, snaps to real leads), ranked keyboard list, detail panel with quantile fan chart (2-98 / 10-90 / 20-80 bands, median, observed PM2.5, EPA 2024 AQI gridlines), and the archived smoke-and-wind radar. Deep links: `?site=ID&lead=H`.
- States: loading, API unreachable (retry), rejected key, no sites, no forecasts, per-site no data, stale-refresh banner, archived-forecast banner (newest issue >12 h old).
- Accessibility: CVD-safe ramp with a non-colour risk channel; `prefers-reduced-motion` removes animations and tweens (state changes stay instant); list/scrubber/detail fully keyboard operable (ARIA listbox/slider; Esc closes detail); chart has an aria-label and hidden data table.
- Network: basemap tiles from `tiles.openfreemap.org` (no key; attribution in the left panel); npm registry for installs. Dependencies are exact-pinned (Node 20 compatible).
- Tests: `cd frontend && npm test` (marker colouring, AQI, fan chart, scrubber, list, states, App flows, motion, hosted-mode config and the demo-key guard).

</details>

## Tests

```bash
scripts/test.sh                      # go test ./... against the LOCAL Postgres (via .env.localpg), never whatever .env points at:
                                     #   migrations apply cleanly + idempotently, RLS blocks cross-tenant read/write/update/delete,
                                     #   fixture GRIB end-to-end (2021-like: no correction; 2022-like: correction fires; implausible batch is quarantined)
.venv/bin/python -m pytest worker/tests   # GRIB→Zarr round trip, unit rule boundaries, extraction, worker CLI
PYTHONPATH=model .venv/bin/python -m pytest model/tests
cd frontend && npm test              # components, states, hosted-mode config
.venv/bin/python scripts/make_fixtures.py # regenerate tests/fixtures/*.grib2 (tiny synthetic GRIBs)
```

There is no CI job that runs these tests on push (the only workflow is the scheduled `live-refresh`), which is why this README has no "tests passing" badge: it would not be honest.

## Reference: the deep dives

Everything collapsed above is the same material, kept whole: the [full architecture notes](#how-it-fits-together), the [sentinel write-up](#two-bugs-worth-telling), [model and calibration details](#how-it-was-evaluated), the [spend guard](#the-briefing-and-the-one-paid-component), [setup and backfill operations](#run-it), and the API, alerts and dashboard references. Phase 0's full results are in `spike/REPORT.md`; decisions and assumptions are in `spike/NOTES.md`.
