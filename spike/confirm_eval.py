"""Phase 0b evaluation: metrics, ablation, robustness, exceedance/onset, site-day block bootstrap, unit check, criteria."""
import sys, json, numpy as np, pandas as pd, matplotlib; matplotlib.use("Agg"); import matplotlib.pyplot as plt
sys.path.insert(0, "spike"); import config as C
QC = [f"q{q}" for q in C.QLEVELS]; HQ = [f"q{q}" for q in C.HEADLINE_Q]; MODELS = ["persistence", "hrrr_linear", "lag_only", "frozen"]
OS = "" if C.TAG == "2022" else C.SUF; WL = {"2022": "2022-09", "2023": "2023-08"}[C.TAG]
NB = 2000; rng = np.random.default_rng(1); md = []

new = pd.read_parquet(f"outputs/new_preds{OS}.parquet")
old = pd.read_parquet("outputs/preds.parquet"); old = old[old.model.isin(["persistence", "hrrr_linear", "lightgbm_resid"])].assign(model=lambda d: d.model.replace({"lightgbm_resid": "frozen"}))
ds = pd.read_parquet("data/dataset.parquet")[["site", "issue", "lead", "obs_last6", "h_sfc"]].rename(columns={"obs_last6": "obs_l1f"})
old = pd.concat([old.merge(ds, on=["site", "issue", "lead"], how="left"), pd.read_parquet("outputs/old_lagonly.parquet")[old.columns.intersection(pd.read_parquet("outputs/old_lagonly.parquet").columns).tolist() + ["obs_l1f", "h_sfc"]]], ignore_index=True)
W = {f"NEW {WL} (train 2021-08 -> test {WL}, out-of-time)": new}
if C.TAG == "2022": W["OLD 2021-08 (held-out sites x time blocks CV)"] = old

def pb_rows(d, log=False):   # per-row mean pinball over headline quantiles
    y = np.log1p(d.y.values) if log else d.y.values; t = 0
    for q, c in zip(C.HEADLINE_Q, HQ):
        p = np.log1p(d[c].values) if log else d[c].values; t = t + np.maximum(q * (y - p), (q - 1) * (y - p))
    return t / len(HQ)
def cover(d): return ((d.y >= d["q0.1"]) & (d.y <= d["q0.9"])).values
def pexc(d, t):
    Qv = np.log1p(d[QC].values); lv = np.array(C.QLEVELS); return 1 - np.array([np.interp(np.log1p(t), r, lv) for r in Qv])

def prep(R):   # per-row metrics + site-day cluster id
    R = R.copy(); R["pb"] = pb_rows(R); R["pbl"] = pb_rows(R, True); R["ae"] = np.abs(R.y - R["q0.5"]); R["cov"] = cover(R)
    R["cl"] = R.site + "|" + pd.to_datetime(R.issue).dt.strftime("%Y%m%d"); return R

def boot_diff(R, lead, a, b, col="pb"):   # block bootstrap over site-day clusters; diff = mean(a) - mean(b)
    x = R[R.lead == lead]; A = x[x.model == a].set_index(["site", "issue"]); B = x[x.model == b].set_index(["site", "issue"]).reindex(A.index)
    g = pd.DataFrame({"cl": A.cl, "d": A[col] - B[col]}).dropna().groupby("cl").d.agg(["sum", "count"]).values
    idx = rng.integers(0, len(g), (NB, len(g))); s = g[idx, 0].sum(1) / g[idx, 1].sum(1)
    return g[:, 0].sum() / g[:, 1].sum(), np.percentile(s, 2.5), np.percentile(s, 97.5), len(g)

