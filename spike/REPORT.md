# Phase 0 REPORT — can HRRR-Smoke + recent sensors beat raw HRRR-Smoke and persistence on held-out sites?

## Verdict
**NO-GO under the predeclared rule** (spike/NOTES.md): the primary LightGBM quantile model beats HRRR-linear at every lead
but does **not** beat persistence at 3h, 6h or 12h (pooled pinball). Coverage criterion was met (71.5–71.8%, inside 70–90%).

**But the failure is diagnosable, not fundamental → recommend PIVOT (not abandon).**
The primary model predicts log PM2.5 directly; trees can't extrapolate above the training range, and one site
(Weaverville, mean ~396 µg/m³, next to the Monument Fire) dominates raw-µg/m³ pooled error. Excluding that site the
primary model already beats persistence at 3/6/12h. A *post-hoc* variant (`lightgbm_resid`: predict the log-ratio to the last
observation) beats **both** baselines at **every** lead, with site-bootstrap 95% CIs excluding zero, in every one of the 12 (block × lead 3/6/12h) cells
(two are near-ties: block 2 at 3h and 6h), and its 80% coverage is 73.7–75.7%. Because it was added after seeing the primary
result it does **not** change the verdict; it must be confirmed on an untouched window/season before being trusted.

## Setup (see NOTES.md for rationale and assumptions)
- CA+OR+WA, 2021-08-06→08-20, 56 HRRR runs (00/06/12/18Z) × leads 1/3/6/12h; 50 AirNow permanent PM2.5 monitors (24 CA, 14 WA, 12 OR).
- HRRR fields: MASSDEN 8 m, COLMD, U/V 10 m (HPBL skipped to respect the 2 GB cap). Nearest grid cell + 3×3 mean/max.
- Features: HRRR at site for the lead, obs lags (1,2,3,6,12,24 h before issue; all ≤ issue−1h), 24 h mean/max, last-seen obs, wind, local solar hour.
- CV: 4 contiguous time blocks × 5 site folds (test = unseen sites inside one block; train = other sites and other blocks, 24 h embargo).
  ~2,790 evaluated (site, issue) rows per lead; every row is both unseen-site and unseen-time. Base rate: 18–19% of rows >35.5, 12% >55.5.
- Pinball = mean over q10/q50/q90, µg/m³. Baselines output quantiles as point + empirical training log-residual quantiles (same output type as the model).

### Headline (all held-out site x time rows)

|   lead | model          |    n |    MAE |   pinball |   cov80 |   brier>35.5 |   brier>55.5 |
|-------:|:---------------|-----:|-------:|----------:|--------:|-------------:|-------------:|
|      1 | persistence    | 2785 |  5.26  |     1.934 |   0.799 |        0.026 |        0.02  |
|      1 | hrrr_linear    | 2785 | 17.985 |     6.758 |   0.778 |        0.084 |        0.07  |
|      1 | lightgbm       | 2785 |  9.637 |     3.879 |   0.738 |        0.026 |        0.022 |
|      1 | lightgbm_resid | 2785 |  5.292 |     1.848 |   0.757 |        0.024 |        0.019 |
|      3 | persistence    | 2788 |  8.971 |     3.313 |   0.803 |        0.04  |        0.037 |
|      3 | hrrr_linear    | 2788 | 18.097 |     6.736 |   0.772 |        0.085 |        0.071 |
|      3 | lightgbm       | 2788 | 12.687 |     4.997 |   0.718 |        0.041 |        0.041 |
|      3 | lightgbm_resid | 2788 |  8.511 |     2.983 |   0.737 |        0.036 |        0.035 |
|      6 | persistence    | 2789 | 12.091 |     4.533 |   0.799 |        0.067 |        0.05  |
|      6 | hrrr_linear    | 2789 | 18.159 |     6.708 |   0.778 |        0.085 |        0.068 |
|      6 | lightgbm       | 2789 | 14.304 |     5.428 |   0.716 |        0.061 |        0.049 |
|      6 | lightgbm_resid | 2789 | 11.111 |     3.969 |   0.748 |        0.056 |        0.044 |
|     12 | persistence    | 2789 | 15.851 |     5.943 |   0.802 |        0.093 |        0.068 |
|     12 | hrrr_linear    | 2789 | 18.447 |     6.797 |   0.784 |        0.086 |        0.071 |
|     12 | lightgbm       | 2789 | 16.033 |     6.009 |   0.715 |        0.074 |        0.057 |
|     12 | lightgbm_resid | 2789 | 13.204 |     4.588 |   0.741 |        0.072 |        0.056 |

