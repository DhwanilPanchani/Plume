"""AirNow API (EPA) hourly PM2.5, permanent monitors, bbox over CA/OR/WA. Daily pulls cached as parquet."""
import os, json, pathlib, threading, requests, pandas as pd
from dotenv import dotenv_values
D = pathlib.Path("data/airnow"); D.mkdir(parents=True, exist_ok=True)
LEDGER = pathlib.Path(os.environ.get("PLUME_LEDGER", "data/download_ledger.json"))
BBOX = "-125,32,-114,49"            # lon_min,lat_min,lon_max,lat_max (covers CA+OR+WA)
STATE_FIPS = ("06", "41", "53")     # CA, OR, WA

_LOCK = threading.Lock()

def ledger_add(tag, nbytes):
  with _LOCK:
    L = json.loads(LEDGER.read_text()) if LEDGER.exists() else {}
    L[tag] = L.get(tag, 0) + nbytes; LEDGER.write_text(json.dumps(L))
    cap = float(os.environ.get('PLUME_CAP', 1.9e9))
    if sum(L.values()) > cap: raise SystemExit(f'DOWNLOAD CAP ({cap/1e9:.2f}GB) reached - stop and ask user')

def day(d):
    p = D / f"api_pm25_{d:%Y%m%d}.parquet"
    if p.exists(): return pd.read_parquet(p)
    key = dotenv_values(".env")["AIRNOW_API_KEY"]
    r = requests.get("https://www.airnowapi.org/aq/data/", timeout=180, params=dict(
        startDate=f"{d:%Y-%m-%d}T00", endDate=f"{d:%Y-%m-%d}T23", parameters="PM25", BBOX=BBOX,
        dataType="C", format="application/json", verbose=1, monitorType=0, API_KEY=key))
    r.raise_for_status(); ledger_add("airnow_api", len(r.content))
    df = pd.DataFrame(r.json())
    df = df.rename(columns={"FullAQSCode": "site", "Latitude": "lat", "Longitude": "lon", "Value": "pm25", "SiteName": "name"})
    df["time"] = pd.to_datetime(df.UTC)
    df = df[df.site.str.startswith(STATE_FIPS)][["time", "site", "name", "lat", "lon", "pm25", "AgencyName"]]
    df.to_parquet(p); return df

def window(start, end):
    df = pd.concat([day(d) for d in pd.date_range(start, end)])
    df.loc[df.pm25 < 0, "pm25"] = float("nan")   # AirNow uses -999 for missing
    return df.drop_duplicates(["time", "site"])
