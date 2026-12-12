"""Generate tiny synthetic HRRR-like GRIB2 fixtures (20x20 regular lat/lon over N. California).
2021-like: MASSDEN stored as ug/m3 (max ~80).  2022-like: identical field stored as true kg/m3 (x1e-9)."""
import sys, pathlib, numpy as np, eccodes
out = pathlib.Path(sys.argv[1] if len(sys.argv) > 1 else "tests/fixtures"); out.mkdir(parents=True, exist_ok=True)
NY = NX = 20
yy, xx = np.mgrid[0:NY, 0:NX]
d2 = (yy - 8) ** 2 + (xx - 10) ** 2
plume = 80 * np.exp(-d2 / 30.0) + 0.3                                   # ug/m3, peak ~80 near (8,10), clean ~0.3 at corners
# clean-air variant: compact plume, EXACTLY near-zero background (HRRR smoke is ~1e-16 far from any fire). The regional max stays
# ~80, so only the (flawed, now removed) "clear-site median must exceed 1e-3" rule could ever have flagged it.
plume_clean = np.where(d2 < 16, 80 * np.exp(-d2 / 30.0), 1e-16)
PLUME = [plume]
FIELDS = {  # (discipline, category, number, typeOfLevel, level): array in "true" units
    (0, 20, 0, "heightAboveGround", 8): lambda s: PLUME[0] * s,                    # MASSDEN
    (0, 20, 1, "entireAtmosphere", 0): lambda s: plume * 3e-6 / 1.0,            # COLMD kg/m2
    (0, 2, 2, "heightAboveGround", 10): lambda s: np.full((NY, NX), 2.5),        # UGRD
    (0, 2, 3, "heightAboveGround", 10): lambda s: np.full((NY, NX), -1.5),       # VGRD
}
def write(path, scale, plume=plume):
    PLUME[0] = plume
    with open(path, "wb") as fh:
        for (d, c, n, lt, lv), f in FIELDS.items():
            g = eccodes.codes_grib_new_from_samples("regular_ll_sfc_grib2")
            for k, v in dict(Ni=NX, Nj=NY, latitudeOfFirstGridPointInDegrees=40.0, latitudeOfLastGridPointInDegrees=38.1,
                             longitudeOfFirstGridPointInDegrees=-122.0, longitudeOfLastGridPointInDegrees=-120.1,
                             iDirectionIncrementInDegrees=0.1, jDirectionIncrementInDegrees=0.1,
                             discipline=d, parameterCategory=c, parameterNumber=n, typeOfFirstFixedSurface=103 if lt == "heightAboveGround" else 10,
                             scaleFactorOfFirstFixedSurface=0, scaledValueOfFirstFixedSurface=lv).items():
                eccodes.codes_set(g, k, v)
            eccodes.codes_set(g, "bitsPerValue", 24)
            vals = f(scale if n == 0 and c == 20 else 1).astype("float64")
            eccodes.codes_set_values(g, vals.ravel()); eccodes.codes_write(g, fh); eccodes.codes_release(g)
write(out / "hrrr_2021_like.grib2", 1.0)      # ug/m3-valued MASSDEN
write(out / "hrrr_2022_like.grib2", 1e-9)     # kg/m3-valued MASSDEN
write(out / "hrrr_2021_cleanair.grib2", 1.0, plume_clean)
write(out / "hrrr_2022_cleanair.grib2", 1e-9, plume_clean)
print("wrote fixtures to", out)
