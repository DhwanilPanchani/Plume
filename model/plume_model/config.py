"""Frozen model spec (Phase 0b/0c). Do not tune here without a new, declared experiment."""
import numpy as np

QLEVELS = [0.02, 0.05, 0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8, 0.9, 0.95, 0.98]
HEADLINE_Q = [0.1, 0.5, 0.9]
LEADS = [1, 3, 6, 12]
THRESHOLDS = [35.5, 55.5]          # ug/m3: EPA AQI USG and Unhealthy lower bounds (unchanged by the 2024 revision)
HRRR_FEATS = ["h_sfc", "h_sfc_mean3", "h_sfc_max3", "h_col", "u10", "v10", "wspd"]
LAG_FEATS = ["obs_l1", "obs_l2", "obs_l3", "obs_l6", "obs_l12", "obs_l24", "obs_mean24", "obs_max24", "obs_last6"]
TIME_FEATS = ["hr_sin", "hr_cos"]
FEATS = HRRR_FEATS + TIME_FEATS + LAG_FEATS                 # 18 features, same order as the spike
LAGONLY = TIME_FEATS + LAG_FEATS
LGBM_PARAMS = dict(objective="quantile", n_estimators=150, learning_rate=0.05, num_leaves=8, min_child_samples=20,
                   subsample=0.8, subsample_freq=1, colsample_bytree=0.8, n_jobs=4, verbose=-1, random_state=0)
CLEAR_FILL_HOURS = 6                                          # obs_last6 = last value seen within 6 h before issue

def lg(x):
    return np.log1p(np.clip(x, 0, None))
