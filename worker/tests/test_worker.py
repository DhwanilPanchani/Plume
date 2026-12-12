import json, pathlib, subprocess, sys
import numpy as np, pytest, zarr
ROOT = pathlib.Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "worker"))
from plume_worker import decode as D, extract as E, units

FIX = ROOT / "tests" / "fixtures"

def test_unit_rule_boundaries():
    assert units.detect_scale(80.3) == (1.0, False)            # ug/m3 smoke file
    assert units.detect_scale(25.0) == (1.0, False)            # cleanest ug/m3 file seen (Dec 2021)
    assert units.detect_scale(5.6e-6) == (1e9, True)           # largest kg/m3 file seen (Aug 2023)
    assert units.detect_scale(8e-8) == (1e9, True)

def test_roundtrip_2021_like_not_corrected(tmp_path):
    r = D.decode_to_zarr(FIX / "hrrr_2021_like.grib2", tmp_path / "a.zarr", "2021-08-10T12:00:00", 3)
    assert r["corrected"] is False and r["unit_scale"] == 1.0
    g = zarr.open_group(str(tmp_path / "a.zarr"), mode="r")
    assert g["smoke_sfc"].shape == (20, 20)
    assert g["smoke_sfc"][:].max() == pytest.approx(80.3, rel=1e-4)       # round trip preserves ug/m3 values
    assert g["smoke_col"][:].max() == pytest.approx(240.9, rel=1e-3)       # kg/m2 -> mg/m2
    assert g["u10"][0, 0] == pytest.approx(2.5) and g["v10"][0, 0] == pytest.approx(-1.5)
    assert g.attrs["units"]["smoke_sfc"] == "ug/m3"

def test_2022_like_corrected_matches_2021(tmp_path):
    a = D.decode_to_zarr(FIX / "hrrr_2021_like.grib2", tmp_path / "a.zarr", "2021-08-10T12:00:00", 3)
    b = D.decode_to_zarr(FIX / "hrrr_2022_like.grib2", tmp_path / "b.zarr", "2022-09-10T12:00:00", 3)
    assert b["corrected"] is True and b["unit_scale"] == 1e9 and b["stored_max"] < 1e-6
    sa = zarr.open_group(str(tmp_path / "a.zarr"))["smoke_sfc"][:]; sb = zarr.open_group(str(tmp_path / "b.zarr"))["smoke_sfc"][:]
    np.testing.assert_allclose(sb, sa, rtol=2e-3, atol=1e-3)               # same physical field after normalisation

def test_extract_sites(tmp_path):
    D.decode_to_zarr(FIX / "hrrr_2021_like.grib2", tmp_path / "a.zarr", "2021-08-10T12:00:00", 3)
    # grid: lat 40.0 -> 38.1 (row 0..19), lon -122.0 -> -120.1; peak at (row 8, col 10) = (39.2, -121.0)
    sites = [{"id": 1, "lat": 39.2, "lon": -121.0}, {"id": 2, "lat": 45.0, "lon": -110.0}]
    out = E.extract(tmp_path / "a.zarr", sites)
    f1, f2 = out["features"]
    assert f1["smoke_sfc"] == pytest.approx(80.3, rel=1e-3) and f1["smoke_sfc_max3"] >= f1["smoke_sfc_mean3"]
    assert f1["wind_u"] == pytest.approx(2.5) and f1["wind_v"] == pytest.approx(-1.5)
    assert f2["smoke_sfc"] is None                                          # site outside the cached region

def test_worker_cli_decode_jsonl(tmp_path):
    req = json.dumps({"run": "2022-09-10T12:00:00", "lead": 3})
    p = subprocess.run([sys.executable, "-I", str(ROOT / "worker" / "hrrr_worker.py"), "decode", "--zarr-root", str(tmp_path),
                        "--grib", str(FIX / "hrrr_2022_like.grib2")], input=req + "\n", capture_output=True, text=True, check=True)
    res = json.loads(p.stdout.strip())
    assert res["status"] == "ok" and res["corrected"] is True and pathlib.Path(res["zarr"]).name == "2022091012_f03.zarr"
    assert "unit_correction_fired" in p.stderr                              # the correction is logged when it fires
