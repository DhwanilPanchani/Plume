"""Scoring identical in spirit to Phase 0c: pinball/MAE/coverage, Brier skill, onset hit/false-alarm, site-day block-bootstrap CIs."""
import numpy as np, pandas as pd
from . import config as C
from .config import lg
from .model import exceed_prob

HQ_IDX = [C.QLEVELS.index(q) for q in C.HEADLINE_Q]

def _pinball_rows(y, Q, log=False):
    if log: y, Q = lg(y), lg(Q)
    return np.mean([np.maximum(q * (y - Q[:, i]), (q - 1) * (y - Q[:, i])) for q, i in zip(C.HEADLINE_Q, HQ_IDX)], axis=0)

def _cov(y, Q): return (y >= Q[:, C.QLEVELS.index(0.1)]) & (y <= Q[:, C.QLEVELS.index(0.9)])

def _boot(cluster, d, reps=2000, seed=1):
    """Block bootstrap over clusters (site-day): CI of mean(d)."""
    g = pd.DataFrame({"c": cluster, "d": d}).groupby("c").d.agg(["sum", "count"]).values
    rng = np.random.default_rng(seed); idx = rng.integers(0, len(g), (reps, len(g)))
    s = g[idx, 0].sum(1) / g[idx, 1].sum(1)
    return float(g[:, 0].sum() / g[:, 1].sum()), float(np.percentile(s, 2.5)), float(np.percentile(s, 97.5)), int(len(g))

def score(rows: pd.DataFrame, models: dict, reps=2000) -> dict:
    """rows: one row per (site, issue, lead) with y, obs_last6, site_id, issue(ts); models: name -> array [n, len(QLEVELS)] aligned with rows."""
    out = {"n": int(len(rows)), "per_lead": {}, "diffs": []}
    rows = rows.reset_index(drop=True); cl = rows.site_id.astype(str) + "|" + pd.to_datetime(rows.issue).dt.strftime("%Y%m%d")
    pb = {}
    for L in sorted(rows.lead.unique()):
        m = (rows.lead == L).values; y = rows.y.values[m]; res = {}
        for name, Q in models.items():
            q = Q[m]; res[name] = {"n": int(m.sum()), "MAE": float(np.mean(np.abs(y - q[:, C.QLEVELS.index(0.5)]))),
                                   "pinball": float(np.mean(_pinball_rows(y, q))), "pinball_log1p": float(np.mean(_pinball_rows(y, q, True))),
                                   "cov80": float(np.mean(_cov(y, q)))}
            for t in C.THRESHOLDS:
                p = exceed_prob(q, t); res[name][f"brier_{t}"] = float(np.mean((p - (y > t)) ** 2))
            pb[(L, name)] = _pinball_rows(y, q)
        base = res.get("persistence")
        if base:
            for name in res:
                for t in C.THRESHOLDS:
                    res[name][f"bss_{t}"] = 1 - res[name][f"brier_{t}"] / base[f"brier_{t}"]
        # onset events: last obs < thr at issue, obs >= thr at the lead
        ons = {}
        for name, Q in models.items():
            for t in C.THRESHOLDS:
                p = exceed_prob(Q[m], t); o = rows.y.values[m]; last = rows.obs_last6.values[m]
                el = last < t; ev = el & (o >= t); ne = el & ~(o >= t)
                site_days = int(pd.Series(cl.values[m][ev]).nunique())
                for p0 in (0.2, 0.5):
                    al = p >= p0
                    ons[f"{name}|{t}|{p0}"] = {"events": int(ev.sum()), "event_site_days": site_days, "hit_rate": float((al & ev).sum() / max(ev.sum(), 1)),
                                               "false_alarms": int((al & ne).sum()), "FA_ratio": float((al & ne).sum() / max(al[el].sum(), 1))}
        res["_onset"] = ons
        out["per_lead"][int(L)] = res
        mc = cl.values[m]
        for a, b in [("lightgbm_cal", "persistence"), ("lightgbm_cal", "lag_only"), ("lightgbm_cal", "lightgbm_raw"), ("lightgbm_raw", "persistence"), ("lightgbm_raw", "lag_only")]:
            if (L, a) in pb and (L, b) in pb:
                d, lo, hi, nc = _boot(mc, pb[(L, a)] - pb[(L, b)], reps)
                out["diffs"].append({"lead": int(L), "a": a, "b": b, "delta_pinball": d, "lo": lo, "hi": hi, "site_days": nc, "excludes_zero": bool(hi < 0 or lo > 0)})
    return out
