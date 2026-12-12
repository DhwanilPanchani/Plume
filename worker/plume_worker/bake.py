"""Bake STATIC demo assets (smoke PNGs + wind vectors) from the Phase 0 archive copies in data/hrrr_crop/*.npz.

Deliberately NOT sourced from data/zarr/hrrr (the rolling cache, which the 30-day retention prune may delete).
For every distinct valid time in the window it picks the file with the shortest lead (the freshest run), applies the SAME
unit correction as decode.py (units.detect_scale on the file's field max) plus the sentinel's field-max plausibility bounds,
reprojects the native Lambert grid onto a regular grid (Delaunay + barycentric weights, computed once): columns even in
longitude, smoke rows even in Web Mercator y so the PNG can be stretched over its bounds on a web map; wind is a coarse regular lat/lon grid, and writes:
  smoke/<time>.png   indexed+transparent PNG, ug/m3 colored with palette.py        (north-up, Mercator-spaced rows)
  wind/<time>.json   10 m wind, EARTH-relative u/v (m/s) on a coarser regular grid  (north->south rows)
  manifest.json      times, files, bounds, resolutions, per-frame provenance
"""
import datetime as dt, json, pathlib, re, time
import numpy as np
from PIL import Image
from scipy.ndimage import uniform_filter
from scipy.spatial import Delaunay
from . import palette, units

NAME_RE = re.compile(r"^(\d{10})_f(\d{2})\.npz$")
# Same bounds as internal/sentinel (MinFieldMax / MaxFieldMax): the corrected regional max must be a plausible ug/m3 value.
MIN_FIELD_MAX, MAX_FIELD_MAX = 1.0, 1e5
DEFAULT_BOUNDS = {"west": -127.0, "east": -112.0, "south": 31.0, "north": 50.0}
SMOKE_DLON, SMOKE_DLAT = 0.04, 0.03   # ~3.3 km: about the native 3 km
WIND_D = 0.2                           # ~18 km
WIND_BUDGET_BYTES = 200_000
FMT = "%Y%m%dT%H%MZ"


class Implausible(ValueError):
    """A file's corrected field max is outside [1, 1e5] ug/m3: unit correction wrong or missing. Never baked silently."""


def list_frames(crop_dir, start: dt.datetime, end: dt.datetime):
    """{valid_time: (lead, path, run)} choosing the shortest lead per valid time, for runs in [start, end]."""
    best = {}
    for p in sorted(pathlib.Path(crop_dir).glob("*.npz")):
        m = NAME_RE.match(p.name)
        if not m:
            continue
        run = dt.datetime.strptime(m[1], "%Y%m%d%H"); lead = int(m[2])
        if not (start <= run <= end):
            continue
        v = run + dt.timedelta(hours=lead)
        if v not in best or lead < best[v][0]:
            best[v] = (lead, p, run)
    return dict(sorted(best.items()))


def grid_angle(lat, lon):
    """Angle (radians) of the grid's +x axis relative to east at every cell, from the stored lat/lon arrays (no projection params)."""
    dlat = np.gradient(lat.astype("float64"), axis=1)
    dlon = np.gradient(lon.astype("float64"), axis=1) * np.cos(np.radians(lat))
    return np.arctan2(dlat, dlon)


def to_earth_winds(u, v, ang):
    """HRRR 10 m winds are grid-relative on the Lambert grid: rotate to east/north components."""
    c, s = np.cos(ang), np.sin(ang)
    return u * c - v * s, u * s + v * c


def merc_y(lat):
    """Web Mercator y (radians on the unit sphere) of a latitude in degrees."""
    return np.log(np.tan(np.pi / 4 + np.radians(lat) / 2))


def merc_lat(y):
    """Inverse of merc_y: latitude in degrees."""
    return np.degrees(2 * np.arctan(np.exp(y)) - np.pi / 2)


