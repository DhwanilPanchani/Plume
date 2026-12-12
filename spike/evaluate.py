"""Metrics, reliability diagrams, bootstrap, verdict (rule predeclared in NOTES.md). Writes outputs/*.png, outputs/tables.md."""
import sys, json, numpy as np, pandas as pd, matplotlib; matplotlib.use("Agg"); import matplotlib.pyplot as plt
sys.path.insert(0, "spike"); import config as C
R = pd.read_parquet("outputs/preds.parquet")
MODELS = ["persistence", "hrrr_linear", "lightgbm", "lightgbm_resid"]  # last = post-hoc exploratory
QC = [f"q{q}" for q in C.QLEVELS]
HQ = [f"q{q}" for q in C.HEADLINE_Q]

def pinball(d):
    y = d.y.values; return np.mean([np.mean(np.maximum(q * (y - d[c].values), (q - 1) * (y - d[c].values))) for q, c in zip(C.HEADLINE_Q, HQ)])
def cov(d): return np.mean((d.y >= d["q0.1"]) & (d.y <= d["q0.9"]))
def prob_exceed(d, t):
    Qv = np.log1p(d[QC].values); lv = np.array(C.QLEVELS); lt = np.log1p(t)
    F = np.array([np.interp(lt, r, lv) for r in Qv]); return 1 - F

def table(D, leads=C.LEADS):
    rows = []
    for L in leads:
        for m in MODELS:
            d = D[(D.lead == L) & (D.model == m)]
            r = dict(lead=L, model=m, n=len(d), MAE=np.mean(np.abs(d.y - d["q0.5"])), pinball=pinball(d), cov80=cov(d))
            for t in C.THRESHOLDS: r[f"brier>{t}"] = np.mean((prob_exceed(d, t) - (d.y > t)) ** 2)
            rows.append(r)
    return pd.DataFrame(rows)

T = table(R); md = ["## Headline (all held-out site x time rows)\n", T.round(3).to_markdown(index=False)]
# paired site bootstrap of pinball difference (lightgbm - baseline)
rng = np.random.default_rng(0); sites = R.site.unique(); boot = []
per = {(L, m): R[(R.lead == L) & (R.model == m)].assign(pb=lambda d: sum(np.maximum(q*(d.y-d[c]), (q-1)*(d.y-d[c])) for q, c in zip(C.HEADLINE_Q, HQ))/3).groupby("site").pb.agg(["sum", "count"]) for L in C.LEADS for m in MODELS}
for L in C.LEADS:
  for M in ["lightgbm", "lightgbm_resid"]:
    for b in ["persistence", "hrrr_linear"]:
        s = per[(L, M)].join(per[(L, b)], lsuffix="_m", rsuffix="_b", how="inner"); diffs = []
        for _ in range(1000):
            i = rng.integers(0, len(s), len(s)); x = s.iloc[i]; diffs.append(x.sum_m.sum() / x.count_m.sum() - x.sum_b.sum() / x.count_b.sum())
        boot.append(dict(lead=L, model=M, vs=b, diff=np.mean(diffs), lo=np.percentile(diffs, 2.5), hi=np.percentile(diffs, 97.5)))
B = pd.DataFrame(boot); md += ["\n## Pinball difference lightgbm - baseline (negative = better), 95% site-bootstrap CI\n", B.round(3).to_markdown(index=False)]
# per time block, and sensitivity w/o the extreme site
blk = pd.DataFrame([dict(block=b, lead=L, **{m: pinball(R[(R.tblock == b) & (R.lead == L) & (R.model == m)]) for m in MODELS}) for b in sorted(R.tblock.unique()) for L in C.LEADS if L >= 3])
md += ["\n## Pinball by time block (block 3 = forward-only: all training data earlier)\n", blk.round(2).to_markdown(index=False)]
ex = table(R[R.site != "061050002"], [3, 6, 12]); md += ["\n## Sensitivity: excluding Weaverville (061050002, mean PM2.5 ~396, next to Monument Fire)\n", ex.round(3).to_markdown(index=False)]
# exceedance base rates
br = R[R.model == "lightgbm"].groupby("lead").apply(lambda d: pd.Series({f"base>{t}": (d.y > t).mean() for t in C.THRESHOLDS})); md += ["\n## Base rates in held-out rows\n", br.round(3).to_markdown()]
# reliability diagrams
bins = np.array([0, .05, .1, .2, .3, .5, .7, .9, 1.0001]); colr = dict(persistence="#888", hrrr_linear="#d95f02", lightgbm="#1b9e77", lightgbm_resid="#7570b3")
for t in C.THRESHOLDS:
    fig, ax = plt.subplots(1, 4, figsize=(16, 4), sharey=True)
    for a, L in zip(ax, C.LEADS):
        a.plot([0, 1], [0, 1], "k:", lw=1)
        for m in MODELS:
            d = R[(R.lead == L) & (R.model == m)]; p = prob_exceed(d, t); o = (d.y > t).values; k = np.digitize(p, bins) - 1
            pts = [(p[k == i].mean(), o[k == i].mean(), (k == i).sum()) for i in range(len(bins) - 1) if (k == i).sum() >= 10]
            if pts: a.plot(*zip(*[(x, y) for x, y, _ in pts]), "-o", color=colr[m], label=m, ms=4)
        a.set_title(f"lead {L}h, P(PM2.5>{t})"); a.set_xlabel("forecast probability"); a.grid(alpha=.3)
    ax[0].set_ylabel("observed frequency"); ax[0].legend(); fig.tight_layout(); fig.savefig(f"outputs/reliability_{t}.png", dpi=110); plt.close(fig)
# verdict
v = {}
for L in [3, 6, 12]:
    g = T[(T.lead == L)].set_index("model"); v[L] = dict(beats_pers=g.loc["lightgbm", "pinball"] < g.loc["persistence", "pinball"], beats_hrrr=g.loc["lightgbm", "pinball"] < g.loc["hrrr_linear", "pinball"], cov_ok=0.70 <= g.loc["lightgbm", "cov80"] <= 0.90)
nb = sum(not (x["beats_pers"] and x["beats_hrrr"]) for x in v.values()); ok = all(all(x.values()) for x in v.values())
verdict = "GO" if ok else ("NO-GO" if nb >= 2 else "PIVOT")
md += [f"\n## Verdict (predeclared rule): **{verdict}**\n", "```\n" + json.dumps({str(k): {a: bool(b) for a, b in x.items()} for k, x in v.items()}, indent=1) + "\n```"]
open("outputs/tables.md", "w").write("\n".join(md)); print("\n".join(md))
