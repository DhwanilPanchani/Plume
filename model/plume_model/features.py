"""Feature assembly shared by training, serving and backtests (one implementation = no train/serve skew).

Leakage rule (as in the spike): observation stamps are hour-START UTC; at issue time t0 the latest completed hour is
stamped t0-1h, so every observation feature uses stamps <= t0-1h. The target is the observation stamped t0+lead.
"""
import numpy as np, pandas as pd
from .config import LAG_FEATS

def obs_wide(obs: pd.DataFrame) -> pd.DataFrame:
    """obs(site_id, ts, pm25) -> hourly wide frame (time x site), NaN where missing."""
    o = obs.copy(); o["ts"] = pd.to_datetime(o.ts, utc=True)
    w = o.pivot_table(index="ts", columns="site_id", values="pm25", aggfunc="mean")
    full = pd.date_range(w.index.min().floor("h") - pd.Timedelta(hours=24), w.index.max().ceil("h"), freq="h", tz="UTC")
    return w.reindex(full)

def lag_table(w: pd.DataFrame, run_times) -> pd.DataFrame:
    """Observation features for every (site, run_ts)."""
    rows = []
    for t0 in pd.DatetimeIndex(run_times).unique():
        f = {"run_ts": t0}
        base = {k: w.reindex([t0 - pd.Timedelta(hours=k)]).iloc[0] for k in (1, 2, 3, 6, 12, 24)}
        hist = w.loc[t0 - pd.Timedelta(hours=24): t0 - pd.Timedelta(hours=1)]
        last6 = w.loc[t0 - pd.Timedelta(hours=6): t0 - pd.Timedelta(hours=1)].ffill()
        d = pd.DataFrame({f"obs_l{k}": v for k, v in base.items()})
        d["obs_mean24"], d["obs_max24"] = hist.mean(), hist.max()
        d["obs_last6"] = last6.iloc[-1] if len(last6) else np.nan
        d["site_id"] = d.index; d["run_ts"] = t0
        rows.append(d.reset_index(drop=True))
    return pd.concat(rows, ignore_index=True) if rows else pd.DataFrame(columns=["site_id", "run_ts", *LAG_FEATS])

def build_frame(feat: pd.DataFrame, obs: pd.DataFrame, with_target: bool) -> pd.DataFrame:
    """feat: site_id, run_ts, lead_h, smoke_sfc, smoke_sfc_mean3, smoke_sfc_max3, smoke_col, wind_u, wind_v, lon (and anything else, passed through).
    Returns one row per (site, run, lead) with all model features (+ y if with_target)."""
    f = feat.copy(); f["run_ts"] = pd.to_datetime(f.run_ts, utc=True)
    f = f.rename(columns={"smoke_sfc": "h_sfc", "smoke_sfc_mean3": "h_sfc_mean3", "smoke_sfc_max3": "h_sfc_max3", "smoke_col": "h_col", "wind_u": "u10", "wind_v": "v10", "lead_h": "lead"})
    f["wspd"] = np.hypot(f.u10, f.v10)
    f["valid"] = f.run_ts + pd.to_timedelta(f.lead, unit="h")
    lt = (f.valid.dt.hour + f.lon.astype(float) / 15.0) % 24                      # local solar hour at valid time
    f["hr_sin"], f["hr_cos"] = np.sin(2 * np.pi * lt / 24), np.cos(2 * np.pi * lt / 24)
    w = obs_wide(obs)
    f = f.merge(lag_table(w, f.run_ts.unique()), on=["site_id", "run_ts"], how="left")
    if with_target:
        long = w.stack(future_stack=True).rename("y").reset_index(); long.columns = ["valid", "site_id", "y"]
        f = f.merge(long, on=["valid", "site_id"], how="left")
    return f
