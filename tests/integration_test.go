// Integration tests: real Postgres (scripts/pg.sh start) + real Python worker on synthetic GRIB fixtures.
package tests

import (
	"context"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"plume/db"
	"plume/internal/airnow"
	"plume/internal/config"
	"plume/internal/hrrr"
	"plume/internal/ingest"
	"plume/internal/store"
)

func root(t *testing.T) string {
	wd, _ := os.Getwd()
	return filepath.Dir(wd)
}

// scratch creates an empty database, applies migrations, and returns a config pointing at it.
func scratch(t *testing.T) (*config.Config, string) {
	t.Helper()
	cfg, err := config.Load(root(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, cfg.DSNFor("admin", "postgres"))
	if err != nil {
		t.Fatalf("postgres not reachable (run scripts/pg.sh start): %v", err)
	}
	name := fmt.Sprintf("plume_test_%d", rand.Int63())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		admin.Close(ctx)
	})
	cfg.DBName = name
	conn, err := pgx.Connect(ctx, cfg.DSN("admin"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := db.Migrate(ctx, conn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return cfg, name
}

func tenantID(t *testing.T, cfg *config.Config, name string) string {
	ctx := context.Background()
	c, err := pgx.Connect(ctx, cfg.DSN("admin"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	var id string
	err = c.QueryRow(ctx, `INSERT INTO tenants (name) VALUES ($1) ON CONFLICT (name) DO UPDATE SET name=EXCLUDED.name RETURNING id::text`, name).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestMigrationsApplyCleanlyAndIdempotently(t *testing.T) {
	cfg, _ := scratch(t) // scratch() already applied once on an empty DB (fails the test if any error)
	ctx := context.Background()
	c, _ := pgx.Connect(ctx, cfg.DSN("admin"))
	defer c.Close(ctx)
	again, err := db.Migrate(ctx, c)
	if err != nil || len(again) != 0 {
		t.Fatalf("second run must be a no-op, applied=%v err=%v", again, err)
	}
	for _, tbl := range []string{"tenants", "sites", "observations", "hrrr_runs", "hrrr_features"} {
		var ok bool
		if err := c.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, tbl).Scan(&ok); err != nil || !ok {
			t.Fatalf("table %s missing", tbl)
		}
	}
	var postgis bool
	c.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname='postgis')`).Scan(&postgis)
	if !postgis {
		t.Fatal("postgis extension not installed")
	}
	for _, tbl := range []string{"sites", "observations", "hrrr_features", "tenants"} {
		var on, force bool
		c.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname=$1`, tbl).Scan(&on, &force)
		if !on || !force {
			t.Fatalf("RLS not enabled+forced on %s", tbl)
		}
	}
	var super, bypass bool
	c.QueryRow(ctx, `SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname='plume_app'`).Scan(&super, &bypass)
	if super || bypass {
		t.Fatal("plume_app must not be superuser/bypassrls or RLS is moot")
	}
}

func TestRLSBlocksCrossTenant(t *testing.T) {
	cfg, _ := scratch(t)
	ctx := context.Background()
	a, b := tenantID(t, cfg, "tenant-a"), tenantID(t, cfg, "tenant-b")
	st, err := store.New(ctx, cfg.DSN("app"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Pool.Close()
	siteA, err := st.UpsertSite(ctx, a, store.Site{Name: "A1", Source: "airnow", ExternalID: "X1", Lat: 40, Lon: -122})
	if err != nil {
		t.Fatal(err)
	}
	v := 12.0
	if _, err := st.UpsertObs(ctx, a, "airnow", []store.Obs{{SiteID: siteA, TS: time.Now().UTC().Truncate(time.Hour), PM25: &v}}); err != nil {
		t.Fatal(err)
	}
	count := func(tenant, tbl string) (n int) {
		_ = st.WithTenant(ctx, tenant, func(tx pgx.Tx) error { return tx.QueryRow(ctx, "SELECT count(*) FROM "+tbl).Scan(&n) })
		return
	}
	for _, tbl := range []string{"sites", "observations"} {
		if count(a, tbl) != 1 {
			t.Fatalf("tenant A must see its own %s row", tbl)
		}
		if n := count(b, tbl); n != 0 {
			t.Fatalf("tenant B read %d of A's %s rows: RLS leak", n, tbl)
		}
		if n := count("", tbl); n != 0 { // no tenant context at all
			t.Fatalf("no-tenant session read %d %s rows", n, tbl)
		}
	}
	// writing A's data while claiming to be B is rejected by WITH CHECK
	err = st.WithTenant(ctx, b, func(tx pgx.Tx) error {
		_, e := tx.Exec(ctx, `INSERT INTO sites (tenant_id,name,lat,lon,source,external_id) VALUES ($1::uuid,'evil',1,1,'airnow','E')`, a)
		return e
	})
	if err == nil {
		t.Fatal("cross-tenant insert was allowed")
	}
	// B cannot update/delete A's rows (0 rows affected, not an error)
	var upd, del int64
	st.WithTenant(ctx, b, func(tx pgx.Tx) error {
		ct, _ := tx.Exec(ctx, `UPDATE sites SET name='pwned'`)
		upd = ct.RowsAffected()
		ct, _ = tx.Exec(ctx, `DELETE FROM observations`)
		del = ct.RowsAffected()
		return nil
	})
	if upd != 0 || del != 0 {
		t.Fatalf("cross-tenant update/delete affected rows: %d/%d", upd, del)
	}
	var name string
	st.WithTenant(ctx, a, func(tx pgx.Tx) error { return tx.QueryRow(ctx, `SELECT name FROM sites`).Scan(&name) })
	if name != "A1" {
		t.Fatalf("A's data was modified: %q", name)
	}
	// B must not see tenant A in the tenants directory either
	var nt int
	st.WithTenant(ctx, b, func(tx pgx.Tx) error { return tx.QueryRow(ctx, `SELECT count(*) FROM tenants`).Scan(&nt) })
	if nt != 1 {
		t.Fatalf("tenant B sees %d tenant rows, want only itself", nt)
	}
}

// ---- end-to-end on synthetic fixtures ----

type fixture struct {
	in     *ingest.Ingestor
	st     *store.Store
	tenant string
	cfg    *config.Config
	peak   int64 // site at the plume peak (HRRR ~80 ug/m3)
	clean  int64 // site at a clean corner (HRRR ~0.3 ug/m3)
}

func setup(t *testing.T, gribName string, cleanSiteAtPeak bool) *fixture {
	cfg, _ := scratch(t)
	ctx := context.Background()
	tn := tenantID(t, cfg, "default")
	st, err := store.New(ctx, cfg.DSN("app"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Pool.Close)
	cfg.ZarrRoot = t.TempDir()
	cfg.RawDir = t.TempDir()
	peak, _ := st.UpsertSite(ctx, tn, store.Site{Name: "peak", Source: "airnow", ExternalID: "P", Lat: 39.2, Lon: -121.0})
	clean, _ := st.UpsertSite(ctx, tn, store.Site{Name: "clean", Source: "airnow", ExternalID: "C", Lat: 38.1, Lon: -120.1})
	ref := clean
	if cleanSiteAtPeak { // a "clean" reference site (obs ~2) sitting where HRRR says 80: must trip the sentinel
		ref = peak
	}
	day := time.Date(2021, 8, 10, 0, 0, 0, 0, time.UTC)
	var obs []store.Obs
	for h := 0; h < 48; h++ {
		v := 2.0 + float64(h%3)
		obs = append(obs, store.Obs{SiteID: ref, TS: day.Add(time.Duration(h) * time.Hour), PM25: &v})
	}
	if _, err := st.UpsertObs(ctx, tn, "airnow", obs); err != nil {
		t.Fatal(err)
	}
	in := &ingest.Ingestor{Cfg: cfg, St: st, Tenant: tn, Log: t.Logf, BytesLeft: 1 << 30,
		HR: &hrrr.Runner{Python: cfg.Python, Worker: cfg.Worker, ZarrRoot: cfg.ZarrRoot, RawDir: cfg.RawDir, Threads: 2,
			GribOverride: filepath.Join(root(t), "tests", "fixtures", gribName)}}
	return &fixture{in, st, tn, cfg, peak, clean}
}

func runDay(t *testing.T, f *fixture) {
	t.Helper()
	d := time.Date(2021, 8, 10, 0, 0, 0, 0, time.UTC)
	if err := f.in.HRRR(context.Background(), d, d, ingest.HRRROpts{Leads: []int{1, 3, 6, 12}}); err != nil {
		t.Fatal(err)
	}
}

func queryOne(t *testing.T, f *fixture, q string, args ...any) (v float64) {
	t.Helper()
	if err := f.st.Pool.QueryRow(context.Background(), q, args...).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return
}

func TestEndToEnd2021FixtureNoCorrection(t *testing.T) {
	f := setup(t, "hrrr_2021_like.grib2", false)
	runDay(t, f)
	if n := queryOne(t, f, `SELECT count(*) FROM hrrr_runs WHERE status='ok' AND NOT corrected`); n != 16 {
		t.Fatalf("want 16 ok uncorrected runs, got %v", n)
	}
	if n := queryOne(t, f, `SELECT count(*) FROM hrrr_runs WHERE corrected`); n != 0 {
		t.Fatalf("2021-like fixture must not trigger the unit correction, fired on %v", n)
	}
	var sfc float64
	_ = f.st.WithTenant(context.Background(), f.tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT max(smoke_sfc) FROM hrrr_features WHERE site_id=$1`, f.peak).Scan(&sfc)
	})
	if sfc < 79 || sfc > 81 {
		t.Fatalf("peak-site smoke_sfc=%v, want ~80.3 ug/m3", sfc)
	}
	if n := queryOne(t, f, `SELECT count(*) FROM ingest_checks WHERE status='ok'`); n != 1 {
		t.Fatalf("sentinel should have passed once, ok checks=%v", n)
	}
}

func TestEndToEnd2022FixtureCorrectionFiresAndSentinelPasses(t *testing.T) {
	f := setup(t, "hrrr_2022_like.grib2", false)
	runDay(t, f)
	if n := queryOne(t, f, `SELECT count(*) FROM hrrr_runs WHERE status='ok' AND corrected AND unit_scale=1e9`); n != 16 {
		t.Fatalf("correction should fire on all 16 kg/m3-valued files, fired on %v", n)
	}
	var sfc float64
	var corrected bool
	_ = f.st.WithTenant(context.Background(), f.tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT max(smoke_sfc), bool_and(corrected) FROM hrrr_features WHERE site_id=$1`, f.peak).Scan(&sfc, &corrected)
	})
	if sfc < 79 || sfc > 81 || !corrected {
		t.Fatalf("after correction the peak should read ~80.3 ug/m3 (same as 2021 fixture); got %v corrected=%v", sfc, corrected)
	}
	if n := queryOne(t, f, `SELECT count(*) FROM ingest_checks WHERE status='ok'`); n != 1 {
		t.Fatal("sentinel (clean corner site) should pass on correctly-corrected data")
	}
}

func TestSentinelQuarantinesImplausibleBatch(t *testing.T) {
	f := setup(t, "hrrr_2022_like.grib2", true) // reference site sits under the 80 ug/m3 plume but reports ~2 ug/m3
	runDay(t, f)
	if f.in.Quarantined != 16 {
		t.Fatalf("want 16 quarantined runs, got %d", f.in.Quarantined)
	}
	if n := queryOne(t, f, `SELECT count(*) FROM hrrr_runs WHERE status='quarantined'`); n != 16 {
		t.Fatalf("quarantined rows in hrrr_runs: %v", n)
	}
	var nf int
	_ = f.st.WithTenant(context.Background(), f.tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM hrrr_features`).Scan(&nf)
	})
	if nf != 0 {
		t.Fatalf("features must NOT be written for an implausible batch, found %d", nf)
	}
	if n := queryOne(t, f, `SELECT count(*) FROM ingest_checks WHERE status='implausible'`); n != 1 {
		t.Fatal("implausible check not recorded")
	}
}

// Regression for the Phase-1 sentinel bug: HRRR smoke is legitimately ~1e-16 far from fires. A clean reference site
// whose corrected HRRR is near zero must NOT trip the sentinel (it did, via a flawed "median must exceed 1e-3" rule).
// Twin of TestSentinelQuarantinesImplausibleBatch, which asserts the sentinel DOES fire on genuinely implausible values.
func TestSentinelDoesNotQuarantineNearZeroCleanAir(t *testing.T) {
	for _, grib := range []string{"hrrr_2021_cleanair.grib2", "hrrr_2022_cleanair.grib2"} {
		t.Run(grib, func(t *testing.T) {
			f := setup(t, grib, false) // reference site at the clean corner: HRRR there is ~1e-16 (2022-like: 1e-25 stored, x1e9)
			runDay(t, f)
			if f.in.Quarantined != 0 {
				t.Fatalf("clean-air batch was quarantined (%d runs) -- the sentinel bug is back", f.in.Quarantined)
			}
			if n := queryOne(t, f, `SELECT count(*) FROM hrrr_runs WHERE status='ok'`); n != 16 {
				t.Fatalf("want 16 ok runs, got %v", n)
			}
			var status, detail string
			if err := f.st.Pool.QueryRow(context.Background(), `SELECT status, detail FROM ingest_checks ORDER BY id DESC LIMIT 1`).Scan(&status, &detail); err != nil {
				t.Fatal(err)
			}
			if status != "ok" {
				t.Fatalf("sentinel status=%s (%s), want ok", status, detail)
			}
			var peak, clean float64
			_ = f.st.WithTenant(context.Background(), f.tenant, func(tx pgx.Tx) error {
				tx.QueryRow(context.Background(), `SELECT max(smoke_sfc) FROM hrrr_features WHERE site_id=$1`, f.peak).Scan(&peak)
				return tx.QueryRow(context.Background(), `SELECT max(smoke_sfc) FROM hrrr_features WHERE site_id=$1`, f.clean).Scan(&clean)
			})
			if peak < 79 || peak > 81 || clean > 1e-6 {
				t.Fatalf("features must be written with true values: peak=%v (want ~80) clean=%v (want ~0)", peak, clean)
			}
		})
	}
}

// New-site backfill: cached runs are free, uncached runs only within the lookback, older uncached runs are skipped.
func TestSiteBackfillIsBoundedByCacheAndLookback(t *testing.T) {
	f := setup(t, "hrrr_2021_like.grib2", false)
	ctx := context.Background()
	for _, d := range []time.Time{time.Date(2021, 8, 9, 0, 0, 0, 0, time.UTC), time.Date(2021, 8, 10, 0, 0, 0, 0, time.UTC)} {
		if err := f.in.HRRR(ctx, d, d, ingest.HRRROpts{Leads: []int{1, 3, 6, 12}}); err != nil {
			t.Fatal(err)
		}
	}
	late, err := f.st.UpsertSite(ctx, f.tenant, store.Site{Name: "late", Source: "airnow", ExternalID: "LATE", Lat: 39.2, Lon: -121.0})
	if err != nil {
		t.Fatal(err)
	}
	// simulate retention: drop all 08-09 stores and the 08-10 00Z stores. newest ingested run = 08-10 18Z.
	for _, run := range []string{"2021080900", "2021080906", "2021080912", "2021080918", "2021081000"} {
		for _, l := range []int{1, 3, 6, 12} {
			os.RemoveAll(filepath.Join(f.cfg.ZarrRoot, fmt.Sprintf("%s_f%02d.zarr", run, l)))
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// the bbox call returns rows for BOTH the new site and an existing site; only the new site's must be stored
		fmt.Fprint(w, `[{"Latitude":39.2,"Longitude":-121.0,"UTC":"2021-08-10T05:00","Value":9.5,"FullAQSCode":"LATE","SiteName":"late"},
		               {"Latitude":39.2,"Longitude":-121.0,"UTC":"2021-08-10T06:00","Value":11.5,"FullAQSCode":"LATE","SiteName":"late"},
		               {"Latitude":39.2,"Longitude":-121.0,"UTC":"2021-08-10T05:00","Value":99,"FullAQSCode":"P","SiteName":"peak"}]`)
	}))
	defer srv.Close()
	f.in.AirNow = &airnow.Client{BaseURL: srv.URL, Key: "k"}

	// dry run: plan only, no writes
	plan, err := f.in.SiteBackfill(ctx, late, 1, true)
	if err != nil || plan.Cached != 12 || plan.Refetch != 8 || plan.Skipped != 12 {
		t.Fatalf("plan cached/refetch/skipped want 12/8/12, got %+v err=%v", plan, err)
	}
	count := func(q string, args ...any) (n int) {
		_ = f.st.WithTenant(ctx, f.tenant, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q, args...).Scan(&n) })
		return
	}
	if n := count(`SELECT count(*) FROM hrrr_features WHERE site_id=$1`, late); n != 0 {
		t.Fatalf("dry run wrote %d features", n)
	}
	// budget guard: 8 re-downloads need ~52 MB
	f.in.BytesLeft = 1_000_000
	if _, err := f.in.SiteBackfill(ctx, late, 1, false); err == nil {
		t.Fatal("expected budget error")
	}
	f.in.BytesLeft = 1 << 30
	if _, err := f.in.SiteBackfill(ctx, late, 1, false); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM hrrr_features WHERE site_id=$1`, late); n != 20 {
		t.Fatalf("new site should have 20 feature rows (12 cached + 8 re-downloaded), got %d", n)
	}
	if n := count(`SELECT count(*) FROM hrrr_features WHERE site_id=$1 AND run_ts < '2021-08-09 18:00+00'`, late); n != 0 {
		t.Fatalf("runs older than the lookback and uncached must be skipped, got %d rows", n)
	}
	if n := queryOne(t, f, `SELECT count(*) FROM hrrr_runs WHERE run_ts >= '2021-08-10 00:00+00' AND zarr_path IS NOT NULL`); n != 16 {
		t.Fatalf("re-downloaded stores should be registered again, zarr_path set on %v/16", n)
	}
	if n := count(`SELECT count(*) FROM observations WHERE site_id=$1`, late); n != 2 {
		t.Fatalf("new site obs: want 2, got %d", n)
	}
	if n := count(`SELECT count(*) FROM observations WHERE site_id=$1`, 1); n < 0 { // placeholder to keep helper used
		t.Fatal("unreachable")
	}
	if n := queryOne(t, f, `SELECT count(*) FROM ingest_log WHERE kind='obs-day'`); n != 0 {
		t.Fatalf("single-site fetch must NOT mark observation days complete (other sites lack them), found %v", n)
	}
	// existing site untouched by the single-site observation fetch
	var peakObs int
	_ = f.st.WithTenant(ctx, f.tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM observations WHERE ts='2021-08-10 05:00+00' AND pm25=99`).Scan(&peakObs)
	})
	if peakObs != 0 {
		t.Fatal("another site's observation leaked in during a single-site backfill")
	}
}

// The download budget is global: observation fetches are charged too, and the run stops with a report instead of continuing.
func TestObservationDownloadsStopAtBudget(t *testing.T) {
	f := setup(t, "hrrr_2021_like.grib2", false)
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		fmt.Fprint(w, `[{"Latitude":39.2,"Longitude":-121.0,"UTC":"2021-08-10T05:00","Value":9.5,"FullAQSCode":"P","SiteName":"peak"}]`+strings.Repeat(" ", 4000))
	}))
	defer srv.Close()
	f.in.AirNow = &airnow.Client{BaseURL: srv.URL, Key: "k"}
	f.in.Budget, f.in.BytesLeft = 3000, 3000 // smaller than one day's response
	d := time.Date(2021, 8, 10, 0, 0, 0, 0, time.UTC)
	err := f.in.Observations(context.Background(), d, d.AddDate(0, 0, 3), false)
	if err == nil || !strings.Contains(err.Error(), "budget exhausted") {
		t.Fatalf("want a budget-exhausted error, got %v", err)
	}
	if hits != 1 {
		t.Fatalf("must stop after the request that overspent, made %d requests", hits)
	}
}

// An observation day is only cached as done once it has fully passed: the current day is re-fetched on every catchup, a prior
// complete day is fetched once and then skipped, and a day that has not started is not fetched at all.
func TestCurrentObservationDayIsNeverCachedAsDone(t *testing.T) {
	f := setup(t, "hrrr_2021_like.grib2", false)
	ctx := context.Background()
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits[r.URL.Query().Get("startDate")[:10]]++
		fmt.Fprint(w, `[{"Latitude":39.2,"Longitude":-121.0,"UTC":"2023-08-20T05:00","Value":9.5,"FullAQSCode":"P","SiteName":"peak"}]`)
	}))
	defer srv.Close()
	f.in.AirNow = &airnow.Client{BaseURL: srv.URL, Key: "k"}
	clock := time.Date(2023, 8, 20, 15, 0, 0, 0, time.UTC)
	f.in.Now = func() time.Time { return clock }
	d := time.Date(2023, 8, 20, 0, 0, 0, 0, time.UTC)
	statuses := func() map[string]string {
		m, err := f.st.LogStatuses(ctx, "obs-day")
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	// pre-existing bad state from the old behaviour: the current day wrongly recorded as ok
	_ = f.st.LogDone(ctx, "obs-day", "airnow|2023-08-20", "ok", "legacy")

	if err := f.in.Observations(ctx, d, d, false); err != nil { // fetches 08-19 (complete), 08-20 (current); 08-21 is in the future
		t.Fatal(err)
	}
	if hits["2023-08-19"] != 1 || hits["2023-08-20"] != 1 || hits["2023-08-21"] != 0 {
		t.Fatalf("first catchup: want 08-19 x1, 08-20 x1, 08-21 x0 (future), got %v", hits)
	}
	if st := statuses(); st["airnow|2023-08-19"] != "ok" || st["airnow|2023-08-20"] == "ok" {
		t.Fatalf("complete day must be marked ok and the current day must not be: %v", st)
	}
	if err := f.in.Observations(ctx, d, d, false); err != nil {
		t.Fatal(err)
	}
	if hits["2023-08-19"] != 1 {
		t.Fatalf("a prior complete day must be skipped on the next catchup, fetched %d times", hits["2023-08-19"])
	}
	if hits["2023-08-20"] != 2 {
		t.Fatalf("the same-day re-fetch must still happen, current day fetched %d times", hits["2023-08-20"])
	}
	if md, _, err := f.in.Missing(ctx, d, d, nil); err != nil || len(md) != 1 || md[0] != "2023-08-20" {
		t.Fatalf("Missing must list only the current day, got %v err=%v", md, err)
	}
	// the day ends; once settled it is fetched one last time, cached, and then skipped
	clock = time.Date(2023, 8, 21, 3, 0, 0, 0, time.UTC)
	if err := f.in.Observations(ctx, d, d, false); err != nil {
		t.Fatal(err)
	}
	if hits["2023-08-20"] != 3 || statuses()["airnow|2023-08-20"] != "ok" {
		t.Fatalf("after the day ends it must be fetched and marked ok (hits=%v)", hits)
	}
	if err := f.in.Observations(ctx, d, d, false); err != nil {
		t.Fatal(err)
	}
	if hits["2023-08-20"] != 3 {
		t.Fatalf("a completed day must now be skipped, got %d fetches", hits["2023-08-20"])
	}
}

// HRRR runs younger than HRRRPublishLag are not attempted and not recorded as failed; they are picked up once due.
func TestHRRRRunsAreNotAttemptedBeforeThePublishLag(t *testing.T) {
	f := setup(t, "hrrr_2021_like.grib2", false)
	ctx := context.Background()
	d := time.Date(2021, 8, 10, 0, 0, 0, 0, time.UTC)
	opts := ingest.HRRROpts{Leads: []int{1, 3, 6, 12}}
	runs := func(where string) (n float64) { return queryOne(t, f, `SELECT count(*) FROM hrrr_runs WHERE `+where) }

	f.in.Now = func() time.Time { return d.Add(7 * time.Hour) } // 00Z is due (06:30); 06Z is not (07:30)
	if err := f.in.HRRR(ctx, d, d, opts); err != nil {
		t.Fatal(err)
	}
	if n := runs(`run_ts = '2021-08-10 00:00+00' AND status='ok'`); n != 4 {
		t.Fatalf("00Z leads should be ingested, got %v/4", n)
	}
	if n := runs(`run_ts > '2021-08-10 00:00+00'`); n != 0 {
		t.Fatalf("runs that are not yet due must leave NO row (not even 'failed'), got %v", n)
	}
	if _, nr, err := f.in.Missing(ctx, d, d, opts.Leads); err != nil || nr != 0 {
		t.Fatalf("not-yet-due runs are not 'missing': got %d err=%v", nr, err)
	}
	f.in.Now = func() time.Time { return d.Add(7*time.Hour + 30*time.Minute) } // exactly cycle + 90 min for 06Z
	if _, nr, _ := f.in.Missing(ctx, d, d, opts.Leads); nr != 4 {
		t.Fatalf("06Z becomes missing at cycle+90m, got %d", nr)
	}
	if err := f.in.HRRR(ctx, d, d, opts); err != nil {
		t.Fatal(err)
	}
	if n := runs(`run_ts = '2021-08-10 06:00+00' AND status='ok'`); n != 4 {
		t.Fatalf("06Z leads should be ingested once due, got %v/4", n)
	}
	if n := runs(`run_ts >= '2021-08-10 12:00+00'`); n != 0 {
		t.Fatalf("12Z/18Z still not due, got %v rows", n)
	}
}