### Pinball difference lightgbm - baseline (negative = better), 95% site-bootstrap CI

|   lead | model          | vs          |   diff |     lo |     hi |
|-------:|:---------------|:------------|-------:|-------:|-------:|
|      1 | lightgbm       | persistence |  1.98  |  0.072 |  5.581 |
|      1 | lightgbm       | hrrr_linear | -2.883 | -4.17  | -1.968 |
|      1 | lightgbm_resid | persistence | -0.086 | -0.126 | -0.048 |
|      1 | lightgbm_resid | hrrr_linear | -4.908 | -9.829 | -2.116 |
|      3 | lightgbm       | persistence |  1.658 | -0.143 |  5.215 |
|      3 | lightgbm       | hrrr_linear | -1.763 | -2.423 | -1.223 |
|      3 | lightgbm_resid | persistence | -0.329 | -0.463 | -0.212 |
|      3 | lightgbm_resid | hrrr_linear | -3.774 | -8.019 | -1.363 |
|      6 | lightgbm       | persistence |  0.911 | -0.697 |  3.907 |
|      6 | lightgbm       | hrrr_linear | -1.289 | -2.063 | -0.74  |
|      6 | lightgbm_resid | persistence | -0.563 | -0.763 | -0.346 |
|      6 | lightgbm_resid | hrrr_linear | -2.8   | -6.224 | -0.839 |
|     12 | lightgbm       | persistence |  0.109 | -1.553 |  2.876 |
|     12 | lightgbm       | hrrr_linear | -0.795 | -1.239 | -0.417 |
|     12 | lightgbm_resid | persistence | -1.359 | -1.777 | -1.012 |
|     12 | lightgbm_resid | hrrr_linear | -2.208 | -5.725 | -0.424 |

### Pinball by time block (block 3 = forward-only: all training data earlier)

|   block |   lead |   persistence |   hrrr_linear |   lightgbm |   lightgbm_resid |
|--------:|-------:|--------------:|--------------:|-----------:|-----------------:|
|       0 |      3 |          3.38 |          7.07 |       5.81 |             2.73 |
|       0 |      6 |          4.72 |          7.23 |       6.14 |             4.02 |
|       0 |     12 |          6.26 |          7.07 |       6.57 |             4.86 |
|       1 |      3 |          2.67 |          4.51 |       3.29 |             2.35 |
|       1 |      6 |          3.62 |          4.91 |       3.99 |             3.07 |
|       1 |     12 |          4.83 |          5.71 |       5.26 |             4.22 |
|       2 |      3 |          4.08 |         11.09 |       7.59 |             4.03 |
|       2 |      6 |          5.52 |         10.56 |       8.09 |             5.5  |
|       2 |     12 |          7.34 |         10.09 |       8.41 |             5.53 |
|       3 |      3 |          3.12 |          4.26 |       3.27 |             2.82 |
|       3 |      6 |          4.25 |          4.11 |       3.48 |             3.28 |
|       3 |     12 |          5.33 |          4.3  |       3.79 |             3.74 |

### Sensitivity: excluding Weaverville (061050002, mean PM2.5 ~396, next to Monument Fire)

