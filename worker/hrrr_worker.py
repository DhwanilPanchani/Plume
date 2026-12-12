#!/usr/bin/env python
"""Narrow Python worker for the Go ingest CLI. All results are JSON lines on stdout; logs are JSON on stderr.

  decode  : stdin = {"run": ISO, "lead": N} lines  -> fetch (Herbie) + decode + unit-normalise -> Zarr cache
            (or --grib FILE for a local file, used by tests). One result line per request.
  extract : stdin = {"sites": [{"id","lat","lon"}], "zarr": [paths]} -> one line per zarr with per-site features.
"""
import argparse, json, pathlib, sys, threading, traceback
from concurrent.futures import ThreadPoolExecutor
sys.path.insert(0, str(pathlib.Path(__file__).parent))
from plume_worker import bake as B, decode as D, extract as E, fetch as F

def zarr_path(root, run, lead):
    return pathlib.Path(root) / f"{run[:13].replace('-', '').replace('T', '')}_f{lead:02d}.zarr"

def cmd_decode(a):
    reqs = [json.loads(l) for l in sys.stdin if l.strip()]
    lock, used = threading.Lock(), [0]
    def one(r):
        run, lead = r["run"], int(r["lead"]); out = {"run": run, "lead": lead}
        try:
            zp = zarr_path(a.zarr_root, run, lead)
            if a.grib: grib, nbytes, tmp = pathlib.Path(a.grib), 0, False
            else:
                with lock:
                    if used[0] > a.max_download_bytes: return {**out, "status": "failed", "detail": "download budget exhausted"}
                import pandas as pd
                grib = F.fetch_subset(pd.Timestamp(run), lead, a.raw_dir); nbytes = grib.stat().st_size; tmp = True
                with lock: used[0] += nbytes
            res = D.decode_to_zarr(grib, zp, run, lead)
            if tmp: grib.unlink()
            return {**out, "status": "ok", "bytes": nbytes, **res}
        except Exception as e:
            print(json.dumps({"level": "error", "event": "decode_failed", **out, "err": repr(e), "tb": traceback.format_exc()[-400:]}), file=sys.stderr, flush=True)
            return {**out, "status": "failed", "detail": repr(e)[:300]}
    with ThreadPoolExecutor(a.threads) as ex:
        for res in ex.map(one, reqs): print(json.dumps(res), flush=True)

def cmd_extract(a):
    req = json.load(sys.stdin)
    for zp in req["zarr"]:
        try: print(json.dumps({"zarr": zp, "status": "ok", **E.extract(zp, req["sites"])}), flush=True)
        except Exception as e: print(json.dumps({"zarr": zp, "status": "failed", "detail": repr(e)[:300]}), flush=True)

def cmd_bake(a):
    import datetime as dt
    p = lambda x: dt.datetime.strptime(x, "%Y-%m-%d %H")
    B.bake(a.crop_dir, a.out, p(a.runs_from), p(a.runs_to), expect_frames=None if a.allow_partial else a.expect_frames,
           log=lambda m: print(m, file=sys.stderr, flush=True))

if __name__ == "__main__":
    p = argparse.ArgumentParser(); sp = p.add_subparsers(dest="cmd", required=True)
    d = sp.add_parser("decode"); d.add_argument("--zarr-root", required=True); d.add_argument("--raw-dir", default="data/hrrr_raw")
    d.add_argument("--grib"); d.add_argument("--threads", type=int, default=4); d.add_argument("--max-download-bytes", type=int, default=int(5e8))
    d.set_defaults(f=cmd_decode); e = sp.add_parser("extract"); e.set_defaults(f=cmd_extract)
    b = sp.add_parser("bake-demo-raster", help="bake static demo smoke PNGs + wind vectors from data/hrrr_crop/*.npz into data/demo_assets")
    b.add_argument("--crop-dir", default="data/hrrr_crop"); b.add_argument("--out", default="data/demo_assets")
    b.add_argument("--runs-from", default="2023-08-17 00"); b.add_argument("--runs-to", default="2023-08-30 18")
    b.add_argument("--expect-frames", type=int, default=169); b.add_argument("--allow-partial", action="store_true"); b.set_defaults(f=cmd_bake)
    a = p.parse_args(); a.f(a)
