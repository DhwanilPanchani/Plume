"""Phase 0b: train on 2021 window, predict 2022 window (frozen log-ratio LightGBM, lag-only ablation, baselines);
also lag-only ablation under the Phase-0 site x time CV. Writes outputs/new_preds.parquet, outputs/old_lagonly.parquet."""
import sys, numpy as np, pandas as pd, lightgbm as lgb, warnings
from sklearn.linear_model import LinearRegression
sys.path.insert(0, "spike"); import config as C
warnings.filterwarnings("ignore")
HRRR = ["h_sfc", "h_sfc_mean3", "h_sfc_max3", "h_col", "u10", "v10", "wspd"]
FEATS = HRRR + ["hr_sin", "hr_cos", "obs_l1", "obs_l2", "obs_l3", "obs_l6", "obs_l12", "obs_l24", "obs_mean24", "obs_max24", "obs_last6"]
LAGONLY = [f for f in FEATS if f not in HRRR]
lg = lambda x: np.log1p(np.clip(x, 0, None))

def load(path):
    d = pd.read_parquet(path); d["obs_l1f"] = d.obs_last6
    return d.dropna(subset=["y", "obs_l1f", "h_sfc"]).reset_index(drop=True)

def lgbm(tr, te, feats):          # frozen hyperparameters (spec in NOTES.md)
    b_tr, b_te = lg(tr.obs_l1f.values), lg(te.obs_l1f.values); Q = np.zeros((len(te), len(C.QLEVELS)))
    for i, q in enumerate(C.QLEVELS):
        m = lgb.LGBMRegressor(objective="quantile", alpha=q, n_estimators=150, learning_rate=0.05, num_leaves=8, min_child_samples=20,
                              subsample=0.8, subsample_freq=1, colsample_bytree=0.8, n_jobs=4, verbose=-1, random_state=C.SEED)
        Q[:, i] = b_te + m.fit(tr[feats], lg(tr.y.values) - b_tr).predict(te[feats])
    return Q

def predict_all(tr, te, with_models=("persistence", "hrrr_linear", "frozen", "lag_only")):
    P = {}
    rq = lambda y, p: np.quantile(lg(y) - lg(p), C.QLEVELS)
    P["persistence"] = lg(te.obs_l1f.values)[:, None] + rq(tr.y, tr.obs_l1f)[None]
    lr = LinearRegression().fit(lg(tr[["h_sfc"]].values), lg(tr.y.values))
    r = lg(tr.y.values) - lr.predict(lg(tr[["h_sfc"]].values))
    P["hrrr_linear"] = lr.predict(lg(te[["h_sfc"]].values))[:, None] + np.quantile(r, C.QLEVELS)[None]
    if "frozen" in with_models: P["frozen"] = lgbm(tr, te, FEATS)
    if "lag_only" in with_models: P["lag_only"] = lgbm(tr, te, LAGONLY)
    return P

def pack(te, P, extra=()):
    out = []
    for name, M in P.items():
        M = np.sort(np.expm1(M), axis=1).clip(min=0)
        o = te[["site", "issue", "valid", "lead", "y", "obs_l1f", "h_sfc", *extra]].copy(); o["model"] = name
        for i, q in enumerate(C.QLEVELS): o[f"q{q}"] = M[:, i]
        out.append(o)
    return pd.concat(out, ignore_index=True)

if __name__ == "__main__":
    OS = "" if C.TAG == "2022" else C.SUF     # 2022 keeps its Phase-0b output names
    tr_all, te_all = load("data/dataset.parquet"), load(f"data/dataset{C.SUF}.parquet")
    new = [pack(te_all[te_all.lead == L], predict_all(tr_all[tr_all.lead == L], te_all[te_all.lead == L])) for L in C.LEADS]
    pd.concat(new).to_parquet(f"outputs/new_preds{OS}.parquet"); print("new window done", flush=True)
    if C.TAG != "2022": sys.exit(0)   # old-window lag-only CV was a Phase-0b item
    # old window: lag-only under the exact Phase-0 CV protocol (same seeds, folds, blocks, embargo)
    df = tr_all; rng = np.random.default_rng(C.SEED); sites = np.array(sorted(df.site.unique()))
    df["sfold"] = df.site.map(dict(zip(sites, rng.permutation(len(sites)) % C.N_SITE_FOLDS)))
    edges = pd.date_range(df.issue.min(), df.issue.max() + pd.Timedelta(hours=6), periods=C.N_TIME_BLOCKS + 1)
    df["tblock"] = np.clip(np.searchsorted(edges, df.issue, side="right") - 1, 0, C.N_TIME_BLOCKS - 1)
    out = []
    for L in C.LEADS:
        d = df[df.lead == L]
        for b in range(C.N_TIME_BLOCKS):
            lo, hi = edges[b] - pd.Timedelta(hours=C.EMBARGO_H), edges[b + 1] + pd.Timedelta(hours=C.EMBARGO_H)
            for k in range(C.N_SITE_FOLDS):
                te = d[(d.tblock == b) & (d.sfold == k)]; tr = d[(d.sfold != k) & ((d.issue < lo) | (d.issue >= hi))]
                if len(te) == 0 or len(tr) < 100: continue
                out.append(pack(te, {"lag_only": lgbm(tr, te, LAGONLY)}, extra=("tblock", "sfold")))
    pd.concat(out).to_parquet("outputs/old_lagonly.parquet"); print("old CV lag-only done")