class Regridder:
    """Native grid (lat/lon arrays) -> regular target grid. Triangulate once, then each frame is a gather + weights.
    Columns are always evenly spaced in longitude (linear in Web Mercator x). Rows are evenly spaced in degrees of latitude, or,
    with mercator_rows=True, evenly spaced in Web Mercator y (what MapLibre/deck.gl assume when they stretch an image over bounds)."""

    def __init__(self, lat, lon, west, east, south, north, dlon, dlat, mercator_rows=False, ny=None):
        self.nx = int(round((east - west) / dlon)); self.ny = ny or int(round((north - south) / dlat))
        self.lons = west + (np.arange(self.nx) + 0.5) * dlon                 # cell centres
        if mercator_rows:
            yn, ys = float(merc_y(north)), float(merc_y(south)); self.dy = (yn - ys) / self.ny
            self.lats = merc_lat(yn - (np.arange(self.ny) + 0.5) * self.dy)  # row 0 = north
        else:
            self.dy = None
            self.lats = north - (np.arange(self.ny) + 0.5) * dlat
        margin = 0.6
        m = (lon > west - margin) & (lon < east + margin) & (lat > south - margin) & (lat < north + margin)
        self.src_idx = np.flatnonzero(m.ravel())
        pts = np.c_[lon.ravel()[self.src_idx], lat.ravel()[self.src_idx]].astype("float64")
        tri = Delaunay(pts)
        gx, gy = np.meshgrid(self.lons, self.lats)
        q = np.c_[gx.ravel(), gy.ravel()]
        s = tri.find_simplex(q)
        self.inside = s >= 0
        s0 = np.where(self.inside, s, 0)
        T = tri.transform[s0]
        b = np.einsum("nij,nj->ni", T[:, :2, :], q - T[:, 2, :])
        self.w = np.c_[b, 1 - b.sum(axis=1)]
        self.v = tri.simplices[s0]

    def __call__(self, field):
        f = field.ravel()[self.src_idx].astype("float64")
        out = (f[self.v] * self.w).sum(axis=1)
        out[~self.inside] = np.nan
        return out.reshape(self.ny, self.nx)


def load_frame(path):
    z = np.load(path)
    return {k: z[k] for k in ("lat", "lon", "smoke_sfc", "u10", "v10")}


def corrected_smoke(raw):
    """Unit fix: identical call to decode.py (units.detect_scale on the field max), then the sentinel's plausibility bounds."""
    stored_max = float(np.nanmax(raw))
    scale, corrected = units.detect_scale(stored_max)
    out = (raw * scale).astype("float32")
    m = float(np.nanmax(out))
    if not (MIN_FIELD_MAX <= m <= MAX_FIELD_MAX):
        raise Implausible(f"corrected field max {m:.3g} ug/m3 outside [{MIN_FIELD_MAX}, {MAX_FIELD_MAX:.0e}] (stored max {stored_max:.3g}, scale {scale:g})")
    return out, scale, corrected, stored_max, m


def write_png(idx, path):
    im = Image.fromarray(idx, mode="P")
    pal = palette.palette_rgba()
    im.putpalette([c for rgba in pal for c in rgba[:3]])
    im.save(path, format="PNG", optimize=True, transparency=bytes(rgba[3] for rgba in pal))


