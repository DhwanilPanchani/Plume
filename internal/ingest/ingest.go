// Package ingest is the orchestration layer: observations (AirNow/OpenAQ) + HRRR (Python worker) -> Postgres.
package ingest

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"

	"plume/internal/airnow"
	"plume/internal/config"
	"plume/internal/hrrr"
	"plume/internal/openaq"
	"plume/internal/retention"
	"plume/internal/sentinel"
	"plume/internal/store"
)

type Ingestor struct {
	Cfg    *config.Config
	St     *store.Store
	Tenant string
	AirNow *airnow.Client
	OpenAQ *openaq.Client
	HR     *hrrr.Runner
	Log    func(format string, a ...any)
	// BytesLeft is the remaining download budget for this invocation, shared by HRRR and observation fetches.
	BytesLeft int64
	Budget    int64 // starting budget, for reporting
	// AllowImplausible writes features even if the sentinel fails (flagged in ingest_checks).
	AllowImplausible bool
	Quarantined      int
	// SiteFilter, when non-zero, restricts observation ingest to one site and disables ingest_log completeness marking.
	SiteFilter int64
	// Now is the clock (tests inject one); nil means time.Now.
	Now func() time.Time
}

const (
	// HRRRPublishLag is how long after its nominal cycle time a run is considered published. Earlier runs are neither fetched
	// nor recorded as failed (they are simply not due yet), so a scheduled job can't race an incomplete upload.
	HRRRPublishLag = 90 * time.Minute
	// ObsDaySettle is how long after a UTC day ends before its observations are treated as complete: AirNow posts the last
	// hours late. Until then the day is re-fetched on every catchup and never recorded as done in ingest_log.
	ObsDaySettle = 2 * time.Hour
)

func (in *Ingestor) now() time.Time {
	if in.Now != nil {
		return in.Now().UTC()
	}
	return time.Now().UTC()
}

// obsDayComplete reports whether UTC day d has fully passed (plus ObsDaySettle), i.e. its observations can be cached as done.
func obsDayComplete(d, now time.Time) bool {
	return !now.UTC().Before(day(d).AddDate(0, 0, 1).Add(ObsDaySettle))
}

// obsDayDone reports whether a day can be skipped: it was logged ok AND has fully passed. An "ok" logged before the day
// ended (older versions did this) is therefore ignored and the day is fetched again.
func obsDayDone(status string, d, now time.Time) bool {
	return status == "ok" && obsDayComplete(d, now)
}

// runPublished reports whether the HRRR run with nominal time r is old enough to have been published.
func runPublished(r, now time.Time) bool { return !now.Before(r.Add(HRRRPublishLag)) }

// ErrBudget is returned when the per-invocation download budget is spent; callers stop and report instead of continuing.
func (in *Ingestor) budgetErr(where string) error {
	return fmt.Errorf("download budget exhausted (%.0f of %.0f MB used; raise --max-download-mb or PLUME_MAX_DOWNLOAD_MB); stopped before %s", float64(in.Budget-in.BytesLeft)/1e6, float64(in.Budget)/1e6, where)
}

// Spend charges n downloaded bytes to the budget.
func (in *Ingestor) Spend(n int64) { in.BytesLeft -= n }

var DefaultLeads = []int{1, 3, 6, 12}

