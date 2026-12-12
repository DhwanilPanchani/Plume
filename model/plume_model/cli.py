"""CLI / JSON-lines server. Go drives this process; Python never touches the database.

  train  --features F.csv --obs O.csv --out DIR [--cal-features/--cal-obs for CQR] [--calibrate-tail-days N ...]
  serve  --model-dir DIR      stdin: one JSON request per line; stdout: one JSON response per line
         {"op":"predict","features":[...],"obs":[...],"baselines":bool}   {"op":"score","rows":[...]}   {"op":"info"}
"""
import argparse, json, sys, numpy as np, pandas as pd
from . import config as C
from .features import build_frame
from .model import Model, exceed_prob
from .scoring import score

def _read(path):
    return pd.read_csv(path, parse_dates=[c for c in ("run_ts", "ts") if c in pd.read_csv(path, nrows=0).columns])

def _split_calibration(frame, tail_days, embargo_h):
    """Per window (gap > 5 days starts a new window), last `tail_days` of issue times are calibration; train excludes them + embargo."""
    iss = frame.run_ts.drop_duplicates().sort_values().reset_index(drop=True)
    win = (iss.diff() > pd.Timedelta(days=5)).cumsum(); cal_start = {}
    for w, g in iss.groupby(win): cal_start[w] = g.max() - pd.Timedelta(days=tail_days) + pd.Timedelta(hours=6)
    w_of = dict(zip(iss, win)); cs = frame.run_ts.map(lambda t: cal_start[w_of[t]])
    is_cal = frame.run_ts >= cs; is_train = frame.run_ts < cs - pd.Timedelta(hours=embargo_h)
    return frame[is_train], frame[is_cal]

def cmd_train(a):
    feat, obs = _read(a.features), _read(a.obs)
    frame = build_frame(feat, obs, with_target=True)
    if a.exclude_windows:                                 # e.g. 2023-08-17:2023-08-31 held out entirely (for honest backtests)
        for w in a.exclude_windows:
            s, e = [pd.Timestamp(x, tz="UTC") for x in w.split(":")]; frame = frame[~((frame.run_ts >= s) & (frame.run_ts < e))]
    if a.cal_windows:                                     # calibrate on whole other windows
        cal = pd.concat([frame[(frame.run_ts >= pd.Timestamp(w.split(":")[0], tz="UTC")) & (frame.run_ts < pd.Timestamp(w.split(":")[1], tz="UTC"))] for w in a.cal_windows])
        train = frame.drop(cal.index)
    elif a.calibrate_tail_days:
        train, cal = _split_calibration(frame, a.calibrate_tail_days, 24)
    else: train, cal = frame, None
    m = Model().fit(train)
    if cal is not None and len(cal): m.fit_conformal(cal)
    m.meta.update(version=a.version, trained_on=[str(train.run_ts.min()), str(train.run_ts.max())], n_cal=int(len(cal)) if cal is not None else 0,
                  windows_note=a.note or "")
    m.save(a.out); print(json.dumps({"saved": a.out, "n_train": m.meta["n_train"], "calib": m.calib}))

def _frame_from_request(req):
    feat, obs = pd.DataFrame(req["features"]), pd.DataFrame(req["obs"]) if req.get("obs") else pd.DataFrame(columns=["site_id", "ts", "pm25"])
    if feat.empty: return feat
    if obs.empty: raise ValueError("no observations for the requested sites in the lookback window (sensor offline or never ingested)")
    return build_frame(feat, obs, with_target=bool(req.get("with_target")))

def op_predict(m, req):
    fr = _frame_from_request(req)
    if fr.empty: return {"status": "ok", "rows": [], "skipped": 0}
    ok = fr.obs_last6.notna() & fr.h_sfc.notna() if len(fr) else fr.index == fr.index
    skipped = fr[~ok]; fr = fr[ok].copy(); rows = []
    for L in sorted(fr.lead.unique()):
        if int(L) not in m.models: continue
        x = fr[fr.lead == L]
        raw = m.predict_raw(x, int(L)); cal = m.calibrate_q(raw, int(L))
        base = {}
        if req.get("baselines"):
            base = {"persistence": m.predict_raw(x, int(L), "persistence")}
            if m.lag_models: base["lag_only"] = m.predict_raw(x, int(L), "lag_only")
        ex = {str(t): exceed_prob(cal, t) for t in C.THRESHOLDS}; ex_raw = {str(t): exceed_prob(raw, t) for t in C.THRESHOLDS}
        for i, (_, r) in enumerate(x.iterrows()):
            row = {"site_id": int(r.site_id), "run_ts": r.run_ts.isoformat(), "lead_h": int(L), "valid_ts": r.valid.isoformat(), "obs_last6": float(r.obs_last6),
                   "q": cal[i].tolist(), "q_raw": raw[i].tolist(), "exceed": {k: float(v[i]) for k, v in ex.items()}, "exceed_raw": {k: float(v[i]) for k, v in ex_raw.items()}}
            if base: row["baselines"] = {k: v[i].tolist() for k, v in base.items()}
            if "y" in x.columns and pd.notna(r.get("y")): row["y"] = float(r.y)
            rows.append(row)
    return {"status": "ok", "model_version": m.meta.get("version", "?"), "levels": C.QLEVELS, "rows": rows, "skipped": int(len(skipped))}

def op_score(m, req):
    df = pd.DataFrame(req["rows"]);  df = df.dropna(subset=["y"])
    models = {"lightgbm_cal": np.array(df.q.tolist()), "lightgbm_raw": np.array(df.q_raw.tolist())}
    if "baselines" in df and df.baselines.notna().all():
        for k in ("persistence", "lag_only"):
            if k in df.baselines.iloc[0]: models[k] = np.array([b[k] for b in df.baselines])
    df = df.rename(columns={"lead_h": "lead", "run_ts": "issue"})
    return {"status": "ok", "metrics": score(df, models, reps=int(req.get("reps", 2000)))}

def cmd_serve(a):
    m = Model.load(a.model_dir)
    for line in sys.stdin:
        if not line.strip(): continue
        try:
            req = json.loads(line); op = req["op"]
            resp = {"status": "ok", "model_version": m.meta.get("version"), "calib": m.calib, "levels": C.QLEVELS} if op == "info" else \
                   op_predict(m, req) if op == "predict" else op_score(m, req) if op == "score" else {"status": "error", "detail": f"unknown op {op}"}
        except Exception as e:
            import traceback; print(json.dumps({"level": "error", "tb": traceback.format_exc()[-600:]}), file=sys.stderr, flush=True)
            resp = {"status": "error", "detail": repr(e)[:300]}
        print(json.dumps(resp, default=float), flush=True)

def main():
    p = argparse.ArgumentParser(); sp = p.add_subparsers(dest="cmd", required=True)
    t = sp.add_parser("train"); t.add_argument("--features", required=True); t.add_argument("--obs", required=True); t.add_argument("--out", required=True)
    t.add_argument("--version", default="dev"); t.add_argument("--note"); t.add_argument("--calibrate-tail-days", type=int, default=0)
    t.add_argument("--cal-windows", nargs="*"); t.add_argument("--exclude-windows", nargs="*"); t.set_defaults(f=cmd_train)
    s = sp.add_parser("serve"); s.add_argument("--model-dir", required=True); s.set_defaults(f=cmd_serve)
    a = p.parse_args(); a.f(a)

if __name__ == "__main__": main()
