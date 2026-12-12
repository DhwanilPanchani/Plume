"""Tests for the demo raster/wind bake (worker/plume_worker/bake.py, palette.py)."""
import csv, datetime as dt, json, pathlib, re, sys
import numpy as np, pytest
from PIL import Image
from scipy.spatial import cKDTree

ROOT = pathlib.Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "worker"))
from plume_worker import bake, palette, units  # noqa: E402

ASSETS = ROOT / "data" / "demo_assets"
CROP = ROOT / "data" / "hrrr_crop"
ZARR = ROOT / "data" / "zarr" / "hrrr"
needs_assets = pytest.mark.skipif(not (ASSETS / "manifest.json").exists(), reason="demo assets not baked (scripts/demo.sh)")


def merc_row(man, lat):
    """Image row of a latitude when rows are evenly spaced in Web Mercator y between the bounds."""
    b = man["smoke"]["bounds"]; yn, ys = bake.merc_y(b["north"]), bake.merc_y(b["south"])
    return int((yn - bake.merc_y(lat)) / (yn - ys) * man["smoke"]["height"])


# ---------------------------------------------------------------- palette: no invented colors
def test_palette_constants_match_the_frontend_sources():
    color_ts = (ROOT / "frontend/src/lib/color.ts").read_text()
    ramp = [(float(m[0]), (int(m[1], 16), int(m[2], 16), int(m[3], 16))) for m in re.findall(r"\[([\d.]+), \[0x(\w\w), 0x(\w\w), 0x(\w\w)\]\]", color_ts)]
    assert ramp == palette.RAMP, "palette.RAMP drifted from frontend/src/lib/color.ts"
    aqi_ts = (ROOT / "frontend/src/lib/aqi.ts").read_text()
    mins = [float(x) for x in re.findall(r"min: ([\d.]+),", aqi_ts)]
    assert mins == palette.AQI_MINS, "palette.AQI_MINS drifted from frontend/src/lib/aqi.ts"
    labels = re.findall(r"label: '([^']+)'", aqi_ts)
    assert labels == palette.AQI_LABELS


def test_sentinel_bounds_match_the_go_sentinel():
    go = (ROOT / "internal/sentinel/sentinel.go").read_text()
    assert float(re.search(r"MinFieldMax\s*=\s*([\d.e+]+)", go)[1]) == bake.MIN_FIELD_MAX
    assert float(re.search(r"MaxFieldMax\s*=\s*([\d.e+]+)", go)[1]) == bake.MAX_FIELD_MAX


def test_palette_is_monotone_and_anchored_at_the_aqi_breakpoints():
    pal = palette.palette_rgba()
    assert pal[0][3] == 0 and len(pal) == palette.LEVELS + 1
    assert palette.to_index(np.array([0.2, 0.99]))[0] == 0 and palette.to_index(np.array([0.2, 0.99]))[1] == 0   # clean air transparent
    idx = palette.to_index(np.array([5.0, 9.1, 35.5, 55.5, 125.5, 225.5, 5000.0]))
    assert list(idx) == sorted(idx) and idx[-1] == palette.LEVELS
    for c, t in zip(palette.AQI_MINS, palette.T_AT_BREAK):                  # index -> concentration round trip within one step
        assert abs(palette.index_to_conc(int(palette.to_index(np.array([max(c, 1.0)]))[0])) - max(c, 1.0)) < 3.0
    lum = lambda c: 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2]
    ls = [lum(pal[i][:3]) for i in range(1, len(pal))]
    assert all(b >= a - 1.0 for a, b in zip(ls, ls[1:])), "ramp luminance must rise with concentration (colorblind-safe ordering)"


# ---------------------------------------------------------------- unit fix: same as decode.py
def test_unit_fix_is_decode_pys_detect_scale():
    raw = np.array([[1e-7, 3.4e-6]], dtype="float32")        # true kg/m3 archive file
    out, scale, corrected, stored_max, fmax = bake.corrected_smoke(raw)
    assert (scale, corrected) == units.detect_scale(float(raw.max())) == (1e9, True)
    assert np.allclose(out, raw * 1e9) and abs(fmax - 3400.0) < 1
    ug = np.array([[2.0, 80.0]], dtype="float32")             # an old-style file already in ug/m3
    out, scale, corrected, *_ = bake.corrected_smoke(ug)
    assert (scale, corrected) == (1.0, False) and np.array_equal(out, ug)