|   lead | model          |    n |    MAE |   pinball |   cov80 |   brier>35.5 |   brier>55.5 |
|-------:|:---------------|-----:|-------:|----------:|--------:|-------------:|-------------:|
|      3 | persistence    | 2734 |  7.207 |     2.637 |   0.804 |        0.04  |        0.037 |
|      3 | hrrr_linear    | 2734 | 12.023 |     4.148 |   0.784 |        0.085 |        0.068 |
|      3 | lightgbm       | 2734 |  7.235 |     2.602 |   0.729 |        0.041 |        0.04  |
|      3 | lightgbm_resid | 2734 |  6.708 |     2.351 |   0.736 |        0.036 |        0.035 |
|      6 | persistence    | 2734 | 10.017 |     3.676 |   0.8   |        0.068 |        0.049 |
|      6 | hrrr_linear    | 2734 | 12.219 |     4.167 |   0.789 |        0.085 |        0.066 |
|      6 | lightgbm       | 2734 |  8.976 |     3.163 |   0.726 |        0.061 |        0.048 |
|      6 | lightgbm_resid | 2734 |  8.684 |     3.041 |   0.747 |        0.056 |        0.043 |
|     12 | persistence    | 2734 | 13.054 |     4.827 |   0.804 |        0.093 |        0.067 |
|     12 | hrrr_linear    | 2734 | 12.494 |     4.261 |   0.795 |        0.086 |        0.069 |
|     12 | lightgbm       | 2734 | 10.388 |     3.602 |   0.726 |        0.074 |        0.056 |
|     12 | lightgbm_resid | 2734 | 10.376 |     3.583 |   0.742 |        0.072 |        0.055 |

### Base rates in held-out rows

|   lead |   base>35.5 |   base>55.5 |
|-------:|------------:|------------:|
|      1 |       0.183 |       0.12  |
|      3 |       0.183 |       0.121 |
|      6 |       0.188 |       0.12  |
|     12 |       0.193 |       0.122 |

### Verdict (predeclared rule): **NO-GO**

```
{
 "3": {
  "beats_pers": false,
  "beats_hrrr": true,
  "cov_ok": true
 },
 "6": {
  "beats_pers": false,
  "beats_hrrr": true,
  "cov_ok": true
 },
 "12": {
  "beats_pers": false,
  "beats_hrrr": true,
  "cov_ok": true
 }
}
```

## Calibration (reliability diagrams)
- ![P>35.5](../outputs/reliability_35.5.png)
- ![P>55.5](../outputs/reliability_55.5.png)

All learned models track the diagonal reasonably; persistence systematically under-forecasts probability at mid-range
(its residual quantiles come from a skewed training distribution). Bins with <10 rows are dropped; upper bins are thin.
Exceedance probabilities come from interpolating the 13 predicted quantiles (tails clipped to 2%/98%), not a dedicated classifier.

## Caveats (honest)
1. **One 14-day window, one season/region, 50 sites, one fire complex dominating.** Blocks are autocorrelated; effective sample size is far below n≈2,790/lead. Bootstrap CIs resample sites only (not time).
2. **Pooled metric is heavy-tailed.** Weaverville alone flips the primary-model verdict vs persistence. Leads 3–12h conclusions for the primary model are CI-inconclusive (CIs straddle 0 vs persistence).
3. Post-hoc variant was chosen after seeing results; the 4-way comparison is a garden-of-forking-paths risk. Needs a fresh window (e.g. Sept 2022 PNW) — requires ≈1.5 GB more downloads, above the remaining Phase-0 budget; needs your OK.
4. Blocked CV trains on *future* blocks for blocks 0–2 (24 h embargo). Only block 3 is strictly forward-in-time (results there: resid variant still wins at all leads; primary model beats persistence only at 6/12h... see table).
5. AirNow data are preliminary/unvalidated; "permanent" monitors include some non-reference sensors. Obs time alignment (hour-start stamp vs HRRR valid time) is an assumption.
6. Persistence uses obs at issue−1h so its effective gap is lead+1h; at lead 1 persistence is very strong (that is the real operational comparator).
7. Units: MASSDEN is labelled kg/m³ in the GRIB but values are µg/m³ (p95 of HRRR ≈110 vs obs ≈110 at the 4 leads). HRRR-linear corr(log) with obs ≈0.77.
8. No HPBL feature; no PurpleAir; no f00 analysis fields; HRRR smoke at issue time (HRRR "bias at analysis") not used.

