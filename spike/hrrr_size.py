import pandas as pd, requests, re
PAT = re.compile(r":(MASSDEN:8 m above|COLMD:entire|UGRD:10 m|VGRD:10 m|HPBL:surface)")
def size(date, hh, f):
    u=f"https://noaa-hrrr-bdp-pds.s3.amazonaws.com/hrrr.{date:%Y%m%d}/conus/hrrr.t{hh:02d}z.wrfsfcf{f:02d}.grib2.idx"
    L=[l.split(":") for l in requests.get(u,timeout=30).text.strip().splitlines()]
    off=[int(l[1]) for l in L]; tot=0; d={}
    for i,l in enumerate(L):
        if PAT.search(":"+":".join(l[3:5])+":") and "fcst" in l[5] and "ave" not in l[5] and "acc" not in l[5]:
            n=(off[i+1]-off[i]) if i+1<len(L) else 0; tot+=n; d[l[3]]=n
    return tot,d
if __name__=="__main__":
    for hh,f in [(0,1),(12,3),(18,12)]:
        print(hh,f,size(pd.Timestamp("2021-08-10"),hh,f))
