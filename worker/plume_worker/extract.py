"""Zarr + site list -> per-site features (nearest cell, 3x3 mean/max)."""
import pathlib, numpy as np, zarr
from scipy.spatial import cKDTree

def extract(zarr_path, sites):
    g = zarr.open_group(str(zarr_path), mode="r")
    gg = zarr.open_group(str(pathlib.Path(zarr_path).parent / "_grid.zarr"), mode="r")
    lat, lon = gg["lat"][:], gg["lon"][:]
    tree = cKDTree(np.c_[lat.ravel(), lon.ravel()])
    _, flat = tree.query(np.c_[[s["lat"] for s in sites], [s["lon"] for s in sites]])
    ij = np.array(np.unravel_index(flat, lat.shape)).T
    sfc, col, u, v = g["smoke_sfc"][:], g["smoke_col"][:], g["u10"][:], g["v10"][:]
    ny, nx = lat.shape; out = []
    for s, (i, j) in zip(sites, ij):
        win = sfc[max(i - 1, 0):i + 2, max(j - 1, 0):j + 2]
        # reject sites further than ~0.1 deg from any grid cell (outside the cropped region)
        d = np.hypot(lat[i, j] - s["lat"], lon[i, j] - s["lon"])
        ok = d < 0.1
        f = lambda a: float(a) if ok and np.isfinite(a) else None
        out.append({"site_id": s["id"], "smoke_sfc": f(sfc[i, j]), "smoke_sfc_mean3": f(win.mean()), "smoke_sfc_max3": f(win.max()),
                    "smoke_col": f(col[i, j]), "wind_u": f(u[i, j]), "wind_v": f(v[i, j])})
    return {"corrected": bool(g.attrs["corrected"]), "unit_scale": float(g.attrs["unit_scale"]), "features": out}
