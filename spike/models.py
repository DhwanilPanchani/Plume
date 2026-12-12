"""Blocked-time x held-out-site CV; persistence / HRRR-linear / LightGBM quantile. Writes outputs/preds.parquet."""
import sys, time, resource, warnings, numpy as np, pandas as pd, lightgbm as lgb
from sklearn.linear_model import LinearRegression
sys.path.insert(0, "spike"); import config as C
warnings.filterwarnings("ignore")
t_start = time.time()
df = pd.read_parquet("data/dataset.parquet")
df["obs_l1f"] = df.obs_last6                      # last observed within 6h before issue (<= issue-1h)
df = df.dropna(subset=["y", "obs_l1f", "h_sfc"]).reset_index(drop=True)
FEATS = ["h_sfc", "h_sfc_mean3", "h_sfc_max3", "h_col", "u10", "v10", "wspd", "hr_sin", "hr_cos",
         "obs_l1", "obs_l2", "obs_l3", "obs_l6", "obs_l12", "obs_l24", "obs_mean24", "obs_max24", "obs_last6"]
lg = lambda x: np.log1p(np.clip(x, 0, None))
rng = np.random.default_rng(C.SEED)
sites = np.array(sorted(df.site.unique())); fold_of = dict(zip(sites, rng.permutation(len(sites)) % C.N_SITE_FOLDS))
df["sfold"] = df.site.map(fold_of)
edges = pd.date_range(df.issue.min(), df.issue.max() + pd.Timedelta(hours=6), periods=C.N_TIME_BLOCKS + 1)
df["tblock"] = np.clip(np.searchsorted(edges, df.issue, side="right") - 1, 0, C.N_TIME_BLOCKS - 1)

def resid_q(y, p):  # empirical quantiles of log-residuals
    return np.quantile(lg(y) - lg(p), C.QLEVELS)

out = []
for L in C.LEADS:
    d = df[df.lead == L]
    for b in range(C.N_TIME_BLOCKS):
        lo, hi = edges[b] - pd.Timedelta(hours=C.EMBARGO_H), edges[b + 1] + pd.Timedelta(hours=C.EMBARGO_H)
        for k in range(C.N_SITE_FOLDS):
            te = d[(d.tblock == b) & (d.sfold == k)]
            tr = d[(d.sfold != k) & ((d.issue < lo) | (d.issue >= hi))]
            if len(te) == 0 or len(tr) < 100: continue
            P = {}
            # 1) persistence + residual quantiles
            P["persistence"] = lg(te.obs_l1f.values)[:, None] + resid_q(tr.y, tr.obs_l1f)[None]
            # 2) HRRR-Smoke simple linear fit in log space + residual quantiles
            lr = LinearRegression().fit(lg(tr[["h_sfc"]].values), lg(tr.y.values))
            r = lg(tr.y.values) - lr.predict(lg(tr[["h_sfc"]].values))
            P["hrrr_linear"] = lr.predict(lg(te[["h_sfc"]].values))[:, None] + np.quantile(r, C.QLEVELS)[None]
            # 3) LightGBM quantile models
            Q = np.zeros((len(te), len(C.QLEVELS)))
            for qi, q in enumerate(C.QLEVELS):
                m = lgb.LGBMRegressor(objective="quantile", alpha=q, n_estimators=150, learning_rate=0.05, num_leaves=8,
                                      min_child_samples=20, subsample=0.8, subsample_freq=1, colsample_bytree=0.8,
                                      n_jobs=4, verbose=-1, random_state=C.SEED)
                Q[:, qi] = m.fit(tr[FEATS], lg(tr.y.values)).predict(te[FEATS])
            P["lightgbm"] = Q
            # POST-HOC exploratory variant (added after seeing the primary result; not part of the GO rule):
            # predict log-ratio to last observation, so predictions can extrapolate beyond the training range
            base_tr, base_te = lg(tr.obs_l1f.values), lg(te.obs_l1f.values)
            Q2 = np.zeros_like(Q)
            for qi, q in enumerate(C.QLEVELS):
                m = lgb.LGBMRegressor(objective="quantile", alpha=q, n_estimators=150, learning_rate=0.05, num_leaves=8,
                                      min_child_samples=20, subsample=0.8, subsample_freq=1, colsample_bytree=0.8,
                                      n_jobs=4, verbose=-1, random_state=C.SEED)
                Q2[:, qi] = base_te + m.fit(tr[FEATS], lg(tr.y.values) - base_tr).predict(te[FEATS])
            P["lightgbm_resid"] = Q2
            for name, M in P.items():
                M = np.sort(np.expm1(M), axis=1).clip(min=0)                       # back to ug/m3, no crossing
                o = te[["site", "issue", "valid", "lead", "y", "tblock", "sfold"]].copy(); o["model"] = name
                for qi, q in enumerate(C.QLEVELS): o[f"q{q}"] = M[:, qi]
                out.append(o)
res = pd.concat(out, ignore_index=True); res.to_parquet("outputs/preds.parquet")
print(res.groupby(["lead", "model"]).size().unstack())
print(f"cv runtime {time.time()-t_start:.0f}s  peak RSS {resource.getrusage(resource.RUSAGE_SELF).ru_maxrss/2**30:.2f} GB")
open("outputs/cv_stats.txt", "w").write(f"{time.time()-t_start:.0f} {resource.getrusage(resource.RUSAGE_SELF).ru_maxrss/2**30:.3f}")