## Cost
- Download: 1.57 GB of the 2 GB cap (HRRR 1.49 GB for 224 files incl. ~50 MB discarded during debugging; AirNow API 25 MB; early scan of AirNow hourly files 55 MB).
- Disk: data/ 836 MB (cropped HRRR 828 MB, AirNow 5 MB), outputs 5.5 MB, .venv 666 MB.
- Runtime: HRRR download ≈15 min (4 threads); dataset build <1 min; CV 156 s (3 baselines + 2 LightGBM sets, 20 folds × 4 leads × 13 quantiles ×2); evaluation <1 min.
- Peak memory: modelling process 0.22 GB RSS (fetch not instrumented; ≪1 GB — one 730×487 crop per file).
- Reproduce: `.venv/bin/python spike/select_sites.py; spike/hrrr_fetch.py 2021-08-06T00 2021-08-19T18; spike/build_dataset.py; spike/models.py; spike/evaluate.py`


---
# PHASE 0b — Confirmation run (train 2021-08 → test 2022-09, out-of-time)

## Verdict against the predeclared criteria (NOTES.md "Frozen spec")
| Criterion | Result | Detail |
|---|---|---|
| C1 frozen beats persistence at 3/6/12h, 95% CI < 0 | **PASS** | Δ pinball −0.30 [−0.42,−0.20], −0.65 [−0.87,−0.46], −1.11 [−1.53,−0.77] µg/m³ |
| C2 80% coverage in 70–90% at 3/6/12h | **PASS** | 77.3%, 77.1%, 75.2% (old window: 73.7–74.8%) |
| C3 HRRR features beat lag-only at 6h and/or 12h, CI < 0 | **PASS** | 6h Δ −0.32 [−0.46,−0.20]; 12h Δ −0.64 [−0.90,−0.44] (3h −0.11 [−0.19,−0.03]; 1h ≈0, CI includes 0) |

**Important disclosure.** The first pass of this run was *as frozen, on unconverted data* and **failed** C1/C2/C3 (3h: frozen 2.16 vs persistence 2.06; coverage 69–74%; frozen worse than lag-only at every lead).
Cause: the HRRR archive changed MASSDEN storage units between 2021-12-15 and 2022-01-15 (µg/m³-valued → true kg/m³); the 2022 smoke features were ~1e-9 of the training scale. See "Unit check". That first pass is kept in `outputs/uncorrected_units/` (appendix below).
The fix is a data normalisation (×1e9 when the field max < 0.01), justified by the stored-vs-observed evidence and by Phase 0's original "convert to µg/m³" requirement, not by model scores — but it was decided *after* seeing the first-pass failure, so the PASS stands on that disclosure. Nothing about the model, features, hyperparameters or criteria changed.

## a) Pinball (mean over q10/q50/q90, µg/m³), MAE, 80% coverage — NEW window, all 50 sites, n≈2,770/lead
| lead | persistence | HRRR-linear | lag-only | **frozen** | frozen MAE (persist) | frozen cov80 |
|---|---|---|---|---|---|---|
| 1h | 1.322 | 3.256 | 1.217 | **1.204** | 3.36 (3.51) | 78.1% |
| 3h | 2.059 | 3.219 | 1.873 | **1.758** | 4.92 (5.36) | 77.3% |
| 6h | 2.930 | 3.162 | 2.597 | **2.278** | 6.36 (7.65) | 77.1% |
| 12h | 3.847 | 3.223 | 3.373 | **2.733** | 7.62 (10.24) | 75.2% |

