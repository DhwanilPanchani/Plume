package ingest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"plume/internal/hrrr"
	"plume/internal/store"
)

// approxMBPerFile is the typical byte-range subset size (MASSDEN+COLMD+U10+V10) used for the pre-flight estimate.
const approxMBPerFile = 6.5

type SitePlan struct {
	Cached, Refetch, Skipped int
	EstMB                    float64
	Oldest, Newest           time.Time
}

func zarrName(root string, run time.Time, lead int) string {
	return filepath.Join(root, fmt.Sprintf("%s_f%02d.zarr", run.UTC().Format("2006010215"), lead))
}

// SiteBackfill gives one (new) site HRRR features + observations for already-ingested runs, with a bounded cost:
//   - every run whose Zarr store is still in the live cache is extracted for free (no download);
//   - runs no longer cached are re-downloaded ONLY if they fall within lookbackDays of the newest ingested run;
//   - anything older and uncached is skipped and reported (widen --lookback-days to include it).
//
// Only runs already in hrrr_runs with status 'ok' are considered (they passed the unit sentinel when first ingested).
func (in *Ingestor) SiteBackfill(ctx context.Context, siteID int64, lookbackDays int, dry bool) (*SitePlan, error) {
	site, err := in.St.GetSite(ctx, in.Tenant, siteID)
	if err != nil {
		return nil, err
	}
	runs, err := in.St.OKRuns(ctx, in.Cfg.Region)
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		return nil, fmt.Errorf("no ingested HRRR runs yet; run a normal backfill first")
	}
	newest := runs[len(runs)-1].RunTS
	winStart := newest.Add(-time.Duration(lookbackDays) * 24 * time.Hour)
	plan := &SitePlan{}
	var cached, refetch []store.RunRow
	for _, r := range runs {
		_, statErr := os.Stat(zarrName(in.Cfg.ZarrRoot, r.RunTS, r.Lead))
		switch {
		case statErr == nil:
			cached = append(cached, r)
		case !r.RunTS.Before(winStart):
			refetch = append(refetch, r)
		default:
			plan.Skipped++
		}
	}
	plan.Cached, plan.Refetch, plan.EstMB = len(cached), len(refetch), float64(len(refetch))*approxMBPerFile
	in.Log("site %d (%s:%s): %d runs in live cache (free), %d re-download within %d-day lookback (~%.0f MB), %d older+uncached skipped",
		site.ID, site.Source, site.ExternalID, plan.Cached, plan.Refetch, lookbackDays, plan.EstMB, plan.Skipped)
	if plan.Skipped > 0 {
		in.Log("   (skipped runs are older than %s; use --lookback-days to reach further back at ~%.1f MB per run-lead)", winStart.Format("2006-01-02 15Z"), approxMBPerFile)
	}
	if dry {
		return plan, nil
	}
	if plan.EstMB*1e6 > float64(in.BytesLeft) {
		return plan, fmt.Errorf("re-download estimate %.0f MB exceeds --max-download-mb budget (%d MB); lower --lookback-days or raise the budget", plan.EstMB, in.BytesLeft/1_000_000)
	}
	// 1) re-download uncached runs in the lookback window, in daily batches
	byDay := map[time.Time][]store.RunRow{}
	for _, r := range refetch {
		byDay[day(r.RunTS)] = append(byDay[day(r.RunTS)], r)
	}
	for d, rs := range byDay {
		var reqs []hrrr.Req
		want := map[string]store.RunRow{}
		for _, r := range rs {
			q := hrrr.Req{Run: r.RunTS.Format("2006-01-02T15:04:05"), Lead: r.Lead}
			reqs = append(reqs, q)
			want[fmt.Sprintf("%s|%d", q.Run, q.Lead)] = r
		}
		in.HR.MaxDownloadBytes = in.BytesLeft
		res, err := in.HR.Decode(ctx, reqs)
		if err != nil {
			return plan, err
		}
		for _, x := range res {
			in.BytesLeft -= x.Bytes
			r := want[fmt.Sprintf("%s|%d", x.Run, x.Lead)]
			if x.Status != "ok" {
				in.Log("WARN re-download %s f%02d failed: %s", x.Run, x.Lead, x.Detail)
				continue
			}
			if x.UnitScale != r.UnitScale { // archive/units disagree with what was recorded at first ingest: do not mix
				in.Log("!!! LOUD WARNING %s f%02d: unit_scale now %g but recorded %g -- NOT writing features for this run", x.Run, x.Lead, x.UnitScale, r.UnitScale)
				_ = os.RemoveAll(x.Zarr)
				continue
			}
			if err := in.St.SetZarrPath(ctx, in.Cfg.Region, r.RunTS, r.Lead, x.Zarr); err != nil {
				return plan, err
			}
			cached = append(cached, r)
		}
		_ = d
	}
	// 2) extract this one site from every available store
	var zs []string
	idx := map[string]store.RunRow{}
	for _, r := range cached {
		p := zarrName(in.Cfg.ZarrRoot, r.RunTS, r.Lead)
		if _, err := os.Stat(p); err == nil {
			zs = append(zs, p)
			idx[p] = r
		}
	}
	if len(zs) == 0 {
		return plan, fmt.Errorf("nothing to extract")
	}
	ex, err := in.HR.Extract(ctx, zs, []hrrr.SiteLoc{{ID: site.ID, Lat: site.Lat, Lon: site.Lon}})
	if err != nil {
		return plan, err
	}
	n := 0
	for _, e := range ex {
		r := idx[e.Zarr]
		if e.Status != "ok" || len(e.Features) == 0 {
			in.Log("WARN extract %s: %s", e.Zarr, e.Detail)
			continue
		}
		f := e.Features[0]
		if f.SmokeSfc == nil { // site outside the cached region
			continue
		}
		fs := []store.Feature{{SiteID: site.ID, SmokeSfc: f.SmokeSfc, SmokeSfcMean3: f.SmokeSfcMean3, SmokeSfcMax3: f.SmokeSfcMax3, SmokeCol: f.SmokeCol, WindU: f.WindU, WindV: f.WindV}}
		if err := in.St.UpsertFeatures(ctx, in.Tenant, r.RunTS, r.Lead, e.Corrected, fs); err != nil {
			return plan, err
		}
		n++
		if plan.Oldest.IsZero() || r.RunTS.Before(plan.Oldest) {
			plan.Oldest = r.RunTS
		}
		if r.RunTS.After(plan.Newest) {
			plan.Newest = r.RunTS
		}
	}
	in.Log("site %d: wrote HRRR features for %d (run,lead) units", site.ID, n)
	if n == 0 {
		return plan, nil
	}
	// 3) observations for the covered span (valid times reach 12 h past the newest run). One AirNow call per day covers the bbox,
	//    but only THIS site's rows are stored, and days are NOT marked complete in ingest_log (other sites may lack them).
	in.SiteFilter = site.ID
	defer func() { in.SiteFilter = 0 }()
	return plan, in.Observations(ctx, plan.Oldest, plan.Newest, true)
}
