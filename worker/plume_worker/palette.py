"""PM2.5 (ug/m3) -> color for the smoke raster, built from the SAME pieces the site markers use (no new color scale):

  * the marker ramp: frontend/src/lib/color.ts RAMP (viridis-like, luminance-monotone, colorblind-safe, brighter = worse)
  * the EPA AQI PM2.5 breakpoints: frontend/src/lib/aqi.ts (2024 revision; 35.5 and 55.5 are the two forecast thresholds)

The ramp position t is piecewise-linear in concentration and passes through the AQI breakpoints at evenly spaced stops, so
"Unhealthy for Sensitive Groups" starts at the same hue the legend of the markers shows at that position. The values below are
duplicated from the TypeScript for the Python worker; worker/tests/test_bake.py parses the .ts files and fails if they drift.
"""
import numpy as np

# frontend/src/lib/color.ts RAMP
RAMP = [(0.0, (0x46, 0x32, 0x7e)), (0.25, (0x36, 0x5c, 0x8d)), (0.5, (0x1f, 0xa1, 0x87)), (0.75, (0x9f, 0xda, 0x3a)), (1.0, (0xfd, 0xe7, 0x25))]
# frontend/src/lib/aqi.ts AQI_CATEGORIES lower bounds (ug/m3): good, moderate, USG, unhealthy, very unhealthy, hazardous
AQI_MINS = [0.0, 9.1, 35.5, 55.5, 125.5, 225.5]
AQI_LABELS = ["Good", "Moderate", "Unhealthy for Sensitive Groups", "Unhealthy", "Very Unhealthy", "Hazardous"]
# ramp position of each AQI breakpoint (evenly spaced; 225.5+ saturates at the top of the ramp)
T_AT_BREAK = [0.0, 0.2, 0.4, 0.6, 0.8, 1.0]

MIN_VISIBLE = 1.0      # below this the cell is fully transparent (clean air: let the basemap show)
FULL_ALPHA_AT = 9.1    # alpha fades in from MIN_VISIBLE and is at its maximum from the Moderate breakpoint up
ALPHA_MAX = 200        # of 255: the basemap stays readable under thick smoke
LEVELS = 255           # palette index 0 = transparent, 1..255 = ramp positions


def ramp_color(t: float) -> tuple[int, int, int]:
    """Same interpolation as color.ts rampColor (linear per channel, rounded)."""
    t = min(1.0, max(0.0, t))
    for i in range(1, len(RAMP)):
        t1, c1 = RAMP[i]
        if t <= t1:
            t0, c0 = RAMP[i - 1]
            f = (t - t0) / (t1 - t0)
            return tuple(int(round(c0[k] + (c1[k] - c0[k]) * f)) for k in range(3))  # type: ignore[return-value]
    return RAMP[-1][1]


def conc_to_t(c):
    return np.interp(c, AQI_MINS, T_AT_BREAK)


def t_to_conc(t):
    return np.interp(t, T_AT_BREAK, AQI_MINS)


def to_index(conc: np.ndarray) -> np.ndarray:
    """ug/m3 field -> uint8 palette indices (0 = transparent)."""
    idx = 1 + np.rint(conc_to_t(np.nan_to_num(conc, nan=0.0)) * (LEVELS - 1)).astype(np.int32)
    idx[~np.isfinite(conc) | (conc < MIN_VISIBLE)] = 0
    return idx.astype(np.uint8)


def index_to_conc(idx: int) -> float:
    """Inverse of to_index (to within one palette step); 0 -> 0.0."""
    return 0.0 if idx == 0 else float(t_to_conc((idx - 1) / (LEVELS - 1)))


def palette_rgba() -> list[tuple[int, int, int, int]]:
    out = [(0, 0, 0, 0)]
    for i in range(1, LEVELS + 1):
        t = (i - 1) / (LEVELS - 1)
        c = float(t_to_conc(t))
        a = int(round(ALPHA_MAX * min(1.0, max(0.0, (c - MIN_VISIBLE) / (FULL_ALPHA_AT - MIN_VISIBLE)))))
        out.append((*ramp_color(t), a))
    return out


def legend() -> list[dict]:
    """AQI category starts with the color the raster uses there (for the frontend legend)."""
    return [{"label": l, "min_ugm3": m, "rgb": list(ramp_color(float(conc_to_t(m))))} for l, m in zip(AQI_LABELS, AQI_MINS)]