results = {}
for wname, R in W.items():
    R = prep(R); results[wname] = R; md.append(f"\n# {wname}\n")
    for excl_label, X in [("ALL sites", R), ("EXCLUDING worst-error site", None)]:
        if X is None:
            fz = R[(R.model == "frozen") & R.lead.isin([3, 6, 12])].groupby("site").pb.mean(); worst = fz.idxmax()
            X = R[R.site != worst]; excl_label += f" ({worst}, frozen pinball {fz.max():.1f} vs median site {fz.median():.1f})"
        rows = []
        for L in C.LEADS:
            for m in MODELS:
                d = X[(X.lead == L) & (X.model == m)]
                if len(d): rows.append(dict(lead=L, model=m, n=len(d), MAE=d.ae.mean(), pinball=d.pb.mean(), pinball_log1p=d.pbl.mean(), cov80=d["cov"].mean()))
        T = pd.DataFrame(rows); md += [f"\n## Metrics — {excl_label}\n", T.round(3).to_markdown(index=False)]
        bt = []
        for L in C.LEADS:
            for a, b in [("frozen", "persistence"), ("frozen", "hrrr_linear"), ("frozen", "lag_only"), ("lag_only", "persistence")]:
                if ((X.lead == L) & (X.model == a)).any() and ((X.lead == L) & (X.model == b)).any():
                    for col, lab in [("pb", "pinball"), ("pbl", "pinball_log1p")]:
                        m_, lo, hi, nc = boot_diff(X, L, a, b, col); bt.append(dict(lead=L, diff=f"{a} - {b}", metric=lab, delta=m_, lo=lo, hi=hi, site_days=nc, excl0=bool(hi < 0 or lo > 0)))
        B = pd.DataFrame(bt); md += [f"\n### Block-bootstrap (site-day) 95% CI of pinball differences (negative = first is better) — {excl_label.split(' (')[0]}\n", B.round(3).to_markdown(index=False)]
        results[(wname, excl_label.split(" (")[0])] = (T, B)
    # per-site table (leads 3/6/12 pooled)
    ps = R[R.lead.isin([3, 6, 12])].pivot_table(index="site", columns="model", values="pb", aggfunc="mean")
    ps["mean_obs"] = R[(R.model == "frozen") & R.lead.isin([3, 6, 12])].groupby("site").y.mean(); ps["n"] = R[(R.model == "frozen") & R.lead.isin([3, 6, 12])].groupby("site").size()
    ps["frozen_minus_persist"] = ps.frozen - ps.persistence; ps = ps.sort_values("mean_obs", ascending=False)
    md += [f"\n### Per-site mean pinball, leads 3/6/12h pooled — sorted by mean obs ({int((ps.frozen_minus_persist < 0).sum())}/{len(ps)} sites: frozen beats persistence; {int((ps.frozen < ps.lag_only).sum())}/{len(ps)}: frozen beats lag-only)\n", ps.round(2).to_markdown()]
    # exceedance
    ex, on = [], []
    for L in C.LEADS:
        for t in C.THRESHOLDS:
            for m in MODELS:
                d = R[(R.lead == L) & (R.model == m)]; p = pexc(d, t); o = (d.y > t).values
                ex.append(dict(lead=L, thr=t, model=m, brier=np.mean((p - o) ** 2), base_rate=o.mean()))
                el = (d.obs_l1f < t).values; ev = o & el; ne = el & ~o
                for p0 in (0.5, 0.2):
                    al = p >= p0; on.append(dict(lead=L, thr=t, model=m, p0=p0, events=int(ev.sum()), event_site_days=int(d[ev].cl.nunique()), eligible=int(el.sum()),
                        hits=int((al & ev).sum()), hit_rate=(al & ev).sum() / max(ev.sum(), 1), false_alarms=int((al & ne).sum()), FA_rate=(al & ne).sum() / max(ne.sum(), 1),
                        FA_ratio=(al & ne).sum() / max(al[el].sum(), 1)))
    E = pd.DataFrame(ex); E["BSS_vs_persist"] = 1 - E.brier / E.groupby(["lead", "thr"]).brier.transform(lambda s: s[E.loc[s.index, "model"] == "persistence"].iloc[0])
    md += ["\n### Exceedance probability: Brier score (BSS>0 = better than persistence)\n", E.round(4).to_markdown(index=False)]
    O = pd.DataFrame(on); md += ["\n### Onset events (last obs < threshold at issue, obs >= threshold at lead): alert if P>=p0\n", O[O.model.isin(["persistence", "lag_only", "frozen"])].round(3).to_markdown(index=False)]
    tag = "new" if wname.startswith("NEW") else "old"
    for t in C.THRESHOLDS:
        fig, ax = plt.subplots(1, 4, figsize=(16, 4), sharey=True); bins = np.array([0, .05, .1, .2, .3, .5, .7, .9, 1.0001])
        for a, L in zip(ax, C.LEADS):
            a.plot([0, 1], [0, 1], "k:", lw=1)
            for m, c in zip(MODELS, ["#888", "#d95f02", "#7570b3", "#1b9e77"]):
                d = R[(R.lead == L) & (R.model == m)]; p = pexc(d, t); o = (d.y > t).values; k = np.digitize(p, bins) - 1
                pts = [(p[k == i].mean(), o[k == i].mean()) for i in range(len(bins) - 1) if (k == i).sum() >= 10]
                if pts: a.plot(*zip(*pts), "-o", ms=4, color=c, label=m)
            a.set_title(f"{tag} window, lead {L}h, P(>{t})"); a.set_xlabel("forecast probability"); a.grid(alpha=.3)
        ax[0].set_ylabel("observed frequency"); ax[0].legend(); fig.tight_layout(); fig.savefig(f"outputs/reliability_{tag}{OS}_{t}.png", dpi=105); plt.close(fig)

