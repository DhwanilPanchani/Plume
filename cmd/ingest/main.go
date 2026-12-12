// Command ingest: Plume backfill-only ingestion. Go orchestrates; Python (worker/) decodes GRIB.
package main

import (
	"context"
	"encoding/csv"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"plume/db"
	"plume/internal/airnow"
	"plume/internal/config"
	"plume/internal/hrrr"
	"plume/internal/ingest"
	"plume/internal/openaq"
	"plume/internal/store"
)

const usage = `usage: ingest <command> [flags]
  migrate                          apply SQL migrations (admin role) and set the app-role password
  tenants add --name N             create a tenant, print its id
  sites import --csv F [--source airnow]   register sites from a CSV (columns site,name,lat,lon)
  sites add --source airnow|openaq --external-id X --name N --lat L --lon L
  sites list
  backfill --start YYYY-MM-DD --end YYYY-MM-DD [--obs] [--hrrr] [--leads 1,3,6,12] [--force]
  backfill --site ID [--lookback-days 14] [--dry-run]   new-site backfill: live Zarr cache + bounded re-download
  catchup  [--start D --end D] [--dry-run]    fill only what is missing (range defaults to what the DB already spans)
  retention [--days N]             prune the rolling Zarr raster cache
common flags: --tenant NAME|UUID (default "default")  --root DIR  --max-download-mb N  --allow-implausible`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	code, err := run(ctx, os.Args[1], os.Args[2:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

func logf(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "%s "+format+"\n", append([]any{time.Now().UTC().Format("15:04:05")}, a...)...)
}

func parseDate(s string) (time.Time, error) { return time.Parse("2006-01-02", s) }

func resolveTenant(ctx context.Context, cfg *config.Config, name string) (string, error) {
	conn, err := pgx.Connect(ctx, cfg.DSN("admin")) // tenant directory lookup needs to see all tenants
	if err != nil {
		return "", err
	}
	defer conn.Close(ctx)
	var id string
	if err := conn.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name=$1 OR id::text=$1`, name).Scan(&id); err != nil {
		return "", fmt.Errorf("tenant %q not found", name)
	}
	return id, nil
}

func run(ctx context.Context, cmd string, args []string) (int, error) {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	root, _ := os.Getwd()
	rootF := fs.String("root", root, "project root (contains .env, data/, worker/)")
	tenantF := fs.String("tenant", "default", "tenant name or uuid")
	start, end := fs.String("start", "", "first UTC day"), fs.String("end", "", "last UTC day")
	doObs, doHRRR := fs.Bool("obs", false, "ingest observations"), fs.Bool("hrrr", false, "ingest HRRR")
	leadsF := fs.String("leads", "1,3,6,12", "forecast leads (hours)")
	force := fs.Bool("force", false, "redo units already marked done")
	dry := fs.Bool("dry-run", false, "catchup: print plan only")
	maxMB := fs.Int("max-download-mb", 0, "download budget (HRRR + observations) for this invocation, MB (default PLUME_MAX_DOWNLOAD_MB=2000)")
	allow := fs.Bool("allow-implausible", false, "write features even if the unit sentinel fails")
	siteF := fs.Int64("site", 0, "backfill: restrict to one site id (new-site backfill, bounded by the live cache + --lookback-days)")
	lookback := fs.Int("lookback-days", 14, "with --site: re-download uncached HRRR runs only within this many days of the newest ingested run")
	days := fs.Int("days", 0, "retention days (default PLUME_RETENTION_DAYS=30)")
	csvF, source := fs.String("csv", "", "sites CSV"), fs.String("source", "airnow", "site source")
	extID, name := fs.String("external-id", "", ""), fs.String("name", "", "")
	lat, lon := fs.Float64("lat", 0, ""), fs.Float64("lon", 0, "")
	sub := ""
	if (cmd == "sites" || cmd == "tenants") && len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return 2, err
	}
	cfg, err := config.Load(*rootF)
	if err != nil {
		return 1, err
	}
	if *maxMB > 0 {
		cfg.MaxDownloadMB = *maxMB
	}
	if *days > 0 {
		cfg.RetentionDays = *days
	}

	switch cmd {
	case "migrate":
		conn, err := pgx.Connect(ctx, cfg.DSN("admin"))
		if err != nil {
			return 1, fmt.Errorf("connect admin: %w (is postgres running? scripts/pg.sh start)", err)
		}
		defer conn.Close(ctx)
		applied, err := db.Migrate(ctx, conn)
		if err != nil {
			return 1, err
		}
		if pw := appPassword(cfg); pw != "" { // from .env; set every run so rotation = edit .env + migrate
			if err := db.SetAppPassword(ctx, conn, pw); err != nil {
				return 1, err
			}
		}
		logf("migrations applied: %v (none = up to date)", applied)
		return 0, nil
	case "tenants":
		if sub != "add" || *name == "" {
			return 2, fmt.Errorf("usage: tenants add --name N")
		}
		conn, err := pgx.Connect(ctx, cfg.DSN("admin"))
		if err != nil {
			return 1, err
		}
		defer conn.Close(ctx)
		var id string
		if err := conn.QueryRow(ctx, `INSERT INTO tenants (name) VALUES ($1) RETURNING id::text`, *name).Scan(&id); err != nil {
			return 1, err
		}
		fmt.Println(id)
		return 0, nil
	}

	tenant, err := resolveTenant(ctx, cfg, *tenantF)
	if err != nil {
		return 1, err
	}
	st, err := store.New(ctx, cfg.DSN("app"))
	if err != nil {
		return 1, fmt.Errorf("connect app role: %w", err)
	}
	defer st.Pool.Close()
	in := &ingest.Ingestor{Cfg: cfg, St: st, Tenant: tenant, Log: logf, AllowImplausible: *allow,
		AirNow: &airnow.Client{Key: cfg.AirNowKey}, OpenAQ: &openaq.Client{Key: cfg.OpenAQKey},
		BytesLeft: int64(cfg.MaxDownloadMB) * 1_000_000, Budget: int64(cfg.MaxDownloadMB) * 1_000_000,
		HR: &hrrr.Runner{Python: cfg.Python, Worker: cfg.Worker, ZarrRoot: cfg.ZarrRoot, RawDir: cfg.RawDir, Threads: 4}}
	leads := parseLeads(*leadsF)

	switch cmd {
	case "sites":
		return sitesCmd(ctx, st, tenant, sub, *csvF, *source, *extID, *name, *lat, *lon)
	case "retention":
		return 0, in.Retain(ctx, cfg.RetentionDays)
	case "backfill", "catchup":
		if *siteF > 0 {
			if cmd != "backfill" {
				return 2, fmt.Errorf("--site is a backfill option")
			}
			if _, err := in.SiteBackfill(ctx, *siteF, *lookback, *dry); err != nil {
				return 1, err
			}
			return 0, in.Retain(ctx, cfg.RetentionDays)
		}
		var s, e time.Time
		if *start != "" || cmd == "backfill" {
			if s, err = parseDate(*start); err != nil {
				return 2, fmt.Errorf("--start YYYY-MM-DD required")
			}
			if e, err = parseDate(*end); err != nil {
				return 2, fmt.Errorf("--end YYYY-MM-DD required")
			}
		} else { // catchup default: the span the DB already covers
			mn, mx, err := st.RunSpan(ctx, cfg.Region)
			if err != nil || mn == nil {
				return 2, fmt.Errorf("catchup needs --start/--end when no HRRR runs exist yet")
			}
			s, e = *mn, *mx
		}
		if e.Before(s) {
			return 2, fmt.Errorf("--end before --start")
		}
		obs, hr := *doObs, *doHRRR
		if !obs && !hr {
			obs, hr = true, true
		}
		if cmd == "catchup" {
			md, mr, err := in.Missing(ctx, s, e, leads)
			if err != nil {
				return 1, err
			}
			logf("catchup %s..%s: %d observation days and %d (run,lead) HRRR units missing", s.Format("2006-01-02"), e.Format("2006-01-02"), len(md), mr)
			if *dry {
				return 0, nil
			}
		}
		force := *force && cmd == "backfill"
		if obs {
			if err := in.Observations(ctx, s, e, force); err != nil {
				return 1, err
			}
		}
		if hr {
			if err := in.HRRR(ctx, s, e, ingest.HRRROpts{Leads: leads, Force: force}); err != nil {
				return 1, err
			}
			if err := in.Retain(ctx, cfg.RetentionDays); err != nil {
				return 1, err
			}
		}
		logf("done. downloaded this run: %.1f MB of %d MB budget; zarr cache: %.1f MB", float64(in.Budget-in.BytesLeft)/1e6, cfg.MaxDownloadMB, float64(ingest.DirSize(cfg.ZarrRoot))/1e6)
		if in.Quarantined > 0 {
			return 3, fmt.Errorf("%d runs QUARANTINED by the unit sentinel; see table ingest_checks", in.Quarantined)
		}
		return 0, nil
	}
	return 2, fmt.Errorf("unknown command %q\n%s", cmd, usage)
}

func appPassword(cfg *config.Config) string {
	// DSN("app") embeds the password; recover it without logging by parsing the URL.
	u := cfg.DSN("app")
	if i := strings.Index(u, "://plume_app:"); i >= 0 {
		rest := u[i+len("://plume_app:"):]
		if j := strings.Index(rest, "@"); j >= 0 {
			return rest[:j]
		}
	}
	return ""
}

func parseLeads(s string) (out []int) {
	for _, p := range strings.Split(s, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil {
			out = append(out, n)
		}
	}
	return
}

func sitesCmd(ctx context.Context, st *store.Store, tenant, sub, csvPath, source, extID, name string, lat, lon float64) (int, error) {
	switch sub {
	case "add":
		if extID == "" || name == "" {
			return 2, fmt.Errorf("sites add needs --external-id, --name, --lat, --lon")
		}
		id, err := st.UpsertSite(ctx, tenant, store.Site{Name: name, Source: source, ExternalID: extID, Lat: lat, Lon: lon})
		if err != nil {
			return 1, err
		}
		logf("site %s:%s registered as id %d", source, extID, id)
	case "import":
		f, err := os.Open(csvPath)
		if err != nil {
			return 1, err
		}
		defer f.Close()
		rows, err := csv.NewReader(f).ReadAll()
		if err != nil || len(rows) < 2 {
			return 1, fmt.Errorf("bad CSV")
		}
		col := map[string]int{}
		for i, h := range rows[0] {
			col[h] = i
		}
		for _, k := range []string{"site", "name", "lat", "lon"} {
			if _, ok := col[k]; !ok {
				return 1, fmt.Errorf("CSV needs a %q column", k)
			}
		}
		n := 0
		for _, r := range rows[1:] {
			la, e1 := strconv.ParseFloat(r[col["lat"]], 64)
			lo, e2 := strconv.ParseFloat(r[col["lon"]], 64)
			if e1 != nil || e2 != nil {
				continue
			}
			if _, err := st.UpsertSite(ctx, tenant, store.Site{Name: r[col["name"]], Source: source, ExternalID: r[col["site"]], Lat: la, Lon: lo}); err != nil {
				return 1, err
			}
			n++
		}
		logf("imported %d sites from %s", n, csvPath)
	case "list":
		ss, err := st.ActiveSites(ctx, tenant)
		if err != nil {
			return 1, err
		}
		for _, s := range ss {
			fmt.Printf("%d\t%s:%s\t%.4f\t%.4f\t%s\n", s.ID, s.Source, s.ExternalID, s.Lat, s.Lon, s.Name)
		}
	default:
		return 2, fmt.Errorf("sites add|import|list")
	}
	return 0, nil
}