Frozen vs persistence (pinball Δ, site-day block-bootstrap 95% CI, 2000 reps, ≈698 site-days): 1h −0.12 [−0.18,−0.06]; 3h −0.30 [−0.42,−0.20]; 6h −0.65 [−0.87,−0.46]; 12h −1.11 [−1.53,−0.77].
Relative gain over persistence: 9% / 15% / 22% / 29% at 1/3/6/12h. Frozen vs HRRR-linear is better by far at all leads (raw HRRR-Smoke linear fit is the weakest approach everywhere; at 12h it still beats persistence).
Old window (held-out sites × time blocks, same model): frozen vs persistence −0.09/−0.33/−0.56/−1.35 at 1/3/6/12h, all CIs exclude 0 — the 2021 result replicates in 2022 with similar magnitudes.

## b) Ablation — do HRRR features add value? (same split, same hyperparameters)
| lead | lag-only | frozen (lag+HRRR) | Δ pinball [95% CI] | Δ log1p-pinball | verdict |
|---|---|---|---|---|---|
| 1h | 1.217 | 1.204 | −0.013 [−0.055,+0.028] | −0.001 [−0.002,−0.000] | no meaningful gain |
| 3h | 1.873 | 1.758 | −0.114 [−0.194,−0.029] (−6%) | −0.005 | small gain |
| 6h | 2.597 | 2.278 | −0.319 [−0.458,−0.202] (−12%) | −0.010 | clear gain |
| 12h | 3.373 | 2.733 | −0.640 [−0.895,−0.437] (−19%) | −0.020 | large gain |

**Yes: HRRR-Smoke features improve pinball loss at ≥3h, by 6% (3h), 12% (6h), 19% (12h); no gain at 1h.** Old window: −0.24/−0.35/−0.92 at 3/6/12h (−7%/−8%/−17%), CIs exclude 0 → same pattern in both windows.
Lag-only alone also beats persistence at every lead (pinball −0.19/−0.33/−0.47 at 3/6/12h, CIs exclude 0) — the sensor-only calibrated nowcast is real value on its own; HRRR adds a lead-time-growing increment on top.

## c) Robustness
- Worst-error site (frozen): 410392013 Oakridge – Willamette Activity Center, OR (pinball 21.4 vs median site 1.3; sits near the Cedar Creek fire). **Excluding it** the conclusions are unchanged: frozen vs persistence −0.25/−0.53/−0.92 (3/6/12h, CIs exclude 0), frozen vs lag-only −0.11/−0.27/−0.55 (CIs exclude 0), coverage 77.4/77.3/75.5%. Both tables in `outputs/confirm_tables.md`.
- Per-site (leads 3/6/12 pooled): frozen beats persistence at **48/50** sites and lag-only at **46/50** sites (table in outputs/confirm_tables.md).
- Scale-free metric (pinball on log1p scale): frozen vs persistence −0.010/−0.020/−0.033 at 3/6/12h, CIs exclude 0; frozen vs lag-only −0.005/−0.010/−0.020, CIs exclude 0 (absolute-scale conclusions are not an artefact of heavy tails).

## d) Exceedance and onset (NEW window; base rate 8.7% >35.5, 3.8% >55.5; thresholds per EPA, unchanged by the 2024 AQI revision)
Brier skill vs persistence (frozen / lag-only): >35.5: 3h +0.14/+0.06, 6h +0.20/+0.06, 12h +0.27/+0.07; >55.5: 3h +0.19/+0.15, 6h +0.21/+0.13, 12h +0.28/+0.15. HRRR-linear alone is worse than persistence at ≤6h. Reliability (`outputs/reliability_new_35.5.png`, `…_55.5.png`): frozen tracks the diagonal at all leads; persistence is under-confident-low in the middle bins; HRRR-linear saturates (~0.6 observed at forecast 0.9). Upper bins are thin.

