"""Synthetic smoke-like data generator for tests (AR(1) log-PM2.5 with episodic plumes; HRRR feature = noisy, biased-low view of truth)."""
import numpy as np, pandas as pd

def make(n_sites=8, days=30, seed=0, start="2023-08-01"):
    rng = np.random.default_rng(seed)
    hours = pd.date_range(start, periods=days * 24 + 30, freq="h", tz="UTC")
    obs_rows, truth = [], {}
    for s in range(1, n_sites + 1):
        x = np.zeros(len(hours)); x[0] = 2.0
        plume = np.maximum(0, np.sin(np.arange(len(hours)) / 70.0 + s)) * 2.5
        for i in range(1, len(hours)): x[i] = 0.9 * x[i - 1] + 0.1 * (1.5 + plume[i]) + rng.normal(0, 0.18)
        pm = np.expm1(x).clip(0)
        truth[s] = pd.Series(pm, index=hours)
        obs_rows += [(s, t, v) for t, v in zip(hours, pm)]
    obs = pd.DataFrame(obs_rows, columns=["site_id", "ts", "pm25"])
    runs = pd.date_range(start, periods=days * 4, freq="6h", tz="UTC")
    rows = []
    for s in range(1, n_sites + 1):
        for t0 in runs:
            for L in (1, 3, 6, 12):
                v = truth[s].get(t0 + pd.Timedelta(hours=L), np.nan)
                h = max(0.0, v * 0.5 * np.exp(rng.normal(0, 0.4)))
                rows.append(dict(site_id=s, run_ts=t0, lead_h=L, smoke_sfc=h, smoke_sfc_mean3=h * 0.9, smoke_sfc_max3=h * 1.2, smoke_col=h * 3,
                                 wind_u=rng.normal(2, 1), wind_v=rng.normal(0, 1), lon=-121.0 + s * 0.1))
    return pd.DataFrame(rows), obs
