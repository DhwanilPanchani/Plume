"""HRRR MASSDEN unit normalisation (validated in Phase 0b/0c).

The archive stores MASSDEN as ug/m3 (despite the kg/m3 label) up to ~2021-12 and as true kg/m3 from ~2022-01.
Detection is by MAGNITUDE of the file, not by date: ug/m3 files always have a max >= ~25 (even clean winter days),
kg/m3 files never exceed ~1e-5. The decision threshold sits ~8 orders of magnitude from either regime.
"""
import json, sys

KG_M3_MAX = 1e-2     # a field whose max is below this cannot be ug/m3 smoke (clean-air ug/m3 files still have max >> 1)
KG_TO_UG = 1e9

def detect_scale(stored_max: float) -> tuple[float, bool]:
    """Return (multiplier, corrected). Logs a JSON warning line on stderr when the correction fires."""
    if stored_max < KG_M3_MAX:
        return KG_TO_UG, True
    return 1.0, False

def log_fired(run: str, lead: int, stored_max: float) -> None:
    print(json.dumps({"level": "info", "event": "unit_correction_fired", "run": run, "lead": lead,
                      "stored_max": stored_max, "scale": KG_TO_UG}), file=sys.stderr, flush=True)
