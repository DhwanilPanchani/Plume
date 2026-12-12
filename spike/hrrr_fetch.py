"""HRRR(-Smoke) wrfsfc byte-range subsets via Herbie -> crop to region -> small npz per (run, lead). Raw GRIB deleted."""
import eccodes, sys, json, pathlib, warnings, numpy as np, pandas as pd
from concurrent.futures import ThreadPoolExecutor
from herbie import Herbie
warnings.filterwarnings("ignore")
sys.path.insert(0, "spike"); from airnow import ledger_add
OUT = pathlib.Path("data/hrrr_crop"); OUT.mkdir(parents=True, exist_ok=True)
RAW = pathlib.Path("data/hrrr_raw")
SEARCH = r":(MASSDEN:8 m above ground|COLMD:entire atmosphere.*|UGRD:10 m above ground|VGRD:10 m above ground):\d+ hour fcst"
LEADS = [1, 3, 6, 12]; LON = (-125.5, -113.5); LAT = (31.5, 49.5)
# (discipline, category, number) -> name. Units: see NOTES (MASSDEN is stored in ug/m3 despite the kg/m3 label; verified vs obs)
PARAM = {(0, 20, 0): "smoke_sfc", (0, 20, 1): "smoke_col", (0, 2, 2): "u10", (0, 2, 3): "v10"}

def fetch(run, fxx):
    p = OUT / f"{run:%Y%m%d%H}_f{fxx:02d}.npz"
    if p.exists(): return p
    H = Herbie(run, model="hrrr", product="sfc", fxx=fxx, save_dir=str(RAW), verbose=False)
    f = H.download(SEARCH, verbose=False)
    ledger_add("hrrr", pathlib.Path(f).stat().st_size)
    arr = {}
    with open(f, "rb") as fh:
        while g := eccodes.codes_grib_new_from_file(fh):
            key = tuple(eccodes.codes_get(g, k) for k in ("discipline", "parameterCategory", "parameterNumber"))
            if key in PARAM:
                ny, nx = eccodes.codes_get(g, "Ny"), eccodes.codes_get(g, "Nx")
                arr[PARAM[key]] = eccodes.codes_get_values(g).reshape(ny, nx).astype("float32")
                if "lat" not in arr:
                    arr["lat"] = eccodes.codes_get_array(g, "latitudes").reshape(ny, nx)
                    lo = eccodes.codes_get_array(g, "longitudes").reshape(ny, nx); arr["lon"] = lo - 360 * (lo > 180)
            eccodes.codes_release(g)
    lat, lon = arr.pop("lat"), arr.pop("lon")
    m = (lon > LON[0]) & (lon < LON[1]) & (lat > LAT[0]) & (lat < LAT[1])
    ii, jj = np.where(m); sl = (slice(ii.min(), ii.max() + 1), slice(jj.min(), jj.max() + 1))
    assert set(arr) == set(PARAM.values()), arr.keys()
    np.savez_compressed(p, lat=lat[sl].astype("float32"), lon=lon[sl].astype("float32"), **{k: v[sl] for k, v in arr.items()})
    pathlib.Path(f).unlink(); return p

def runs(start, end):   # issue times every 6h
    return pd.date_range(start, end, freq="6h")

if __name__ == "__main__":
    start, end = sys.argv[1], sys.argv[2]
    jobs = [(r, f) for r in runs(start, end) for f in LEADS]
    print(len(jobs), "files", flush=True)
    def go(j):
        try: fetch(*j); return None
        except Exception as e: return (j, repr(e)[:200])
    with ThreadPoolExecutor(4) as ex:
        for i, res in enumerate(ex.map(go, jobs)):
            if res: print("FAIL", res, flush=True)
            if i % 20 == 0: print(i, json.loads(pathlib.Path("data/download_ledger.json").read_text()), flush=True)
