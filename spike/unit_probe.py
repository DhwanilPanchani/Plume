"""Bracket when HRRR MASSDEN storage units changed: fetch only MASSDEN (~1 MB) f03 at 12Z on probe dates."""
import sys, warnings, eccodes, numpy as np, pathlib; warnings.filterwarnings("ignore")
sys.path.insert(0, "spike"); from airnow import ledger_add
from herbie import Herbie
for d in sys.argv[1:]:
    H = Herbie(d + " 12:00", model="hrrr", product="sfc", fxx=3, save_dir="data/hrrr_probe", verbose=False)
    f = H.download(r":MASSDEN:8 m above ground:", verbose=False); ledger_add("probe", pathlib.Path(f).stat().st_size)
    with open(f, "rb") as fh:
        g = eccodes.codes_grib_new_from_file(fh); v = eccodes.codes_get_values(g); eccodes.codes_release(g)
    print(d, "median %.3g  p99 %.3g  max %.3g ->" % (np.median(v), np.percentile(v, 99), v.max()), "kg/m3 scale" if np.median(v) < 1e-5 else "ug/m3 scale", flush=True)
    pathlib.Path(f).unlink()
