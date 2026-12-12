# Phase 0 notes — decisions & assumptions (written BEFORE modelling results)

## Choices
- **Region**: CA + OR + WA (AirNow bbox -125,32,-114,49, then filtered to AQS state FIPS 06/41/53).
- **Window**: 2021-08-06 00Z → 2021-08-20 00Z (14 days). HRRR runs issued every 6h (00/06/12/18Z), 56 runs,
  leads f01/f03/f06/f12 → 224 files. Chosen from a scan of AirNow regional PM2.5 (2021-08 and 2022-09):
  in Aug 2021 12–33% of CA/OR/WA monitors were >35.5 µg/m³ on scanned days (Dixie/Monument/Caldor-era smoke).
  HRRR-Smoke (MASSDEN, COLMD) verified present in the 2021-08 wrfsfc archive (AWS open-data bucket noaa-hrrr-bdp-pds).
- **Sites**: 50 of 163 permanent AirNow PM2.5 monitors with ≥95% hourly completeness in the window, picked by
  farthest-point sampling (spatial spread). PurpleAir excluded (licensing unverified).
- **Obs source**: AirNow API `/aq/data` (hourly PM2.5, monitorType=0 permanent). Data are *preliminary / unvalidated*.
- **HRRR fields**: MASSDEN 8 m (near-surface smoke), COLMD (column smoke), UGRD/VGRD 10 m.
- **Deviation**: HPBL (boundary-layer height) NOT downloaded. All 5 fields = ~9.5 MB/file → ~2.1 GB, over the 2 GB cap.
  Dropping HPBL (3 MB/file, the largest) keeps total ≈1.6 GB. Reconsider in Phase 1 if budget allows.
- **Units**: GRIB label says kg/m³ but MASSDEN values are already µg/m³ (surface background ≈0.7, plume cores >1000);
  checked against observations in REPORT. COLMD stored in kg/m²; converted to mg/m² (×1e6).

## Leakage rules
- Observation stamp = start of hour (AirNow UTC). At issue time t0 the latest *completed* hour is stamp t0-1h, so
  all obs features use stamps ≤ t0-1h. Target = obs stamped t0+lead (assumption: HRRR valid time ≈ hour start).
- Persistence baseline = obs(t0-1h) (so effective gap is lead+1h; this is the honest operational persistence).
- CV: 4 contiguous **time blocks** × 5 **site folds** (test = held-out sites inside one time block; training = other
  sites AND other time blocks, with a 24 h embargo either side of the test block on issue time). Baseline
  residual-quantile calibration fitted on the same training rows only.
- Last time block (forward-only: all training data earlier) reported separately as a robustness check.

## Models
- Baselines emit quantiles as point forecast + empirical quantiles of training log-residuals:
  (1) persistence, (2) linear fit log1p(y) ~ log1p(HRRR smoke_sfc). Same output type as the model → fair pinball/coverage.
- LightGBM quantile on log1p(PM2.5) (quantiles are invariant to monotone transforms), one model per (lead, quantile level),
  levels {.02,.05,.1,.2,…,.9,.95,.98}; q10/q50/q90 are headline, full set → CDF → P(PM2.5 > threshold).
- Thresholds (configurable, config in spike/config.py): 35.5 (USG) and 55.5 (Unhealthy). EPA 2024 PM2.5 AQI revision
  (effective 2024-05-06) lowered Good to ≤9.0 and the Very Unhealthy/Hazardous breakpoints; USG at 35.5 and
  Unhealthy at 55.5 are unchanged (confirmed from a state agency table citing the EPA rule; EPA fact sheet was not fetched).

## PREDECLARED GO CRITERIA (fixed before looking at any model result)
Primary metric = mean pinball loss over quantiles {0.1, 0.5, 0.9} in µg/m³, pooled over all held-out (site, time) rows.
**GO** iff, at EVERY lead in {3h, 6h, 12h}:
  1. LightGBM pinball < persistence pinball AND < HRRR-linear pinball, and
  2. LightGBM 80% interval (q10–q90) empirical coverage ∈ [70%, 90%].
Otherwise: **NO-GO** if the model fails to beat a baseline at ≥2 of the 3 leads; **PIVOT** if it fails otherwise
(e.g. beats baselines but is miscalibrated, or wins at some leads only). A paired site-bootstrap CI on the pinball
difference is reported as context but does not change the verdict.

---
# Phase 0b — FROZEN SPEC (written 2026-12-11 BEFORE any 2022 data was touched; do not edit below this line)

## Frozen model ("frozen" = `lightgbm_resid` from Phase 0, spike/models.py)
- Target: log1p(PM2.5 at valid time) − log1p(last obs seen ≤ issue−1h, `obs_last6`); prediction = base + predicted log-ratio, expm1, sorted, clipped ≥0.
- Features (18): h_sfc, h_sfc_mean3, h_sfc_max3, h_col, u10, v10, wspd, hr_sin, hr_cos, obs_l1, obs_l2, obs_l3, obs_l6, obs_l12, obs_l24, obs_mean24, obs_max24, obs_last6.
- LightGBM quantile, one model per (lead, level), levels {.02,.05,.1,.2,.3,.4,.5,.6,.7,.8,.9,.95,.98}; n_estimators=150, learning_rate=0.05, num_leaves=8, min_child_samples=20, subsample=0.8 (freq 1), colsample_bytree=0.8, seed 0. NO tuning on the new window.
- Lag-only ablation = identical, minus the 7 HRRR features (h_sfc, h_sfc_mean3, h_sfc_max3, h_col, u10, v10, wspd); hr_sin/hr_cos kept.
- Baselines (as Phase 0): persistence and HRRR-linear, point + empirical training log-residual quantiles.
- Train = Phase-0 window (2021-08-06…20, all 50 sites, all rows). Test = new window, all its rows. Baseline residual quantiles and HRRR-linear fitted on the training window only.
- Primary metric: mean pinball over q10/q50/q90 in µg/m³ (also pinball on log1p scale as scale-free check).
- Window choice rule: a 14-day span around the Sept-2022 PNW event picked using observed exceedance fractions only (no model output).
- Bootstrap: block bootstrap, resampling site-day clusters (site × UTC issue date), 2000 reps, 95% percentile CI.
- Onset events: obs_last6 < threshold at issue AND y ≥ threshold at the lead. Alert if P(exceed) ≥ 0.5 (also reported at 0.2). "Too few events" = fewer than ~30 events or fewer than ~10 distinct site-days at a lead → stated as inconclusive.
- Thresholds 35.5 / 55.5 µg/m³ (EPA PM2.5 AQI USG and Unhealthy lower bounds; unchanged by the 2024 revision).

