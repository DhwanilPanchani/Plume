// Command forecast: train / serve / predict / backtest for the Plume forecast model (Go orchestrates, Python computes).
package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"plume/internal/alerts"
	"plume/internal/config"
	"plume/internal/forecast"
	"plume/internal/model"
	"plume/internal/store"
)

const usage = `usage: forecast <command> [flags]
  train    --name V [--windows A:B,C:D] [--exclude-windows A:B] [--cal-windows A:B] [--calibrate-tail-days N] [--note S]
  run      [--issue T] [--model V]   forecast every active site, then evaluate alert rules
  serve    [--model V] [--addr 127.0.0.1:8080]
  predict  --site ID --issue RFC3339 [--model V]
  backtest --start RFC3339/date --end RFC3339/date [--model V] [--name S] [--sites-csv F] [--reps 2000]
common: --tenant NAME|UUID (default "default")  --root DIR
windows are YYYY-MM-DD:YYYY-MM-DD (issue times, end exclusive). Models live in data/models/<V>; data/models/CURRENT names the default.`

func logf(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "%s "+format+"\n", append([]any{time.Now().UTC().Format("15:04:05")}, a...)...)
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func parseTime(s string) (time.Time, error) {
	for _, f := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.Parse(f, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("bad time %q", s)
}

func parseWindows(s string) (out [][2]time.Time, err error) {
	for _, w := range strings.Split(s, ",") {
		if strings.TrimSpace(w) == "" {
			continue
		}
		a, b, ok := strings.Cut(w, ":")
		if !ok {
			return nil, fmt.Errorf("window %q must be A:B", w)
		}
		ta, e1 := parseTime(a)
		tb, e2 := parseTime(b)
		if e1 != nil || e2 != nil {
			return nil, fmt.Errorf("window %q: bad dates", w)
		}
		out = append(out, [2]time.Time{ta, tb})
	}
	return
}

func run(ctx context.Context, cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	wd, _ := os.Getwd()
	rootF, tenantF := fs.String("root", wd, ""), fs.String("tenant", "default", "")
	name, modelF := fs.String("name", "", ""), fs.String("model", "", "model version (dir under data/models)")
	windows, excl, calW := fs.String("windows", "", ""), fs.String("exclude-windows", "", ""), fs.String("cal-windows", "", "")
	tail := fs.Int("calibrate-tail-days", 0, "hold out the last N days of every window as the conformal calibration set")
	note := fs.String("note", "", "")
	addr := fs.String("addr", "127.0.0.1:8080", "")
	site, issue := fs.Int64("site", 0, ""), fs.String("issue", "", "")
	start, end := fs.String("start", "", ""), fs.String("end", "", "")
	sitesCSV, reps := fs.String("sites-csv", "", "restrict backtest to the external ids in this sites CSV"), fs.Int("reps", 2000, "bootstrap reps")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*rootF)
	if err != nil {
		return err
	}
	conn, err := store.Connect(ctx, cfg.DSN("admin")) // tenant directory lookup only
	if err != nil {
		return fmt.Errorf("db: %w (scripts/pg.sh start)", err)
	}
	var tenant string
	err = conn.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name=$1 OR id::text=$1`, *tenantF).Scan(&tenant)
	conn.Close(ctx)
	if err != nil {
		return fmt.Errorf("tenant %q not found", *tenantF)
	}
	st, err := store.New(ctx, cfg.DSN("app"))
	if err != nil {
		return err
	}
	defer st.Pool.Close()
	modelsDir := filepath.Join(cfg.Root, "data", "models")
	version := *modelF
	if version == "" && cmd != "train" {
		b, err := os.ReadFile(filepath.Join(modelsDir, "CURRENT"))
		if err != nil {
			return fmt.Errorf("no --model given and %s/CURRENT missing", modelsDir)
		}
		version = strings.TrimSpace(string(b))
	}

	if cmd == "train" {
		return train(ctx, cfg, st, tenant, modelsDir, *name, *windows, *excl, *calW, *tail, *note)
	}
	m, err := model.Start(cfg.Root, cfg.Python, filepath.Join(modelsDir, version))
	if err != nil {
		return err
	}
	defer m.Close()
	eng := &alerts.Engine{St: st, Log: logf, HTTP: alerts.NewClient(os.Getenv("PLUME_WEBHOOK_ALLOW_PRIVATE") == "1")}
	fired := 0
	svc := &forecast.Service{St: st, M: m, Tenant: tenant, Log: logf, After: func(ctx context.Context, site int64, issue time.Time) error {
		n, err := eng.Evaluate(ctx, tenant, site, issue)
		fired += n
		return err
	}}
	switch cmd {
	case "run":
		// One scheduled pass: forecast every active site at the newest cycle <= --issue (default now), then alert rules are
		// evaluated per site by the After hook. Sites without fresh features/observations are reported and skipped.
		t := time.Now().UTC()
		if *issue != "" {
			if t, err = parseTime(*issue); err != nil {
				return err
			}
		}
		sites, err := st.ActiveSites(ctx, tenant)
		if err != nil {
			return err
		}
		ok, skipped := 0, 0
		for _, s := range sites {
			if _, err := svc.Forecast(ctx, s.ID, t); err != nil {
				skipped++
				logf("skip site %d (%s): %v", s.ID, s.Name, err)
				continue
			}
			ok++
		}
		logf("run complete: %d sites forecast, %d skipped, %d alerts fired (model %s)", ok, skipped, fired, m.Version)
		if ok == 0 && len(sites) > 0 {
			return fmt.Errorf("no site could be forecast (stale or missing features/observations)")
		}
		return nil
	case "serve":
		logf("forecast service on http://%s (tenant %s, model %s). No auth: localhost only.", *addr, *tenantF, m.Version)
		srv := &http.Server{Addr: *addr, Handler: svc.Handler(), ReadHeaderTimeout: 10 * time.Second}
		go func() { <-ctx.Done(); srv.Shutdown(context.Background()) }()
		if err := srv.ListenAndServe(); err != http.ErrServerClosed {
			return err
		}
		return nil
	case "predict":
		t, err := parseTime(*issue)
		if err != nil || *site <= 0 {
			return fmt.Errorf("predict needs --site and --issue")
		}
		r, err := svc.Forecast(ctx, *site, t)
		if err != nil {
			return err
		}
		b, _ := json.MarshalIndent(r, "", "  ")
		fmt.Println(string(b))
		return nil
	case "backtest":
		s, e1 := parseTime(*start)
		e, e2 := parseTime(*end)
		if e1 != nil || e2 != nil {
			return fmt.Errorf("backtest needs --start and --end")
		}
		var ids []int64
		if *sitesCSV != "" {
			if ids, err = siteIDsFromCSV(ctx, st, tenant, *sitesCSV); err != nil {
				return err
			}
			logf("restricting to %d sites from %s", len(ids), *sitesCSV)
		}
		bn := *name
		if bn == "" {
			bn = fmt.Sprintf("%s..%s", s.Format("2006-01-02"), e.Format("2006-01-02"))
		}
		id, metrics, err := svc.Backtest(ctx, forecast.BacktestOpts{Name: bn, Start: s, End: e, SiteIDs: ids, Reps: *reps})
		if err != nil {
			return err
		}
		logf("backtest_runs.id = %d (model %s)", id, m.Version)
		var pretty map[string]any
		_ = json.Unmarshal(metrics, &pretty)
		b, _ := json.MarshalIndent(pretty, "", " ")
		fmt.Println(string(b))
		return nil
	}
	return fmt.Errorf("unknown command %q\n%s", cmd, usage)
}

func siteIDsFromCSV(ctx context.Context, st *store.Store, tenant, path string) ([]int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil || len(rows) < 2 {
		return nil, fmt.Errorf("bad CSV")
	}
	col := -1
	for i, h := range rows[0] {
		if h == "site" {
			col = i
		}
	}
	if col < 0 {
		return nil, fmt.Errorf("CSV needs a 'site' column")
	}
	want := map[string]bool{}
	for _, r := range rows[1:] {
		want[r[col]] = true
	}
	ss, err := st.ActiveSites(ctx, tenant)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, s := range ss {
		if want[s.ExternalID] {
			ids = append(ids, s.ID)
		}
	}
	return ids, nil
}

// train exports features+obs for the windows from Postgres to CSV and runs the Python trainer.
func train(ctx context.Context, cfg *config.Config, st *store.Store, tenant, modelsDir, name, windows, excl, calW string, tail int, note string) error {
	if name == "" {
		return fmt.Errorf("train needs --name")
	}
	ws, err := parseWindows(windows)
	if err != nil {
		return err
	}
	if len(ws) == 0 { // default: every contiguous block of stored runs (gap > 5 days starts a new window)
		var runs []time.Time
		if err := st.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT DISTINCT run_ts FROM hrrr_features ORDER BY 1`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var t time.Time
				if err := rows.Scan(&t); err != nil {
					return err
				}
				runs = append(runs, t.UTC())
			}
			return rows.Err()
		}); err != nil {
			return err
		}
		sort.Slice(runs, func(i, j int) bool { return runs[i].Before(runs[j]) })
		for i, t := range runs {
			if i == 0 || t.Sub(runs[i-1]) > 5*24*time.Hour {
				ws = append(ws, [2]time.Time{t, t.Add(time.Hour)})
			} else {
				ws[len(ws)-1][1] = t.Add(time.Hour)
			}
		}
		logf("train: using all stored windows: %d", len(ws))
	}
	if calW != "" { // calibration windows must be exported too, even when --windows restricts training
		cws, err := parseWindows(calW)
		if err != nil {
			return err
		}
		for _, cw := range cws {
			dup := false
			for _, w := range ws {
				dup = dup || (w[0].Equal(cw[0]) && w[1].Equal(cw[1]))
			}
			if !dup {
				ws = append(ws, cw)
			}
		}
	}
	dir := filepath.Join(cfg.Root, "data", "train", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var feats []store.FeatRow
	var obsAll []store.ObsRow
	for _, w := range ws {
		f, err := st.FeaturesFor(ctx, tenant, nil, w[0], w[1])
		if err != nil {
			return err
		}
		o, err := st.ObsFor(ctx, tenant, nil, w[0].Add(-26*time.Hour), w[1].Add(14*time.Hour))
		if err != nil {
			return err
		}
		logf("export window %s..%s: %d feature rows, %d obs rows", w[0].Format("2006-01-02"), w[1].Format("2006-01-02"), len(f), len(o))
		feats, obsAll = append(feats, f...), append(obsAll, o...)
	}
	if err := writeCSV(filepath.Join(dir, "features.csv"), []string{"site_id", "run_ts", "lead_h", "smoke_sfc", "smoke_sfc_mean3", "smoke_sfc_max3", "smoke_col", "wind_u", "wind_v", "lon"}, len(feats), func(i int) []string {
		r := feats[i]
		return []string{strconv.FormatInt(r.SiteID, 10), r.RunTS, strconv.Itoa(r.LeadH), fp(r.SmokeSfc), fp(r.SmokeSfcMean3), fp(r.SmokeSfcMax3), fp(r.SmokeCol), fp(r.WindU), fp(r.WindV), strconv.FormatFloat(r.Lon, 'f', -1, 64)}
	}); err != nil {
		return err
	}
	if err := writeCSV(filepath.Join(dir, "obs.csv"), []string{"site_id", "ts", "pm25"}, len(obsAll), func(i int) []string {
		return []string{strconv.FormatInt(obsAll[i].SiteID, 10), obsAll[i].TS, strconv.FormatFloat(obsAll[i].PM25, 'f', -1, 64)}
	}); err != nil {
		return err
	}
	out := filepath.Join(modelsDir, name)
	args := []string{"-s", "-m", "plume_model", "train", "--features", filepath.Join(dir, "features.csv"), "--obs", filepath.Join(dir, "obs.csv"), "--out", out, "--version", name}
	if note != "" {
		args = append(args, "--note", note)
	}
	if tail > 0 {
		args = append(args, "--calibrate-tail-days", strconv.Itoa(tail))
	}
	if excl != "" {
		args = append(args, "--exclude-windows")
		args = append(args, strings.Split(strings.ReplaceAll(excl, " ", ""), ",")...)
	}
	if calW != "" {
		args = append(args, "--cal-windows")
		args = append(args, strings.Split(strings.ReplaceAll(calW, " ", ""), ",")...)
	}
	cmd := exec.CommandContext(ctx, cfg.Python, args...)
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cfg.Root, "model"), "PYTHONDONTWRITEBYTECODE=1")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("python train: %w", err)
	}
	if _, err := os.Stat(filepath.Join(modelsDir, "CURRENT")); os.IsNotExist(err) {
		_ = os.WriteFile(filepath.Join(modelsDir, "CURRENT"), []byte(name+"\n"), 0o644)
	}
	logf("model %q saved in %s", name, out)
	return nil
}

func fp(p *float64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatFloat(*p, 'g', -1, 64)
}

func writeCSV(path string, header []string, n int, row func(int) []string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	w.Write(header)
	for i := 0; i < n; i++ {
		w.Write(row(i))
	}
	w.Flush()
	return w.Error()
}