# criteria on NEW window, all sites
T, B = results[(list(W)[0], "ALL sites")]; B = B[B.metric == "pinball"]; crit = {}
c1 = []; 
for L in (3, 6, 12):
    r = B[(B.lead == L) & (B["diff"] == "frozen - persistence")].iloc[0]; c1.append("PASS" if r.hi < 0 else ("FAIL" if r.delta >= 0 else "INCONCLUSIVE"))
crit["C1 frozen beats persistence (3/6/12h, CI<0)"] = "FAIL" if "FAIL" in c1 else ("INCONCLUSIVE" if "INCONCLUSIVE" in c1 else "PASS"); crit["C1 detail"] = c1
cv = {L: float(T[(T.lead == L) & (T.model == "frozen")].cov80.iloc[0]) for L in (3, 6, 12)}
crit["C2 coverage 70-90% (3/6/12h)"] = "PASS" if all(.7 <= v <= .9 for v in cv.values()) else "FAIL"; crit["C2 detail"] = {k: round(v, 3) for k, v in cv.items()}
c3 = {}
for L in (6, 12):
    r = B[(B.lead == L) & (B["diff"] == "frozen - lag_only")].iloc[0]; c3[L] = ("PASS" if r.hi < 0 else ("FAIL" if r.delta >= 0 else "INCONCLUSIVE"), round(r.delta, 3), round(r.lo, 3), round(r.hi, 3))
crit["C3 HRRR features help (6h and/or 12h, CI<0)"] = "PASS" if any(v[0] == "PASS" for v in c3.values()) else ("FAIL" if all(v[0] == "FAIL" for v in c3.values()) else "INCONCLUSIVE"); crit["C3 detail"] = c3
md += ["\n# PASS CRITERIA (NEW window)\n```\n" + json.dumps(crit, indent=1, default=str) + "\n```"]

# unit check: HRRR MASSDEN as STORED in the GRIB vs observed PM2.5, both windows (dataset rows at lead 3h)
fig, ax = plt.subplots(1, 2, figsize=(11, 4.5)); ub = []
for a, (tag, path) in zip(ax, [("2021-08", "data/dataset.parquet"), (WL, f"data/dataset{C.SUF}.parquet")]):
    d = pd.read_parquet(path); d = d[d.lead == 3].dropna(subset=["h_sfc_stored", "y"])
    a.hexbin(np.log10(d.y + 1), np.log10(d.h_sfc_stored + 1e-14), gridsize=45, bins="log", cmap="Greys", mincnt=1)
    a.plot([0, 3.2], [0, 3.2], "r-", lw=1, label="1:1 if stored as ug/m3"); a.plot([0, 3.2], [-9, -5.8], "b:", label="if stored as kg/m3 (x1e-9)")
    a.set_ylim(-13, 3.5); a.set_xlabel("log10(obs PM2.5 + 1)"); a.set_ylabel("log10(stored MASSDEN)"); a.set_title(f"{tag}, lead 3h (stored values)"); a.legend(fontsize=8)
    d["bin"] = pd.cut(d.y, [0, 2, 5, 10, 25, 50, 100, 1e4])
    for lab, g in list(d.groupby("bin", observed=True)) + [("ALL rows", d)]:
        ub.append(dict(window=tag, obs_bin=str(lab), n=len(g), obs_median=g.y.median(), stored_median=g.h_sfc_stored.median(),
                       ratio_stored_over_obs=(g.h_sfc_stored / g.y.clip(lower=0.5)).median(), ratio_after_x_scale=(g.h_sfc / g.y.clip(lower=0.5)).median(), scale_applied=g.unit_scale.iloc[0]))
    sm = d.groupby("site").agg(p90=("y", lambda x: x.quantile(.9)), obs=("y", "median"), st=("h_sfc_stored", "median"), cor=("h_sfc", "median")); lo = sm[sm.p90 < 15]
    ub.append(dict(window=tag, obs_bin=f"LOW-SMOKE SITES (obs p90<15): {len(lo)} sites, median of site medians", n=len(lo), obs_median=lo.obs.median(), stored_median=lo.st.median(),
                   ratio_stored_over_obs=(lo.st / lo.obs.clip(lower=0.5)).median(), ratio_after_x_scale=(lo.cor / lo.obs.clip(lower=0.5)).median(), scale_applied=d.unit_scale.iloc[0]))
fig.tight_layout(); fig.savefig(f"outputs/unit_check{OS}.png", dpi=105)
md += ["\n# HRRR smoke unit check: MASSDEN as STORED vs observed PM2.5 (ug/m3)\nIf stored as kg/m3 the ratio is ~1e-9; mg/m3 ~1e-3; ug/m3 ~O(1) (HRRR under-forecasts moderate smoke, so <1 is expected).\n", pd.DataFrame(ub).to_markdown(index=False, floatfmt=".3g")]
open(f"outputs/confirm_tables{OS}.md", "w").write("\n".join(md)); print("\n".join(md[-30:])); print(json.dumps(crit, indent=1, default=str))