## PASS criteria (new window, out-of-time)
 C1. Frozen model pinball < persistence pinball at leads 3, 6 AND 12h, each with the 95% site-day-bootstrap CI of the difference entirely below 0.
     FAIL if the point estimate is ≥ 0 at any of them; INCONCLUSIVE if points are < 0 but a CI includes 0.
 C2. Frozen model 80% (q10–q90) coverage within 70–90% at leads 3, 6 and 12h.
 C3. HRRR features help: frozen pinball < lag-only pinball at 6h and/or 12h with CI of the difference entirely below 0.
     FAIL if both point estimates ≥ 0; INCONCLUSIVE if some point < 0 but no CI excludes 0.
 If C3 fails, the pitch shifts to "calibrated sensor-based nowcasts" (decision is the user's, in chat).

---
# Phase 0b — POST-FREEZE RECORD (frozen spec above is unchanged)
- **Window used**: 2022-09-06 00Z … 2022-09-20 (56 runs × 4 leads, 224 files, 0 failures). Chosen from observed regional exceedance only:
  daily share of monitors >35.5 µg/m³ peaked at 23% (Sep 11–13), elevated Sep 9–14; HRRR archive available and complete. A milder, shorter event than Aug 2021 (window-wide exceedance 8.7% >35.5, 3.8% >55.5).
- **Sites**: 50 AirNow permanent monitors chosen with the same rule (CA 20 / WA 16 / OR 14); `data/sites_2022.csv`.
- **DEVIATION (data fix, not model change)**: HRRR MASSDEN storage units differ between archive eras. ≤2021-12-15 values are µg/m³ (despite the kg/m³ label);
  ≥2022-01-15 values are true kg/m³ (probes: 2021-12-15 µg/m³-scale; 2022-01-15, 02-15, 03-15, 06-15, 08-15 kg/m³-scale). First pass fed the 2022 values as stored (features ≈1e-9 → out-of-distribution);
  that run is kept in outputs/uncorrected_units/ and reported as an appendix. Fix: `build_dataset.py` multiplies smoke_sfc by 1e9 when a file's max < 1e-2 (observed gap: µg/m³ files max ≥ 25, kg/m³ files max ≤ 4e-6).
  2021 features verified bit-identical after the change. Phase 0 spec already required "smoke density in µg/m³". Model, hyperparameters, features and criteria untouched. COLMD scale is consistent across windows.
- Criteria C1–C3 evaluated exactly as declared, on the unit-normalised data (the primary result).
- Bookkeeping: separate download ledger `data/download_ledger_0b.json` (HRRR 1.43 GB + probes); 2022 AirNow API pulls (~54 MB) landed in the old ledger.

---
# Phase 0c — CLEAN CONFIRMATION (declared before any 2023 HRRR/model data was touched)
- **Rule**: frozen Phase-0b pipeline, byte-for-byte on model/features/hyperparameters/unit-fix logic. Train = 2021-08 window (as in 0b), test = new window. Only data-path parametrisation changed in scripts. Anything odd is reported, not fixed.
- **Window chosen: 2023-08-17 00Z → 2023-08-31 (issues 08-17 00Z … 08-30 18Z), CA/OR/WA.** Different year from both prior windows. Chosen from AirNow observed exceedance only (one-hour-per-day scan, 2-day stride):
  share of monitors >35.5 at 01Z: 7% (Aug 18), **20% (Aug 20), 19% (Aug 22)**, 5–7% (Aug 26–30) — the Aug 2023 eastern-WA/OR fire smoke event. Rejected: Jul–Aug 2024 (never >3% of monitors on any sampled day: Park Fire smoke was local), Sep 2023 (≤6%).
  Caveat: this is a *milder, shorter* event than Aug 2021 (similar to Sep 2022), so onset/exceedance event counts will be modest.
- **Cap**: 1.5 GB (own ledger `data/download_ledger_0c.json`, guard PLUME_CAP=1.5e9; scan already used ≈12 MB). Stop and ask if hit.
- **Criteria**: identical to 0b C1–C3 (frozen spec above). Unit-fix: the Phase-0b rule is MAGNITUDE-based per file (smoke_sfc max < 0.01 ⇒ ×1e9), not date-boundary-based; 0c reports how many files it fired on and checks consistency with the 2021-12-15 / 2022-01-15 bracket.

- **0c outcome**: cap tripped at 1.538 GB with 11 files missing; user approved raising to ~1.62 GB; final 1.619 GB. Verdict PASS/PASS/PASS (see REPORT). Unit rule fired 0/224 (2021), 224/224 (2022), 224/224 (2023).
