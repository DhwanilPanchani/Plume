"""usage: synth_export.py OUTDIR  -> writes features.csv / obs.csv (site ids 1..N, matching a fresh DB's serial ids)."""
import pathlib, sys
sys.path.insert(0, str(pathlib.Path(__file__).parent))
import synth
out = pathlib.Path(sys.argv[1]); out.mkdir(parents=True, exist_ok=True)
feat, obs = synth.make(n_sites=6, days=25, seed=3, start="2023-08-01")
obs["ts"] = obs.ts.dt.strftime("%Y-%m-%dT%H:%M:%SZ"); feat["run_ts"] = feat.run_ts.dt.strftime("%Y-%m-%dT%H:%M:%SZ")
feat.to_csv(out / "features.csv", index=False); obs.to_csv(out / "obs.csv", index=False)
