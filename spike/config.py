import os
TAG = os.environ.get("PLUME_TAG", "2021")        # "2021" = Phase 0 window, "2022" = Phase 0b confirmation window
_W = {"2021": (("2021-08-06T00", "2021-08-19T18"), ("2021-08-05", "2021-08-20")),
      "2022": (("2022-09-06T00", "2022-09-19T18"), ("2022-09-05", "2022-09-20")),
      "2023": (("2023-08-17T00", "2023-08-30T18"), ("2023-08-16", "2023-08-31"))}   # 2022 span confirmed in NOTES
WINDOW, OBS_RANGE = _W[TAG]
SUF = "" if TAG == "2021" else f"_{TAG}"          # file suffix; Phase-0 paths are unchanged
THRESHOLDS = [35.5, 55.5]            # PM2.5 ug/m3: AQI USG and Unhealthy lower bounds (EPA, unchanged by 2024 revision)
LEADS = [1, 3, 6, 12]
QLEVELS = [0.02, 0.05, 0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8, 0.9, 0.95, 0.98]
HEADLINE_Q = [0.1, 0.5, 0.9]
N_TIME_BLOCKS, N_SITE_FOLDS, EMBARGO_H = 4, 5, 24
SEED = 0
