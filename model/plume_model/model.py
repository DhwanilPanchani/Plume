"""Frozen log-ratio LightGBM quantile model + persistence / lag-only baselines + conformal calibration (CQR)."""
import json, pathlib, numpy as np, pandas as pd, lightgbm as lgb
from . import config as C
from .config import lg

def _fit_quantiles(X, target, feats):
    ms = []
    for q in C.QLEVELS:
        m = lgb.LGBMRegressor(alpha=q, **C.LGBM_PARAMS); m.fit(X[feats], target); ms.append(m)
    return ms

def _predict_log(models, X, feats, base):
    return np.column_stack([base + m.predict(X[feats]) for m in models])

def _finish(Qlog):
    return np.sort(np.expm1(Qlog), axis=1).clip(min=0)

class Model:
    def __init__(self):
        self.models, self.lag_models, self.resid_q, self.calib, self.meta = {}, {}, {}, {}, {}

    # ---------------- training ----------------
    def fit(self, frame: pd.DataFrame, with_lag_only=True):
        d = frame.dropna(subset=["y", "obs_last6", "h_sfc"])
        for L in C.LEADS:
            x = d[d.lead == L]
            if len(x) < 200: raise ValueError(f"lead {L}h: only {len(x)} training rows")
            base = lg(x.obs_last6.values); t = lg(x.y.values) - base
            self.models[L] = _fit_quantiles(x, t, C.FEATS)
            if with_lag_only: self.lag_models[L] = _fit_quantiles(x, t, C.LAGONLY)
            self.resid_q[L] = np.quantile(lg(x.y.values) - base, C.QLEVELS).tolist()     # persistence baseline residual quantiles
        self.meta.update(n_train=int(len(d)), n_train_by_lead={L: int((d.lead == L).sum()) for L in C.LEADS})
        return self

    # ---------------- prediction ----------------
    def predict_raw(self, frame: pd.DataFrame, lead: int, which="main"):
        base = lg(frame.obs_last6.values)
        if which == "main": return _finish(_predict_log(self.models[lead], frame, C.FEATS, base))
        if which == "lag_only": return _finish(_predict_log(self.lag_models[lead], frame, C.LAGONLY, base))
        if which == "persistence": return _finish(base[:, None] + np.array(self.resid_q[lead])[None])
        raise ValueError(which)

    def calibrate_q(self, Q: np.ndarray, lead: int) -> np.ndarray:
        """Apply the CQR offset (log space): level q moves outward by offset * (q-0.5)/0.4, so q10/q90 move by exactly the CQR amount."""
        off = self.calib.get(lead, {}).get("offset", 0.0)
        if not off: return Q
        w = (np.array(C.QLEVELS) - 0.5) / 0.4
        return np.sort(np.expm1(np.log1p(Q) + off * w[None]), axis=1).clip(min=0)

    # ---------------- conformal calibration (CQR) ----------------
    def fit_conformal(self, cal: pd.DataFrame, alpha=0.2):
        """Conformalized quantile regression on a held-out calibration frame. Score = max(lo - y, y - hi) in log1p space, using the
        raw q10/q90. offset = the ceil((n+1)(1-alpha))/n empirical quantile of scores. May be negative (interval too wide)."""
        d = cal.dropna(subset=["y", "obs_last6", "h_sfc"])
        i_lo, i_hi = C.QLEVELS.index(0.1), C.QLEVELS.index(0.9)
        for L in C.LEADS:
            x = d[d.lead == L]
            if len(x) < 50: continue
            Q = self.predict_raw(x, L); lo, hi, t = lg(Q[:, i_lo]), lg(Q[:, i_hi]), lg(x.y.values)
            s = np.maximum(lo - t, t - hi); n = len(s); k = min(1.0, np.ceil((n + 1) * (1 - alpha)) / n)
            self.calib[L] = {"offset": float(np.quantile(s, k, method="higher")), "n_cal": int(n), "alpha": alpha,
                             "raw_cov_cal": float(np.mean((t >= lo) & (t <= hi)))}
        return self

    # ---------------- persistence ----------------
    def save(self, path):
        p = pathlib.Path(path); p.mkdir(parents=True, exist_ok=True)
        for kind, d in (("main", self.models), ("lagonly", self.lag_models)):
            for L, ms in d.items():
                for q, m in zip(C.QLEVELS, ms): m.booster_.save_model(str(p / f"{kind}_L{L}_q{q}.txt"))
        meta = {**self.meta, "qlevels": C.QLEVELS, "leads": C.LEADS, "feats": C.FEATS, "lag_feats": C.LAGONLY, "lgbm_params": C.LGBM_PARAMS,
                "resid_q": {str(k): v for k, v in self.resid_q.items()}, "calib": {str(k): v for k, v in self.calib.items()},
                "has_lag_only": bool(self.lag_models)}
        (p / "meta.json").write_text(json.dumps(meta, indent=1))

    @classmethod
    def load(cls, path):
        p = pathlib.Path(path); meta = json.loads((p / "meta.json").read_text()); self = cls(); self.meta = meta
        class _B:  # thin wrapper so predict() works on a Booster without sklearn state
            def __init__(s, f): s.b = lgb.Booster(model_file=str(f))
            def predict(s, X): return s.b.predict(X)
        for L in meta["leads"]:
            self.models[L] = [_B(p / f"main_L{L}_q{q}.txt") for q in meta["qlevels"]]
            if meta["has_lag_only"]: self.lag_models[L] = [_B(p / f"lagonly_L{L}_q{q}.txt") for q in meta["qlevels"]]
        self.resid_q = {int(k): v for k, v in meta["resid_q"].items()}; self.calib = {int(k): v for k, v in meta["calib"].items()}
        return self

def exceed_prob(Q: np.ndarray, thr: float) -> np.ndarray:
    """P(Y > thr) by interpolating the quantile function in log space (tails clipped to the extreme levels 0.02/0.98)."""
    lv = np.array(C.QLEVELS); lt = np.log1p(thr); lq = np.log1p(Q)
    return np.array([1 - np.interp(lt, r, lv) for r in lq])