**Onset events** (last obs < threshold at issue, ≥ threshold at the lead), alert if P ≥ 0.2 (P ≥ 0.5 alerts almost never fire for any model, hit rate ≤10% — not a usable operating point):
| thr | lead | events (site-days) | persistence hit / FA-ratio | lag-only | **frozen** |
|---|---|---|---|---|---|
| 35.5 | 3h | 52 (50) | 54% / 73% | 40% / 63% | 48% / 55% |
| 35.5 | 6h | 67 (59) | 45% / 80% | 39% / 74% | 46% / 60% |
| 35.5 | 12h | 99 (66) | 52% / 80% | 42% / 74% | 52% / 57% |
| 55.5 | 3h | 25 (23) | 64% / 80% | 52% / 67% | 32% / 60% |
| 55.5 | 6h | 41 (35) | 44% / 85% | 34% / 69% | 32% / 55% |
| 55.5 | 12h | 51 (35) | 39% / 88% | 18% / 84% | 28% / 63% |
(FA-ratio = share of alerts that were false.) Plain reading: for >35.5 at 6–12h counts (67–99 events) support a modest conclusion — **frozen keeps persistence's hit rate (48% vs 54% at 3h, 46% vs 45% at 6h, 52% vs 52% at 12h) while cutting the number of false alarms by ~60–66%** (e.g. 198→68 at 12h). For >55.5 (25–51 events, 23–35 site-days) and 1h/3h counts are too small to conclude anything about hit rates; the frozen model there trades hit rate for fewer false alarms (hit rate lower than persistence at 3h). **Onset detection overall is weak: roughly half of onsets are caught with >55% of alerts false.** Not a demonstrated alerting capability; do not claim it.

## e) Uncertainty
Block bootstrap resampling site-day clusters (site × issue date; 2000 reps; ~700 clusters). It accounts for within-site-day correlation but not for cross-site spatial correlation within a day (one event, one weather system) — CIs are therefore somewhat optimistic; the independent 2021 replication is the stronger evidence.

## f) Unit check — HRRR MASSDEN as stored vs observed PM2.5 (`outputs/unit_check.png`, full table in outputs/confirm_tables.md)
| window | all rows: stored median / obs median | median ratio stored/obs | after ×scale | low-smoke sites (obs p90<15) ratio |
|---|---|---|---|---|
| 2021-08 | 3.8 / 9.9 µg/m³ | 0.35 | ×1 | 0.15 |
| 2022-09 | 7.6e-10 / 8.6 | 9e-11 | ×1e9 → 0.09 | 0.05 |
2021 stored values already track observations (ratio rising from 0.03 at obs 2–5 to 0.6–0.8 at obs >25, i.e. µg/m³ with HRRR low-biased in light smoke). 2022 stored values are ~1e-9 of obs, i.e. true kg/m³. Probes on single dates bracket the change between 2021-12-15 (µg/m³) and 2022-01-15 (kg/m³). **Any multi-year backfill must normalise per file.** After normalisation 2022 ratios sit in the same range as 2021 (0.6 at obs 25–50; 0.5 at 50–100), still HRRR-low in light smoke.

## Caveats
1. Two events, one region (CA/OR/WA), two summers' worth of one season; Sept 2022 is milder/shorter than Aug 2021. Not yet tested on another year, region, or a non-fire period.
2. The unit-handling deviation (decided after a first-pass failure; see disclosure). Everything else frozen.
3. Onset results are thin and operating points weak (see d).
4. Bootstrap CIs ignore cross-site correlation. Training uses a single 14-day window; model quality at longer horizons or other regimes unknown.
5. 21 of the 50 test sites were also in the 2021 training set; this is out-of-time, not strictly out-of-site (the per-site and Phase 0 site-fold results cover that). The Phase 0 site-fold CV (replicated above) covers out-of-site.
6. Persistence is evaluated with obs at issue−1h (honest); HPBL still omitted; AirNow values are preliminary.

## Cost (Phase 0b)
Download ≈1.49 GB of the new 2 GB cap (HRRR 1.43 GB for 224 files; AirNow 2022 ≈54 MB; unit probes ≈6 MB). data/ is 1.6 GB on disk incl. both windows; nothing deleted. Fit+CV ≈ 85 s, evaluation ≈ 1–2 min; peak RSS well under 1 GB.

