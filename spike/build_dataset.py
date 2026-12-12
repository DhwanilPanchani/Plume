"""Build (issue time, lead, site) feature table -> data/dataset.parquet. Obs features use stamps <= issue-1h only."""
import sys, numpy as np, pandas as pd, pathlib
from scipy.spatial import cKDTree
sys.path.insert(0, "spike"); import airnow, config as C
sites = pd.read_csv(f"data/sites{C.SUF}.csv", dtype={"site": str})
obs = airnow.window(*C.OBS_RANGE).pivot(index="time", columns="site", values="pm25").reindex(columns=sites.site)
obs = obs.reindex(pd.date_range(obs.index.min(), obs.index.max(), freq="h"))
runs = pd.date_range(*C.WINDOW, freq="6h")

# grid index of each site (grid identical across files)
g0 = np.load(sorted(pathlib.Path("data/hrrr_crop").glob("*.npz"))[0])
tree = cKDTree(np.c_[g0["lat"].ravel(), g0["lon"].ravel()]); _, flat = tree.query(np.c_[sites.lat, sites.lon])
ij = np.array(np.unravel_index(flat, g0["lat"].shape)).T
def nb(a, i, j, f):   # 3x3 neighbourhood stat at site
    return np.array([f(a[y-1:y+2, x-1:x+2]) for y, x in zip(i, j)])

def obs_at(t, k):  # obs stamped t-k hours as seen from issue t0=t (k>=1)
    return obs.reindex([t - pd.Timedelta(hours=k)]).iloc[0].values
rows = []
for t0 in runs:
    lags = {f"obs_l{k}": obs_at(t0, k) for k in (1, 2, 3, 6, 12, 24)}
    hist = obs.loc[t0 - pd.Timedelta(hours=24): t0 - pd.Timedelta(hours=1)]
    lags["obs_mean24"] = hist.mean().values; lags["obs_max24"] = hist.max().values
    lags["obs_last6"] = obs.loc[t0 - pd.Timedelta(hours=6): t0 - pd.Timedelta(hours=1)].ffill().iloc[-1].values  # last seen in 6h
    for L in C.LEADS:
        p = pathlib.Path(f"data/hrrr_crop/{t0:%Y%m%d%H}_f{L:02d}.npz")
        if not p.exists(): continue
        z = dict(np.load(p)); i, j = ij[:, 0], ij[:, 1]
        # MASSDEN storage units changed between 2021-12-15 and 2022-01-15 in the HRRR archive: <=2021 values are ug/m3,
        # >=2022 are true kg/m3 (see REPORT unit check). Normalise to ug/m3; gap in magnitudes is ~10 orders so the rule is unambiguous.
        scale = 1e9 if z["smoke_sfc"].max() < 1e-2 else 1.0; stored = z["smoke_sfc"][i, j].copy(); z["smoke_sfc"] = z["smoke_sfc"] * scale
        valid = t0 + pd.Timedelta(hours=L)
        d = pd.DataFrame({"site": sites.site, "issue": t0, "lead": L, "valid": valid,
            "y": obs.reindex([valid]).iloc[0].values if valid in obs.index else np.nan,
            "h_sfc_stored": stored, "unit_scale": scale, "h_sfc": z["smoke_sfc"][i, j], "h_sfc_mean3": nb(z["smoke_sfc"], i, j, np.mean), "h_sfc_max3": nb(z["smoke_sfc"], i, j, np.max),
            "h_col": z["smoke_col"][i, j] * 1e6, "u10": z["u10"][i, j], "v10": z["v10"][i, j], **lags})
        d["wspd"] = np.hypot(d.u10, d.v10)
        lt = (valid.hour + sites.lon.values / 15.0) % 24                      # local solar hour at valid time
        d["hr_sin"], d["hr_cos"] = np.sin(2*np.pi*lt/24), np.cos(2*np.pi*lt/24)
        rows.append(d)
df = pd.concat(rows, ignore_index=True)
df.to_parquet(f"data/dataset{C.SUF}.parquet"); print(df.shape, df.issue.nunique(), "runs;", df.y.notna().mean().round(3), "target coverage")