def test_implausible_field_is_refused_not_baked():
    with pytest.raises(bake.Implausible):
        bake.corrected_smoke(np.array([[1e-14, 2e-14]], dtype="float32"))     # corrected max 2e-5 ug/m3: correction wrong
    with pytest.raises(bake.Implausible):
        bake.corrected_smoke(np.array([[1.0, 5e6]], dtype="float32"))          # absurdly high


# ---------------------------------------------------------------- synthetic end-to-end bake
def _synthetic_crop(d, n=60, theta_deg=14.0):
    """A small rotated (Lambert-like) grid with analytic fields: smoke = 50 + 40*(lon+120) ug/m3 (stored as kg/m3), wind grid-relative (10, 0)."""
    th = np.radians(theta_deg)
    jj, ii = np.meshgrid(np.arange(n), np.arange(n))
    x, y = (jj - n / 2) * 0.03, (ii - n / 2) * 0.03
    lon = -120 + (x * np.cos(th) - y * np.sin(th)) / np.cos(np.radians(40))     # physical (conformal) grid: 1 deg lon is shorter than 1 deg lat
    lat = 40 + x * np.sin(th) + y * np.cos(th)
    smoke_ug = 50 + 40 * (lon + 120)
    for name, scale in (("2023081700_f01.npz", 1.0), ("2023081700_f03.npz", 0.5), ("2023081702_f01.npz", 0.25)):
        np.savez(d / name, lat=lat.astype("float32"), lon=lon.astype("float32"), smoke_sfc=(smoke_ug * scale * 1e-9).astype("float32"),
                 u10=np.full((n, n), 10, "float32"), v10=np.zeros((n, n), "float32"), smoke_col=np.zeros((n, n), "float32"))
    return lat, lon


@pytest.fixture(scope="module")
def synth(tmp_path_factory):
    d = tmp_path_factory.mktemp("crop"); out = tmp_path_factory.mktemp("assets")
    _synthetic_crop(d)
    b = {"west": -120.3, "east": -119.7, "south": 39.7, "north": 40.3}
    man = bake.bake(d, out, dt.datetime(2023, 8, 17, 0), dt.datetime(2023, 8, 17, 6), bounds=b, log=lambda *_: None)
    return man, out, b


def test_synthetic_manifest_and_freshest_run_wins(synth):
    man, out, _ = synth
    times = [f["time"] for f in man["frames"]]
    assert times == ["2023-08-17T01:00:00Z", "2023-08-17T03:00:00Z"]      # 00Z+f03 and 02Z+f01 both valid at 03Z: one frame
    f03 = man["frames"][1]
    assert (f03["lead_h"], f03["source"]) == (1, "2023081702_f01.npz")    # the shorter lead (fresher run) wins
    assert all((out / f["smoke"]).exists() and (out / f["wind"]).exists() for f in man["frames"])
    assert all(f["unit_corrected"] and f["unit_scale"] == 1e9 for f in man["frames"])


def test_synthetic_png_bounds_and_values(synth):
    man, out, b = synth
    f = man["frames"][0]                                               # 00Z f01: smoke = 50 + 40*(lon+120)
    im = Image.open(out / f["smoke"]); idx = np.array(im)
    assert im.size == (man["smoke"]["width"], man["smoke"]["height"]) and im.mode == "P"
    for lon, lat in [(-120.0, 40.0), (-119.9, 40.1), (-120.2, 39.9), (-119.8, 40.2)]:
        col = int((lon - b["west"]) / man["smoke"]["dlon"]); row = merc_row(man, lat)   # row 0 = north, rows even in Mercator y
        want = 50 + 40 * (lon + 120)
        got = palette.index_to_conc(int(idx[row, col]))
        assert abs(got - want) < max(3.0, 0.1 * want), (lon, lat, got, want)
    # north-up: the west edge has the lowest values; the same lat row increases eastwards
    r = merc_row(man, 40.0)
    assert idx[r, 5] < idx[r, -5]
    # the colors really are the palette's (RGBA from the file == palette entry)
    rgba = np.array(im.convert("RGBA"))[r, 7]
    assert tuple(rgba) == palette.palette_rgba()[int(idx[r, 7])]