// day truncates to the UTC day. Times scanned from Postgres arrive in the local zone, so convert before taking fields.
func day(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// Days lists UTC days in [start,end].
func Days(start, end time.Time) (out []time.Time) {
	for d := day(start); !d.After(day(end)); d = d.AddDate(0, 0, 1) {
		out = append(out, d)
	}
	return
}

// ---------- observations ----------

// Observations ingests hourly PM2.5 for days [start-1d, end+1d] (lag features need the day before; leads reach the day after).
// Completed AirNow days (ingest_log) are skipped unless force.
func (in *Ingestor) Observations(ctx context.Context, start, end time.Time, force bool) error {
	sites, err := in.St.ActiveSites(ctx, in.Tenant)
	if err != nil {
		return err
	}
	an, oa := map[string]store.Site{}, []store.Site{}
	for _, s := range sites {
		if in.SiteFilter != 0 && s.ID != in.SiteFilter {
			continue
		}
		switch s.Source {
		case "airnow":
			an[s.ExternalID] = s
		case "openaq":
			oa = append(oa, s)
		}
	}
	done, err := in.St.LogStatuses(ctx, "obs-day")
	if err != nil {
		return err
	}
	now := in.now()
	for _, d := range Days(start.AddDate(0, 0, -1), end.AddDate(0, 0, 1)) {
		ds := d.Format("2006-01-02")
		if d.After(day(now)) {
			continue // a day that has not started has no observations; don't fetch (or cache) an empty one
		}
		complete := obsDayComplete(d, now)
		if in.BytesLeft <= 0 {
			return in.budgetErr("observations " + ds)
		}
		if len(an) > 0 && (force || (in.SiteFilter == 0 && !obsDayDone(done["airnow|"+ds], d, now))) {
			rows, nbytes, err := in.AirNow.Day(ctx, d)
			in.Spend(int64(nbytes))
			if err != nil {
				in.Log("WARN airnow %s failed: %v", ds, err)
				in.logDay(ctx, "airnow|"+ds, "failed", err.Error())
			} else {
				var obs []store.Obs
				for _, r := range rows {
					s, ok := an[r.FullAQSCode]
					if !ok {
						continue
					}
					t, err := r.Time()
					if err != nil {
						continue
					}
					o := store.Obs{SiteID: s.ID, TS: t}
					if r.Valid() {
						v := r.Value
						o.PM25 = &v
					}
					obs = append(obs, o)
				}
				n, err := in.St.UpsertObs(ctx, in.Tenant, "airnow", obs)
				if err != nil {
					return err
				}
				// the current (still-filling) day is stored but recorded as "partial", never "ok", so the next catchup re-fetches it
				// (and any "ok" an older version wrote for it is overwritten)
				in.logDay(ctx, "airnow|"+ds, map[bool]string{true: "ok", false: "partial"}[complete], fmt.Sprintf("%d rows, %d bytes", n, nbytes))
				in.Log("obs airnow %s: %d rows upserted (%.1f MB fetched)%s", ds, n, float64(nbytes)/1e6, map[bool]string{true: "", false: " [day not over: will be re-fetched]"}[complete])
			}
		}
		for _, s := range oa {
			key := "openaq|" + s.ExternalID + "|" + ds
			if !force && in.SiteFilter == 0 && obsDayDone(done[key], d, now) {
				continue
			}
			if in.BytesLeft <= 0 {
				return in.budgetErr("observations " + ds)
			}
			hs, err := in.OpenAQ.Hours(ctx, s.ExternalID, d, d.Add(24*time.Hour))
			in.Spend(int64(len(hs))*200 + 2000) // OpenAQ client does not report bytes: coarse estimate (~200 B/hour + request overhead)
			if err != nil {
				in.Log("WARN openaq sensor %s %s failed: %v", s.ExternalID, ds, err)
				_ = in.St.LogDone(ctx, "obs-day", key, "failed", err.Error())
				continue
			}
			obs := make([]store.Obs, 0, len(hs))
			for _, h := range hs {
				v := h.Value
				obs = append(obs, store.Obs{SiteID: s.ID, TS: h.TS, PM25: &v})
			}
			n, err := in.St.UpsertObs(ctx, in.Tenant, "openaq", obs)
			if err != nil {
				return err
			}
			_ = in.St.LogDone(ctx, "obs-day", key, map[bool]string{true: "ok", false: "partial"}[complete], fmt.Sprintf("%d rows", n))
		}
	}
	return nil
}

// logDay marks an observation day done in ingest_log, except in single-site mode (the day is then incomplete for other sites).
func (in *Ingestor) logDay(ctx context.Context, key, status, detail string) {
	if in.SiteFilter == 0 {
		_ = in.St.LogDone(ctx, "obs-day", key, status, detail)
	}
}

// ---------- HRRR ----------

func Runs(d time.Time) []time.Time {
	return []time.Time{d, d.Add(6 * time.Hour), d.Add(12 * time.Hour), d.Add(18 * time.Hour)}
}

type HRRROpts struct {
	Leads []int
	Force bool
}

// HRRR ingests runs for each UTC day in [start,end], one batch per day: decode -> extract -> sentinel -> write.
func (in *Ingestor) HRRR(ctx context.Context, start, end time.Time, o HRRROpts) error {
	if len(o.Leads) == 0 {
		o.Leads = DefaultLeads
	}
	sites, err := in.St.ActiveSites(ctx, in.Tenant)
	if err != nil {
		return err
	}
	if len(sites) == 0 {
		return fmt.Errorf("no active sites for tenant; add sites first (ingest sites import|add)")
	}
	locs := make([]hrrr.SiteLoc, len(sites))
	for i, s := range sites {
		locs[i] = hrrr.SiteLoc{ID: s.ID, Lat: s.Lat, Lon: s.Lon}
	}
	status, err := in.St.RunStatuses(ctx, in.Cfg.Region, day(start), day(end).Add(24*time.Hour))
	if err != nil {
		return err
	}
	now := in.now()
	for _, d := range Days(start, end) {
		var reqs []hrrr.Req
		for _, r := range Runs(d) {
			if !runPublished(r, now) {
				in.Log("hrrr %s: not due yet (published ~%s after the cycle); skipping, not marked failed", r.Format("2006-01-02 15Z"), HRRRPublishLag)
				continue
			}
			for _, l := range o.Leads {
				if st := status[store.RunKey(r, l)]; !o.Force && (st == "ok" || st == "quarantined") {
					continue
				}
				reqs = append(reqs, hrrr.Req{Run: r.Format("2006-01-02T15:04:05"), Lead: l})
			}
		}
		if len(reqs) == 0 {
			in.Log("hrrr %s: nothing to do", d.Format("2006-01-02"))
			continue
		}
		if in.BytesLeft <= 0 {
			return in.budgetErr("hrrr " + d.Format("2006-01-02"))
		}
		if err := in.hrrrBatch(ctx, d.Format("2006-01-02"), reqs, sites, locs); err != nil {
			return err
		}
	}
	return nil
}

func (in *Ingestor) hrrrBatch(ctx context.Context, label string, reqs []hrrr.Req, sites []store.Site, locs []hrrr.SiteLoc) error {
	in.HR.MaxDownloadBytes = in.BytesLeft
	results, err := in.HR.Decode(ctx, reqs)
	if err != nil {
		return err
	}
	type okRun struct {
		hrrr.Result
		t time.Time
	}
	var oks []okRun
	fired := 0
	for _, r := range results {
		t, _ := time.Parse("2006-01-02T15:04:05", r.Run)
		in.BytesLeft -= r.Bytes
		run := store.Run{RunTS: t, Lead: r.Lead, Region: in.Cfg.Region, ZarrPath: r.Zarr, UnitScale: orOne(r.UnitScale), Corrected: r.Corrected, StoredMax: r.StoredMax, Bytes: r.Bytes, Status: r.Status, Detail: r.Detail}
		if r.Status == "ok" {
			oks = append(oks, okRun{r, t})
			if r.Corrected {
				fired++
			}
		} else {
			run.Status = "failed"
			in.Log("WARN hrrr %s f%02d failed: %s", r.Run, r.Lead, r.Detail)
		}
		if err := in.St.UpsertRun(ctx, run); err != nil {
			return err
		}
	}
	in.Log("hrrr %s: %d/%d files decoded; unit correction fired on %d of %d", label, len(oks), len(reqs), fired, len(oks))
	if len(oks) == 0 {
		return nil
	}
	zs := make([]string, len(oks))
	for i, o := range oks {
		zs[i] = o.Zarr
	}
	ex, err := in.HR.Extract(ctx, zs, locs)
	if err != nil {
		return err
	}
	byZarr := map[string]hrrr.Extract{}
	for _, e := range ex {
		byZarr[e.Zarr] = e
	}
	// sentinel: needs observations covering the valid hours
	minV, maxV := time.Time{}, time.Time{}
	for _, o := range oks {
		v := o.t.Add(time.Duration(o.Lead) * time.Hour)
		if minV.IsZero() || v.Before(minV) {
			minV = v
		}
		if v.After(maxV) {
			maxV = v
		}
	}
	obs, err := in.St.ObsRange(ctx, in.Tenant, minV, maxV.Add(time.Hour))
	if err != nil {
		return err
	}
	type k struct {
		site int64
		ts   int64
	}
	om := map[k]float64{}
	for _, o := range obs {
		om[k{o.SiteID, o.TS.Unix()}] = *o.PM25
	}
	var pts []sentinel.Point
	for _, o := range oks {
		e := byZarr[o.Zarr]
		v := o.t.Add(time.Duration(o.Lead) * time.Hour).Unix()
		for _, f := range e.Features {
			if y, ok := om[k{f.SiteID, v}]; ok && f.SmokeSfc != nil {
				pts = append(pts, sentinel.Point{SiteID: f.SiteID, Obs: y, Smoke: *f.SmokeSfc})
			}
		}
	}
	fieldMax := make([]float64, len(oks))
	for i, o := range oks {
		fieldMax[i] = o.StoredMax * orOne(o.UnitScale)
	}
	chk := sentinel.Check(pts, fieldMax)
	sentName := ""
	if chk.SiteID > 0 {
		for _, s := range sites {
			if s.ID == chk.SiteID {
				sentName = fmt.Sprintf("%s (%s:%s)", s.Name, s.Source, s.ExternalID)
			}
		}
	}
	_ = in.St.RecordCheck(ctx, label, sentName, string(chk.Status), chk.Detail)
	switch chk.Status {
	case sentinel.OK:
		in.Log("sentinel OK [%s]: %s", label, chk.Detail)
	case sentinel.Unavailable:
		in.Log("!!! WARNING sentinel UNAVAILABLE [%s]: %s -- unit correction NOT cross-checked for this batch (features still written)", label, chk.Detail)
	case sentinel.Implausible:
		in.Log("!!! LOUD WARNING sentinel IMPLAUSIBLE [%s]: %s", label, chk.Detail)
		if !in.AllowImplausible {
			for _, o := range oks {
				_ = in.St.UpsertRun(ctx, store.Run{RunTS: o.t, Lead: o.Lead, Region: in.Cfg.Region, ZarrPath: o.Zarr, UnitScale: orOne(o.UnitScale), Corrected: o.Corrected,
					StoredMax: o.StoredMax, Bytes: o.Bytes, Status: "quarantined", Detail: "sentinel implausible: " + chk.Detail})
			}
			in.Quarantined += len(oks)
			in.Log("!!! batch %s QUARANTINED: %d runs marked 'quarantined', NO features written (zarr kept for inspection). Use --allow-implausible to override.", label, len(oks))
			return nil
		}
		in.Log("!!! --allow-implausible set: writing features anyway")
	}
	for _, o := range oks {
		e := byZarr[o.Zarr]
		if e.Status != "ok" {
			in.Log("WARN extract failed for %s: %s", o.Zarr, e.Detail)
			continue
		}
		fs := make([]store.Feature, len(e.Features))
		for i, f := range e.Features {
			fs[i] = store.Feature{SiteID: f.SiteID, SmokeSfc: f.SmokeSfc, SmokeSfcMean3: f.SmokeSfcMean3, SmokeSfcMax3: f.SmokeSfcMax3, SmokeCol: f.SmokeCol, WindU: f.WindU, WindV: f.WindV}
		}
		if err := in.St.UpsertFeatures(ctx, in.Tenant, o.t, o.Lead, e.Corrected, fs); err != nil {
			return err
		}
	}
	return nil
}

func orOne(x float64) float64 {
	if x == 0 || math.IsNaN(x) {
		return 1
	}
	return x
}

// ---------- retention ----------

func (in *Ingestor) Retain(ctx context.Context, days int) error {
	removed, err := retention.Prune(in.Cfg.ZarrRoot, days)
	if err != nil {
		return err
	}
	if len(removed) > 0 {
		if err := in.St.ClearZarrPaths(ctx, removed); err != nil {
			return err
		}
	}
	in.Log("retention: kept newest %d days of rasters under %s, removed %d stores", days, in.Cfg.ZarrRoot, len(removed))
	return nil
}

// DirSize returns bytes used under dir (for reporting).
func DirSize(dir string) (n int64) {
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if i, e := d.Info(); e == nil {
				n += i.Size()
			}
		}
		return nil
	})
	return
}

// Missing reports what catch-up would fetch in [start,end].
func (in *Ingestor) Missing(ctx context.Context, start, end time.Time, leads []int) (obsDays []string, runs int, err error) {
	if len(leads) == 0 {
		leads = DefaultLeads
	}
	done, err := in.St.LogStatuses(ctx, "obs-day")
	if err != nil {
		return nil, 0, err
	}
	now := in.now()
	for _, d := range Days(start.AddDate(0, 0, -1), end.AddDate(0, 0, 1)) {
		if d.After(day(now)) {
			continue
		}
		if !obsDayDone(done["airnow|"+d.Format("2006-01-02")], d, now) {
			obsDays = append(obsDays, d.Format("2006-01-02"))
		}
	}
	st, err := in.St.RunStatuses(ctx, in.Cfg.Region, day(start), day(end).Add(24*time.Hour))
	if err != nil {
		return nil, 0, err
	}
	for _, d := range Days(start, end) {
		for _, r := range Runs(d) {
			if !runPublished(r, now) {
				continue
			}
			for _, l := range leads {
				if s := st[store.RunKey(r, l)]; s != "ok" && s != "quarantined" {
					runs++
				}
			}
		}
	}
	sort.Strings(obsDays)
	return
}