def bake(crop_dir, out_dir, start, end, bounds=None, expect_frames=None, log=print):
    t0 = time.time()
    bounds = bounds or DEFAULT_BOUNDS
    frames = list_frames(crop_dir, start, end)
    if not frames:
        raise SystemExit(f"no .npz frames for runs in [{start}, {end}] under {crop_dir}")
    if expect_frames is not None and len(frames) != expect_frames:
        raise SystemExit(f"expected {expect_frames} distinct valid times, found {len(frames)}: refusing to bake a partial window")
    out = pathlib.Path(out_dir); (out / "smoke").mkdir(parents=True, exist_ok=True); (out / "wind").mkdir(exist_ok=True)
    first = load_frame(next(iter(frames.values()))[1]); lat, lon = first["lat"], first["lon"]
    ang = grid_angle(lat, lon)
    sm = Regridder(lat, lon, bounds["west"], bounds["east"], bounds["south"], bounds["north"], SMOKE_DLON, SMOKE_DLAT, mercator_rows=True)
    wd = Regridder(lat, lon, bounds["west"], bounds["east"], bounds["south"], bounds["north"], WIND_D, WIND_D)
    log(f"grid {lat.shape} -> smoke {sm.nx}x{sm.ny} @ {SMOKE_DLON}x{SMOKE_DLAT} deg, wind {wd.nx}x{wd.ny} @ {WIND_D} deg; {len(frames)} frames")
    entries = []
    for n, (vt, (lead, p, run)) in enumerate(frames.items()):
        f = load_frame(p)
        if f["lat"].shape != lat.shape or not (np.allclose(f["lat"][[0, -1], [0, -1]], lat[[0, -1], [0, -1]]) and np.allclose(f["lon"][[0, -1], [0, -1]], lon[[0, -1], [0, -1]])):
            raise ValueError(f"{p.name}: grid differs from the first file's grid; refusing to mix grids")
        smoke, scale, corrected, stored_max, fmax = corrected_smoke(f["smoke_sfc"])
        key = vt.strftime(FMT)
        write_png(palette.to_index(sm(smoke)), out / "smoke" / f"{key}.png")
        ue, ve = to_earth_winds(f["u10"], f["v10"], ang)
        ue, ve = uniform_filter(ue, size=5, mode="nearest"), uniform_filter(ve, size=5, mode="nearest")   # ~15 km mean: coarse grid, no aliasing
        U, V = np.nan_to_num(wd(ue)), np.nan_to_num(wd(ve))
        wj = {"time": vt.strftime("%Y-%m-%dT%H:%M:%SZ"), "nx": wd.nx, "ny": wd.ny, "west": bounds["west"], "north": bounds["north"], "dlon": WIND_D, "dlat": WIND_D,
              "units": "m/s", "frame": "earth-relative (u east, v north)", "row_order": "north_to_south",
              "u": np.round(U, 1).ravel().tolist(), "v": np.round(V, 1).ravel().tolist()}
        wbytes = json.dumps(wj, separators=(",", ":")).encode()
        if len(wbytes) > WIND_BUDGET_BYTES:
            raise ValueError(f"wind frame {key} is {len(wbytes)} bytes, over the {WIND_BUDGET_BYTES} budget")
        (out / "wind" / f"{key}.json").write_bytes(wbytes)
        entries.append({"time": wj["time"], "smoke": f"smoke/{key}.png", "wind": f"wind/{key}.json", "run": run.strftime("%Y-%m-%dT%H:%M:%SZ"), "lead_h": lead,
                        "source": p.name, "unit_scale": scale, "unit_corrected": corrected, "stored_max": stored_max, "max_ugm3": round(fmax, 2),
                        "smoke_bytes": (out / "smoke" / f"{key}.png").stat().st_size, "wind_bytes": len(wbytes)})
        if n % 20 == 0:
            log(f"  {n + 1}/{len(frames)} {key} (run {run:%m-%d %HZ} f{lead:02d}, max {fmax:.0f} ug/m3{', unit fix' if corrected else ''})")
    manifest = {
        "version": 1, "generated_at": dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "source": {"dir": str(crop_dir), "note": "Phase 0 archive copies (.npz); NOT the rolling Zarr cache"},
        "window": {"runs_from": start.strftime("%Y-%m-%dT%H:%M:%SZ"), "runs_to": end.strftime("%Y-%m-%dT%H:%M:%SZ")},
        "frame_count": len(entries), "complete": expect_frames is None or len(entries) == expect_frames,
        "selection": "one frame per valid time, shortest lead (freshest run) wins",
        "smoke": {"bounds": bounds, "width": sm.nx, "height": sm.ny, "dlon": SMOKE_DLON, "dy_mercator": sm.dy, "row_spacing": "web_mercator_y",
                  "projection": "columns evenly spaced in longitude, rows evenly spaced in Web Mercator y, north-up; bounds are the outer edges of the image",
                  "units": "ug/m3 (HRRR MASSDEN, 8 m above ground)", "min_visible_ugm3": palette.MIN_VISIBLE, "legend": palette.legend()},
        "wind": {"bounds": bounds, "nx": wd.nx, "ny": wd.ny, "dlon": WIND_D, "dlat": WIND_D, "units": "m/s", "level": "10 m above ground",
                 "frame": "earth-relative; HRRR grid-relative components rotated using the stored lat/lon grid", "row_order": "north_to_south"},
        "frames": entries,
    }
    (out / "manifest.json").write_text(json.dumps(manifest, indent=1))
    total = sum(p.stat().st_size for p in out.rglob("*") if p.is_file())
    log(f"baked {len(entries)} frames in {time.time() - t0:.0f}s; {total / 1e6:.1f} MB in {out}")
    return manifest