def test_synthetic_wind_is_rotated_to_earth_frame_and_small(synth):
    man, out, _ = synth
    w = json.loads((out / man["frames"][0]["wind"]).read_text())
    u, v = np.array(w["u"]).reshape(w["ny"], w["nx"]), np.array(w["v"]).reshape(w["ny"], w["nx"])
    th = np.radians(14.0)    # constant grid-relative (10, 0) with grid x-axis 14 deg north of east => earth (10cos, 10sin)
    cy, cx = w["ny"] // 2, w["nx"] // 2
    assert abs(u[cy, cx] - 10 * np.cos(th)) < 0.25 and abs(v[cy, cx] - 10 * np.sin(th)) < 0.25
    assert abs(np.hypot(u[cy, cx], v[cy, cx]) - 10) < 0.15                 # rotation preserves speed
    assert man["frames"][0]["wind_bytes"] < bake.WIND_BUDGET_BYTES


def test_partial_window_is_refused(tmp_path):
    _synthetic_crop(tmp_path)
    with pytest.raises(SystemExit):
        bake.bake(tmp_path, tmp_path / "o", dt.datetime(2023, 8, 17, 0), dt.datetime(2023, 8, 17, 6), expect_frames=169, log=lambda *_: None)


def test_grid_angle_matches_lambert_theory_on_the_real_grid():
    if not (CROP / "2023082012_f06.npz").exists():
        pytest.skip("no crop files")
    z = np.load(CROP / "2023082012_f06.npz")
    ang = np.degrees(bake.grid_angle(z["lat"], z["lon"]))
    for lo in (-124, -120, -116):                                        # HRRR is Lambert conformal, standard parallel 38.5N, lon0 -97.5
        i = np.argmin(abs(z["lon"] - lo) + abs(z["lat"] - 42))
        assert abs(abs(ang.ravel()[i]) - np.sin(np.radians(38.5)) * abs(lo + 97.5)) < 0.5


# ---------------------------------------------------------------- the real baked assets
@needs_assets
def test_manifest_is_complete_169_frames_with_every_file():
    m = json.loads((ASSETS / "manifest.json").read_text())
    assert m["frame_count"] == 169 and len(m["frames"]) == 169 and m["complete"]
    times = [f["time"] for f in m["frames"]]
    assert len(set(times)) == 169 and times == sorted(times)
    assert times[0] == "2023-08-17T01:00:00Z" and times[-1] == "2023-08-31T06:00:00Z"
    for f in m["frames"]:
        assert (ASSETS / f["smoke"]).stat().st_size == f["smoke_bytes"] > 0
        assert (ASSETS / f["wind"]).stat().st_size == f["wind_bytes"] > 0
    assert all(f["unit_corrected"] for f in m["frames"])                  # the whole Aug-2023 window is true-kg/m3 archive data


@needs_assets
def test_wind_files_fit_the_size_budget_and_are_well_formed():
    m = json.loads((ASSETS / "manifest.json").read_text())
    for f in m["frames"]:
        b = (ASSETS / f["wind"]).read_bytes()
        assert len(b) < 200_000, (f["wind"], len(b))
        w = json.loads(b)
        assert len(w["u"]) == len(w["v"]) == w["nx"] * w["ny"] and np.isfinite(w["u"]).all() and max(map(abs, w["u"] + w["v"])) < 80