## Appendix — first pass without unit normalisation (as-frozen, kept for transparency; `outputs/uncorrected_units/`)
Pinball persistence / frozen / lag-only: 3h 2.059 / 2.161 / 1.873; 6h 2.930 / 2.924 / 2.597; 12h 3.847 / 3.734 / 3.373. Coverage frozen 73.9/72.8/69.0%. Frozen was *worse* than lag-only everywhere because its HRRR inputs were out of distribution; lag-only (which never touches HRRR) is identical in both passes.


---
# PHASE 0c — Clean confirmation (train 2021-08 → test 2023-08, frozen pipeline untouched)

**Window**: 2023-08-17 → 08-31 (56 runs × 4 leads = 224 files, 0 missing), CA/OR/WA, 50 AirNow permanent sites (CA 22 / WA 16 / OR 12). Chosen from observed exceedance only (peak 20% of monitors >35.5 on Aug 20–22; rejected Jul–Aug 2024: ≤3% on any sampled day). Window base rates: 12.1% >35.5, 8.6% >55.5 (a little smokier than 2022, far milder than 2021).
**No changes** to model, features, hyperparameters, unit logic or criteria; only path/tag parametrisation of the scripts. Outputs: `outputs/confirm_tables_2023.md`, `reliability_new_2023_*.png`, `unit_check_2023.png`, `unit_sanity_0c.txt`.

## Verdict (same criteria as 0b)
| Criterion | Result | Detail |
|---|---|---|
| C1 beats persistence at 3/6/12h, CI < 0 | **PASS** | Δ pinball −0.38 [−0.48,−0.29], −0.76 [−0.92,−0.59], −1.55 [−1.93,−1.25] µg/m³ |
| C2 80% coverage in 70–90% | **PASS** | 76.5%, 76.2%, 74.6% |
| C3 HRRR features beat lag-only at 6h and/or 12h, CI < 0 | **PASS** | 6h −0.48 [−0.61,−0.36] (−15%); 12h −0.99 [−1.24,−0.79] (−22%); also 3h −0.23 [−0.31,−0.16], 1h −0.09 [−0.13,−0.05] |

## Pinball (µg/m³, mean over q10/q50/q90), n≈2,780/lead, site-day block-bootstrap (≈699 clusters, 2000 reps)
| lead | persistence | lag-only | **frozen** | HRRR-linear | frozen−persist [95% CI] | frozen cov80 |
|---|---|---|---|---|---|---|
| 1h | 1.519 | 1.412 | **1.325** | 4.266 | −0.19 [−0.24,−0.15] | 76.2% |
| 3h | 2.575 | 2.425 | **2.192** | 4.360 | −0.38 [−0.48,−0.29] | 76.5% |
| 6h | 3.570 | 3.294 | **2.811** | 4.322 | −0.76 [−0.92,−0.59] | 76.2% |
| 12h | 5.001 | 4.440 | **3.447** | 4.460 | −1.55 [−1.93,−1.25] | 74.6% |
Gain over persistence 13% / 15% / 21% / 31% at 1/3/6/12h; lag-only alone also beats persistence at every lead (CIs exclude 0). Three-window pattern is now consistent: lag-only gives a modest, stable gain; HRRR's increment grows with lead (3h→12h: −7…−22% vs lag-only).

## Robustness
- Worst-error site: 410330036 (OR; frozen pinball 26.4 vs median site 1.4). Excluding it: frozen−persistence −0.33/−0.70/−1.39 and frozen−lag-only −0.19/−0.42/−0.85 at 3/6/12h, all CIs exclude 0; coverage 76.6/76.6/75.1%.
- Per-site (leads 3/6/12 pooled): frozen beats persistence at 49/50 sites and lag-only at 47/50 (table in `outputs/confirm_tables_2023.md`). Log1p-scale pinball conclusions identical.

