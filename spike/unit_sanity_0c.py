"""0c check: did the Phase-0b magnitude rule fire as expected, and are corrected HRRR values physically plausible at a clean sentinel site?"""
import glob, numpy as np, pandas as pd
rows = []
for f in sorted(glob.glob("data/hrrr_crop/*.npz")):
    z = np.load(f); mx = float(z["smoke_sfc"].max()); rows.append((f.split("/")[-1][:8], mx, 1e9 if mx < 1e-2 else 1.0))
F = pd.DataFrame(rows, columns=["date", "stored_max", "scale"]); F["year"] = F.date.str[:4]
print("files by year x scale fired:\n", F.groupby(["year", "scale"]).size().unstack(fill_value=0))
w = F[F.year == "2023"]; print("2023 files:", len(w), "scale fired on", int((w.scale == 1e9).sum()), "| stored max range %.2g..%.2g" % (w.stored_max.min(), w.stored_max.max()),
      "| ambiguity gap: largest kg/m3-regime max %.2g vs smallest ug/m3-regime max %.2g" % (F[F.scale == 1e9].stored_max.max(), F[F.scale == 1].stored_max.min()))
d = pd.read_parquet("data/dataset_2023.parquet"); d = d[d.lead == 3].dropna(subset=["y", "h_sfc"])
s = d.groupby("site").agg(p90=("y", lambda x: x.quantile(.9)), mx=("y", "max"), med=("y", "median")).sort_values(["p90", "mx"])
sent = s.index[0]; x = d[d.site == sent]; clear = x[x.y < 5]
print(f"\nSENTINEL {sent} (lowest obs p90 = {s.loc[sent,'p90']:.1f}, obs max {s.loc[sent,'mx']:.1f} ug/m3), n={len(x)}, clear-day rows (obs<5): {len(clear)}")
print("  stored HRRR  median %.3g  p95 %.3g  max %.3g" % (clear.h_sfc_stored.median(), clear.h_sfc_stored.quantile(.95), clear.h_sfc_stored.max()))
print("  corrected    median %.2f  p95 %.2f  max %.2f ug/m3   | obs median %.2f" % (clear.h_sfc.median(), clear.h_sfc.quantile(.95), clear.h_sfc.max(), clear.y.median()))
lo = d[d.site.isin(s.index[s.p90 < 8])]; c = lo[lo.y < 5]
print(f"  all {s.p90.lt(8).sum()} low-smoke sites (obs p90<8), clear rows n={len(c)}: corrected median %.2f, p95 %.2f, share >20 ug/m3: %.1f%%" % (c.h_sfc.median(), c.h_sfc.quantile(.95), 100 * (c.h_sfc > 20).mean()))
print("  whole-window corrected range (all sites): median %.2f p99 %.1f max %.0f; obs max %.0f" % (d.h_sfc.median(), d.h_sfc.quantile(.99), d.h_sfc.max(), d.y.max()))