@needs_assets
def test_png_pixels_match_the_source_field_at_known_sites():
    """Spot check: pixel -> concentration at real monitor locations vs the unit-corrected native cell (3 frames, smoky sites)."""
    m = json.loads((ASSETS / "manifest.json").read_text()); sb = m["smoke"]["bounds"]
    sites = [(float(r["lat"]), float(r["lon"]), r["name"]) for r in csv.DictReader(open(ROOT / "data/sites.csv"))]
    checked = 0
    for k in (20, 80, 140):
        f = m["frames"][k]
        z = np.load(CROP / f["source"]); native, *_ = bake.corrected_smoke(z["smoke_sfc"])
        tree = cKDTree(np.c_[z["lat"].ravel(), z["lon"].ravel()]); idx = np.array(Image.open(ASSETS / f["smoke"]))
        assert idx.shape == (m["smoke"]["height"], m["smoke"]["width"])
        for lat, lon, name in sites:
            if not (sb["west"] < lon < sb["east"] and sb["south"] < lat < sb["north"]):
                continue
            _, j = tree.query([lat, lon]); want = float(native.ravel()[j])
            row = merc_row(m, lat); col = int((lon - sb["west"]) / m["smoke"]["dlon"])
            got = palette.index_to_conc(int(idx[row, col]))
            if want < 1.0:
                assert got < 3.0, (name, got, want)      # clean air stays (nearly) transparent
            else:
                assert abs(got - want) <= max(4.0, 0.25 * want), (f["time"], name, got, want)   # bilinear vs nearest + palette step
                checked += 1
    assert checked > 30


@needs_assets
@pytest.mark.skipif(not ZARR.exists(), reason="no zarr cache to cross-check against")
def test_npz_unit_fix_equals_decode_pys_zarr_output():
    """The independent copy (.npz + units.detect_scale) must equal what decode.py wrote to the Zarr cache for the same run/lead."""
    import zarr
    n = 0
    for p in sorted(CROP.glob("20230821*_f0[16].npz"))[:4] + sorted(CROP.glob("20230828*_f12.npz"))[:2]:
        zp = ZARR / (p.stem + ".zarr")
        if not zp.exists():
            continue
        g = zarr.open_group(str(zp), mode="r")
        mine, scale, corrected, *_ = bake.corrected_smoke(np.load(p)["smoke_sfc"])
        assert corrected == bool(g.attrs["corrected"]) and scale == float(g.attrs["unit_scale"])
        assert np.allclose(mine, g["smoke_sfc"][:], rtol=1e-5)
        n += 1
    assert n >= 4


def test_smoke_rows_are_even_in_mercator_y_not_in_degrees_and_bounds_are_unchanged(synth):
    man, out, b = synth
    sm = man["smoke"]
    assert sm["bounds"] == b and sm["row_spacing"] == "web_mercator_y"          # stored bounds still the plate corners
    # the latitude of every row centre, recovered from the stored spacing, is evenly spaced in Mercator y and NOT in degrees
    yn = bake.merc_y(b["north"]); ys = bake.merc_y(b["south"])
    ycent = yn - (np.arange(sm["height"]) + 0.5) * (yn - ys) / sm["height"]
    lats = bake.merc_lat(ycent)
    assert np.allclose(np.diff(bake.merc_y(lats)), -(yn - ys) / sm["height"])
    assert np.ptp(np.diff(lats)) > 0                                            # degrees per row varies (it shrinks going north)
    # the outer edges of the first/last row are the bounds
    assert abs(bake.merc_lat(yn) - b["north"]) < 1e-9 and abs(bake.merc_lat(yn - sm["height"] * (yn - ys) / sm["height"]) - b["south"]) < 1e-9


def test_mercator_row_helpers_round_trip():
    lat = np.array([31.0, 40.0, 49.99])
    assert np.allclose(bake.merc_lat(bake.merc_y(lat)), lat)


@needs_assets
def test_real_manifest_uses_mercator_rows_with_the_same_bounds():
    m = json.loads((ASSETS / "manifest.json").read_text())
    assert m["smoke"]["row_spacing"] == "web_mercator_y"
    assert m["smoke"]["bounds"] == {"west": -127.0, "east": -112.0, "south": 31.0, "north": 50.0}
    assert m["wind"]["bounds"] == m["smoke"]["bounds"]
