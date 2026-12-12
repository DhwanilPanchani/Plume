"""Herbie byte-range fetch of just the 4 needed HRRR fields (~6.5 MB/file instead of ~150 MB)."""
import pathlib, warnings
warnings.filterwarnings("ignore")
SEARCH = r":(MASSDEN:8 m above ground|COLMD:entire atmosphere.*|UGRD:10 m above ground|VGRD:10 m above ground):\d+ hour fcst"

def fetch_subset(run_ts, lead: int, raw_dir) -> pathlib.Path:
    from herbie import Herbie
    H = Herbie(run_ts, model="hrrr", product="sfc", fxx=lead, save_dir=str(raw_dir), verbose=False)
    return pathlib.Path(H.download(SEARCH, verbose=False))
