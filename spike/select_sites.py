"""Pick ~50 sites: >=95% hourly completeness in window, farthest-point sampling for spatial spread."""
import sys, numpy as np, pandas as pd
sys.path.insert(0, "spike"); import airnow
import config as C
START, END = C.OBS_RANGE; N = 50; W0 = pd.Timestamp(C.WINDOW[0]).strftime("%Y-%m-%d"); NH = 24 * 14
df = airnow.window(START, END)
w = df[df.time >= W0]
g = w.groupby("site").agg(name=("name", "first"), lat=("lat", "first"), lon=("lon", "first"), n=("pm25", "count"), mean=("pm25", "mean"))
g = g[g.n >= 0.95 * NH].reset_index()
g = g.drop_duplicates(["lat", "lon"]).reset_index(drop=True)
xy = np.c_[g.lon * np.cos(np.radians(g.lat)), g.lat]
sel = [int(np.argmax(g["mean"]))]                         # seed with smokiest site
d = np.linalg.norm(xy - xy[sel[0]], axis=1)
while len(sel) < min(N, len(g)):
    i = int(np.argmax(d)); sel.append(i); d = np.minimum(d, np.linalg.norm(xy - xy[i], axis=1))
s = g.loc[sel].assign(state=lambda x: x.site.str[:2].map({"06": "CA", "41": "OR", "53": "WA"}))
s.to_csv(f"data/sites{C.SUF}.csv", index=False)
print(len(g), "eligible ->", len(s)); print(s.state.value_counts().to_dict(), "mean PM2.5 range", s["mean"].min().round(1), s["mean"].max().round(1))