## Exceedance and onset (events = last obs < thr at issue and ≥ thr at lead)
Brier skill vs persistence (frozen / lag-only): >35.5: 3h +0.21/+0.07, 6h +0.31/+0.10, 12h +0.42/+0.12; >55.5: 3h +0.21/+0.05, 6h +0.28/+0.06, 12h +0.36/+0.08. Reliability for >35.5 (`outputs/reliability_new_2023_35.5.png`): frozen tracks the diagonal at 3–12h; persistence is clearly under-forecasting in mid/high bins.
Onset at P≥0.2 (hit rate / share of alerts that were false; events (site-days)):
| thr | lead | events | persistence | lag-only | **frozen** |
|---|---|---|---|---|---|
| 35.5 | 3h | 67 (64) | 48% / 73% | 45% / 65% | 51% / 54% |
| 35.5 | 6h | 85 (78) | 38% / 80% | 38% / 73% | 52% / 53% |
| 35.5 | 12h | 114 (83) | 34% / 84% | 33% / 79% | **61% / 47%** |
| 55.5 | 3h | 39 (38) | 26% / 79% | 26% / 74% | 38% / 55% |
| 55.5 | 6h | 52 (49) | 25% / 80% | 17% / 80% | 38% / 60% |
| 55.5 | 12h | 78 (60) | 31% / 78% | 19% / 71% | 49% / 50% |
At P≥0.5 the frozen model rarely alerts (hit rate 8–25%, very few false alarms). Counts are adequate (≥67 events at 35.5, ≥39 at 55.5, ≥38 site-days) for a directional conclusion: **in 2023 the frozen model beats persistence on both hit rate and false-alarm share at P≥0.2** — better than in 2022, where hit rate merely matched. Still: ~half of alerts are false, and at 1h/3h>55.5 counts are small. This remains a probabilistic-nowcast result, not a validated alerting product.

## Unit-correction sanity check (spike/unit_sanity_0c.py)
- The 0b rule is magnitude-based per file (max < 0.01 ⇒ ×1e9), not a date boundary. Firing by year: **2021: 0/224, 2022: 224/224, 2023: 224/224** — exactly the expected pattern. Stored 2023 maxima 1.9e-7…5.6e-6 vs smallest µg/m³-regime max 6.7e2: the rule's decision gap is ≈8 orders of magnitude; no file was ambiguous.
- Sentinel: site 060270002 (obs p90 3.5, max 5.3 µg/m³; 53 clear-day rows with obs<5): stored HRRR median 2.9e-10 → corrected **median 0.29, p95 0.67, max 1.06 µg/m³** (obs median 2.5): plausible and HRRR-low as in earlier windows. Across the 4 sites with obs p90<8 (192 clear rows): corrected median 0.40, p95 4.1, **0.0% above 20 µg/m³**. Window-wide corrected median 2.6, p99 261, max 2,034 (obs max 586; plume-core overshoot in the model grid cell, not a unit problem).

## Red flags / caveats
1. **No failure to report**; all three criteria passed with the frozen pipeline. Three windows now (2021-08, 2022-09, 2023-08), all CA/OR/WA late-summer wildfire smoke. No non-fire, winter, or other-region test.
2. Coverage of the nominal 80% interval is consistently ~75–77% (slightly under-dispersed in all three windows) — inside the 70–90% criterion but a calibration item for Phase 1.
3. The 2023 window, like 2022, is milder than 2021; the 2021 training window has more extreme smoke. Frozen model still generalises.
4. Bootstrap CIs resample site-days and ignore cross-site correlation (CIs somewhat optimistic); 20 of the 50 test sites were also in the 2021 training set (out-of-time, not strictly out-of-site; see Phase 0 CV for out-of-site).
5. Download: 1.619 GB total (cap was 1.5 GB; the cap tripped with 11 files missing, you approved ~+75 MB; HRRR ≈1.58 GB incl. one retried file, AirNow 29 MB + 12 MB scans). Disk ≈ 2.4 GB data/.
