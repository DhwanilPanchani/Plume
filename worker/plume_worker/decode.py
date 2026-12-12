"""GRIB2 (HRRR wrfsfc subset) -> cropped, unit-normalised arrays in a Zarr store."""
import pathlib, threading, numpy as np, eccodes, zarr
from . import units

# (discipline, category, number) -> array name. MASSDEN=near-surface smoke, COLMD=column smoke, 10 m wind.
PARAM = {(0, 20, 0): "smoke_sfc", (0, 20, 1): "smoke_col", (0, 2, 2): "u10", (0, 2, 3): "v10"}
BBOX = {"lon": (-125.5, -113.5), "lat": (31.5, 49.5)}   # CA+OR+WA with margin (Lambert grid -> index box)

def read_grib(path):
    arr, lat, lon = {}, None, None
    with open(path, "rb") as fh:
        while g := eccodes.codes_grib_new_from_file(fh):
            key = tuple(eccodes.codes_get(g, k) for k in ("discipline", "parameterCategory", "parameterNumber"))
            if key in PARAM:
                ny, nx = eccodes.codes_get(g, "Ny"), eccodes.codes_get(g, "Nx")
                arr[PARAM[key]] = eccodes.codes_get_values(g).reshape(ny, nx).astype("float32")
                if lat is None:
                    lat = eccodes.codes_get_array(g, "latitudes").reshape(ny, nx).astype("float32")
                    lo = eccodes.codes_get_array(g, "longitudes").reshape(ny, nx); lon = (lo - 360 * (lo > 180)).astype("float32")
            eccodes.codes_release(g)
    missing = set(PARAM.values()) - set(arr)
    if missing: raise ValueError(f"GRIB missing fields: {sorted(missing)}")
    return arr, lat, lon

_GRID_LOCK = threading.Lock()
GRID_NAME = "_grid.zarr"

def _ensure_grid(root: pathlib.Path, lat, lon):
    """lat/lon are identical for every file in a region: store them once per cache root (70% of a store's size otherwise)."""
    gp = root / GRID_NAME
    with _GRID_LOCK:
        if not gp.exists():
            g = zarr.open_group(str(gp), mode="w"); g.create_array("lat", data=lat); g.create_array("lon", data=lon)
            return
        g = zarr.open_group(str(gp), mode="r")
        if g["lat"].shape != lat.shape or not (np.allclose(g["lat"][[0, -1], [0, -1]], lat[[0, -1], [0, -1]]) and np.allclose(g["lon"][[0, -1], [0, -1]], lon[[0, -1], [0, -1]])):
            raise ValueError("grid differs from the cached grid in %s: refusing to mix grids" % root)

def decode_to_zarr(grib_path, out_path, run: str, lead: int, bbox=BBOX):
    arr, lat, lon = read_grib(grib_path)
    stored_max = float(np.nanmax(arr["smoke_sfc"]))
    scale, corrected = units.detect_scale(stored_max)
    if corrected: units.log_fired(run, lead, stored_max)
    m = (lon > bbox["lon"][0]) & (lon < bbox["lon"][1]) & (lat > bbox["lat"][0]) & (lat < bbox["lat"][1])
    ii, jj = np.where(m)
    if ii.size == 0: raise ValueError("bbox does not intersect grid")
    sl = (slice(ii.min(), ii.max() + 1), slice(jj.min(), jj.max() + 1))
    out = pathlib.Path(out_path); out.parent.mkdir(parents=True, exist_ok=True)
    _ensure_grid(out.parent, lat[sl], lon[sl])
    g = zarr.open_group(str(out), mode="w")
    g.create_array("smoke_sfc", data=(arr["smoke_sfc"][sl] * scale).astype("float32"))       # ug/m3
    g.create_array("smoke_col", data=(arr["smoke_col"][sl] * 1e6).astype("float32"))         # kg/m2 -> mg/m2
    g.create_array("u10", data=arr["u10"][sl]); g.create_array("v10", data=arr["v10"][sl])
    g.attrs.update({"run": run, "lead": lead, "unit_scale": scale, "corrected": corrected, "stored_max": stored_max,
                    "units": {"smoke_sfc": "ug/m3", "smoke_col": "mg/m2", "u10": "m/s", "v10": "m/s"}})
    return {"unit_scale": scale, "corrected": corrected, "stored_max": stored_max, "zarr": str(out)}
