// Package store is the Postgres access layer. Every tenant-scoped statement runs inside WithTenant so RLS applies.
package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Site struct {
	ID         int64
	Name       string
	Source     string
	ExternalID string
	Lat, Lon   float64
}

type Obs struct {
	SiteID int64
	TS     time.Time
	PM25   *float64
}

type Feature struct {
	SiteID                                                        int64
	SmokeSfc, SmokeSfcMean3, SmokeSfcMax3, SmokeCol, WindU, WindV *float64
}

type Store struct{ Pool *pgxpool.Pool }

func New(ctx context.Context, dsn string) (*Store, error) {
	p, err := retryConnect(ctx, func() (*pgxpool.Pool, error) {
		p, err := pgxpool.New(ctx, dsn)
		if err != nil {
			return nil, err
		}
		if err := p.Ping(ctx); err != nil { // pgxpool connects lazily: the ping is what actually reaches the server
			p.Close()
			return nil, err
		}
		return p, nil
	})
	if err != nil {
		return nil, err
	}
	return &Store{p}, nil
}

// Connect opens a single connection with the same retry policy as New (used for the admin/tenant-directory lookups).
func Connect(ctx context.Context, dsn string) (*pgx.Conn, error) {
	return retryConnect(ctx, func() (*pgx.Conn, error) { return pgx.Connect(ctx, dsn) })
}

// WithTenant runs fn in a transaction whose RLS tenant is tenantID (set_config is transaction-local).
func (s *Store) WithTenant(ctx context.Context, tenantID string, fn func(pgx.Tx) error) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT set_config('plume.tenant_id', $1, true)`, tenantID); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) UpsertSite(ctx context.Context, tenant string, x Site) (id int64, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO sites (tenant_id, name, lat, lon, source, external_id)
			VALUES ($1::uuid,$2,$3,$4,$5,$6)
			ON CONFLICT (tenant_id, source, external_id) DO UPDATE SET name=EXCLUDED.name, lat=EXCLUDED.lat, lon=EXCLUDED.lon, active=true
			RETURNING id`, tenant, x.Name, x.Lat, x.Lon, x.Source, x.ExternalID).Scan(&id)
	})
	return
}

func (s *Store) ActiveSites(ctx context.Context, tenant string) (out []Site, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, name, source, external_id, lat, lon FROM sites WHERE active ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x Site
			if err := rows.Scan(&x.ID, &x.Name, &x.Source, &x.ExternalID, &x.Lat, &x.Lon); err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return
}

func (s *Store) UpsertObs(ctx context.Context, tenant, source string, obs []Obs) (n int, err error) {
	if len(obs) == 0 {
		return 0, nil
	}
	ids, ts, vals := make([]int64, len(obs)), make([]time.Time, len(obs)), make([]*float64, len(obs))
	for i, o := range obs {
		ids[i], ts[i], vals[i] = o.SiteID, o.TS, o.PM25
	}
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		ct, err := tx.Exec(ctx, `INSERT INTO observations (tenant_id, site_id, ts, pm25, source)
			SELECT $1::uuid, a, b, c, $5 FROM unnest($2::bigint[], $3::timestamptz[], $4::float4[]) AS t(a,b,c)
			ON CONFLICT (site_id, ts, source) DO UPDATE SET pm25 = EXCLUDED.pm25`, tenant, ids, ts, vals, source)
		n = int(ct.RowsAffected())
		return err
	})
	return
}

// ObsRange returns observations for the tenant's sites in [from,to).
func (s *Store) ObsRange(ctx context.Context, tenant string, from, to time.Time) (out []Obs, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT site_id, ts, pm25 FROM observations WHERE ts >= $1 AND ts < $2 AND pm25 IS NOT NULL`, from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var o Obs
			if err := rows.Scan(&o.SiteID, &o.TS, &o.PM25); err != nil {
				return err
			}
			o.TS = o.TS.UTC()
			out = append(out, o)
		}
		return rows.Err()
	})
	return
}

type Run struct {
	RunTS     time.Time
	Lead      int
	Region    string
	ZarrPath  string
	UnitScale float64
	Corrected bool
	StoredMax float64
	Bytes     int64
	Status    string
	Detail    string
}

func (s *Store) UpsertRun(ctx context.Context, r Run) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO hrrr_runs (run_ts, lead_h, region, zarr_path, unit_scale, corrected, stored_max, bytes, status, detail)
		VALUES ($1,$2,$3,nullif($4,''),$5,$6,$7,$8,$9,nullif($10,''))
		ON CONFLICT (run_ts, lead_h, region) DO UPDATE SET zarr_path=EXCLUDED.zarr_path, unit_scale=EXCLUDED.unit_scale, corrected=EXCLUDED.corrected,
		  stored_max=EXCLUDED.stored_max, bytes=EXCLUDED.bytes, status=EXCLUDED.status, detail=EXCLUDED.detail, ingested_at=now()`,
		r.RunTS, r.Lead, r.Region, r.ZarrPath, r.UnitScale, r.Corrected, r.StoredMax, r.Bytes, r.Status, r.Detail)
	return err
}

// RunStatuses maps "unix|lead" -> status for the region within [from,to].
func (s *Store) RunStatuses(ctx context.Context, region string, from, to time.Time) (map[string]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT run_ts, lead_h, status FROM hrrr_runs WHERE region=$1 AND run_ts BETWEEN $2 AND $3`, region, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var t time.Time
		var l int
		var st string
		if err := rows.Scan(&t, &l, &st); err != nil {
			return nil, err
		}
		m[RunKey(t, l)] = st
	}
	return m, rows.Err()
}

func RunKey(t time.Time, lead int) string { return fmt.Sprintf("%d|%d", t.UTC().Unix(), lead) }

func (s *Store) RunSpan(ctx context.Context, region string) (min, max *time.Time, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT min(run_ts), max(run_ts) FROM hrrr_runs WHERE region=$1`, region).Scan(&min, &max)
	if min != nil {
		u := min.UTC()
		min = &u
	}
	if max != nil {
		u := max.UTC()
		max = &u
	}
	return
}

func (s *Store) ClearZarrPaths(ctx context.Context, paths []string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE hrrr_runs SET zarr_path=NULL WHERE zarr_path = ANY($1)`, paths)
	return err
}

func (s *Store) UpsertFeatures(ctx context.Context, tenant string, run time.Time, lead int, corrected bool, fs []Feature) error {
	return s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		b := &pgx.Batch{}
		for _, f := range fs {
			b.Queue(`INSERT INTO hrrr_features (tenant_id, site_id, run_ts, lead_h, smoke_sfc, smoke_sfc_mean3, smoke_sfc_max3, smoke_col, wind_u, wind_v, corrected)
				VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
				ON CONFLICT (site_id, run_ts, lead_h) DO UPDATE SET smoke_sfc=EXCLUDED.smoke_sfc, smoke_sfc_mean3=EXCLUDED.smoke_sfc_mean3,
				  smoke_sfc_max3=EXCLUDED.smoke_sfc_max3, smoke_col=EXCLUDED.smoke_col, wind_u=EXCLUDED.wind_u, wind_v=EXCLUDED.wind_v, corrected=EXCLUDED.corrected`,
				tenant, f.SiteID, run, lead, f.SmokeSfc, f.SmokeSfcMean3, f.SmokeSfcMax3, f.SmokeCol, f.WindU, f.WindV, corrected)
		}
		br := tx.SendBatch(ctx, b)
		for range fs {
			if _, err := br.Exec(); err != nil {
				br.Close()
				return err
			}
		}
		return br.Close()
	})
}

func (s *Store) LogDone(ctx context.Context, kind, key, status, detail string) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO ingest_log (kind,key,status,detail) VALUES ($1,$2,$3,$4)
		ON CONFLICT (kind,key) DO UPDATE SET status=EXCLUDED.status, detail=EXCLUDED.detail, updated_at=now()`, kind, key, status, detail)
	return err
}

func (s *Store) LogStatuses(ctx context.Context, kind string) (map[string]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT key, status FROM ingest_log WHERE kind=$1`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var k, st string
		if err := rows.Scan(&k, &st); err != nil {
			return nil, err
		}
		m[k] = st
	}
	return m, rows.Err()
}

func (s *Store) RecordCheck(ctx context.Context, batch, sentinel, status, detail string) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO ingest_checks (batch, sentinel, status, detail) VALUES ($1, nullif($2,''), $3, $4)`, batch, sentinel, status, detail)
	return err
}

type RunRow struct {
	RunTS     time.Time
	Lead      int
	UnitScale float64
}

// OKRuns lists successfully ingested (sentinel-passed) runs for the region, oldest first.
func (s *Store) OKRuns(ctx context.Context, region string) ([]RunRow, error) {
	rows, err := s.Pool.Query(ctx, `SELECT run_ts, lead_h, unit_scale FROM hrrr_runs WHERE region=$1 AND status='ok' ORDER BY run_ts, lead_h`, region)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunRow
	for rows.Next() {
		var r RunRow
		if err := rows.Scan(&r.RunTS, &r.Lead, &r.UnitScale); err != nil {
			return nil, err
		}
		r.RunTS = r.RunTS.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SetZarrPath(ctx context.Context, region string, run time.Time, lead int, path string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE hrrr_runs SET zarr_path=$4 WHERE region=$1 AND run_ts=$2 AND lead_h=$3`, region, run, lead, path)
	return err
}

func (s *Store) GetSite(ctx context.Context, tenant string, id int64) (x Site, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id, name, source, external_id, lat, lon FROM sites WHERE id=$1`, id).Scan(&x.ID, &x.Name, &x.Source, &x.ExternalID, &x.Lat, &x.Lon)
	})
	if err == pgx.ErrNoRows {
		err = fmt.Errorf("site %d not found for this tenant", id)
	}
	return
}

// ---------- Phase 2: forecast inputs, forecasts, backtests ----------

type FeatRow struct {
	SiteID        int64    `json:"site_id"`
	RunTS         string   `json:"run_ts"`
	LeadH         int      `json:"lead_h"`
	SmokeSfc      *float64 `json:"smoke_sfc"`
	SmokeSfcMean3 *float64 `json:"smoke_sfc_mean3"`
	SmokeSfcMax3  *float64 `json:"smoke_sfc_max3"`
	SmokeCol      *float64 `json:"smoke_col"`
	WindU         *float64 `json:"wind_u"`
	WindV         *float64 `json:"wind_v"`
	Lon           float64  `json:"lon"`
}

type ObsRow struct {
	SiteID int64   `json:"site_id"`
	TS     string  `json:"ts"`
	PM25   float64 `json:"pm25"`
}

// FeaturesFor returns stored HRRR features for the given sites (nil = all) with run_ts in [from,to).
func (s *Store) FeaturesFor(ctx context.Context, tenant string, sites []int64, from, to time.Time) (out []FeatRow, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT f.site_id, f.run_ts, f.lead_h, f.smoke_sfc, f.smoke_sfc_mean3, f.smoke_sfc_max3, f.smoke_col, f.wind_u, f.wind_v, st.lon
			FROM hrrr_features f JOIN sites st ON st.id=f.site_id
			WHERE f.run_ts >= $1 AND f.run_ts < $2 AND ($3::bigint[] IS NULL OR f.site_id = ANY($3)) ORDER BY f.run_ts, f.site_id, f.lead_h`, from, to, sites)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r FeatRow
			var t time.Time
			if err := rows.Scan(&r.SiteID, &t, &r.LeadH, &r.SmokeSfc, &r.SmokeSfcMean3, &r.SmokeSfcMax3, &r.SmokeCol, &r.WindU, &r.WindV, &r.Lon); err != nil {
				return err
			}
			r.RunTS = t.UTC().Format(time.RFC3339)
			out = append(out, r)
		}
		return rows.Err()
	})
	return
}

// ObsFor returns one value per (site, hour), preferring AirNow over other sources, within [from,to).
func (s *Store) ObsFor(ctx context.Context, tenant string, sites []int64, from, to time.Time) (out []ObsRow, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (site_id, ts) site_id, ts, pm25 FROM observations
			WHERE ts >= $1 AND ts < $2 AND pm25 IS NOT NULL AND ($3::bigint[] IS NULL OR site_id = ANY($3))
			ORDER BY site_id, ts, (source='airnow') DESC`, from, to, sites)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r ObsRow
			var t time.Time
			if err := rows.Scan(&r.SiteID, &t, &r.PM25); err != nil {
				return err
			}
			r.TS = t.UTC().Format(time.RFC3339)
			out = append(out, r)
		}
		return rows.Err()
	})
	return
}

// LatestRunFor returns the newest run_ts <= t that has stored features for the site.
func (s *Store) LatestRunFor(ctx context.Context, tenant string, site int64, t time.Time) (run time.Time, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT max(run_ts) FROM hrrr_features WHERE site_id=$1 AND run_ts <= $2`, site, t).Scan(&run)
	})
	run = run.UTC()
	return
}

type Forecast struct {
	SiteID            int64
	IssueTS, ValidTS  time.Time
	LeadH             int
	ModelVersion      string
	BacktestRunID     *int64
	Levels, Q, QRaw   []float32
	Exceed, ExceedRaw map[string]float64
	ObsLast           *float64
}

func (s *Store) InsertForecasts(ctx context.Context, tenant string, fs []Forecast) error {
	return s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		b := &pgx.Batch{}
		for _, f := range fs {
			b.Queue(`INSERT INTO forecasts (tenant_id, site_id, issue_ts, lead_h, valid_ts, model_version, backtest_run_id, quantile_levels, quantiles, quantiles_raw, exceedance, exceedance_raw, obs_last)
				VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
				ON CONFLICT (tenant_id, site_id, issue_ts, lead_h, model_version, (coalesce(backtest_run_id,0)))
				DO UPDATE SET quantiles=EXCLUDED.quantiles, quantiles_raw=EXCLUDED.quantiles_raw, exceedance=EXCLUDED.exceedance, exceedance_raw=EXCLUDED.exceedance_raw, obs_last=EXCLUDED.obs_last, created_at=now()`,
				tenant, f.SiteID, f.IssueTS, f.LeadH, f.ValidTS, f.ModelVersion, f.BacktestRunID, f.Levels, f.Q, f.QRaw, f.Exceed, f.ExceedRaw, f.ObsLast)
		}
		br := tx.SendBatch(ctx, b)
		for range fs {
			if _, err := br.Exec(); err != nil {
				br.Close()
				return err
			}
		}
		return br.Close()
	})
}

func (s *Store) CreateBacktest(ctx context.Context, tenant, name, version string, from, to time.Time, params []byte) (id int64, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO backtest_runs (tenant_id, name, model_version, window_start, window_end, params, status)
			VALUES ($1::uuid,$2,$3,$4,$5,$6::jsonb,'running') RETURNING id`, tenant, name, version, from, to, string(params)).Scan(&id)
	})
	return
}

func (s *Store) FinishBacktest(ctx context.Context, tenant string, id int64, status string, metrics []byte, notes string) error {
	return s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE backtest_runs SET status=$2, metrics=$3::jsonb, notes=nullif($4,''), finished_at=now() WHERE id=$1`, id, status, nullIfEmpty(metrics), notes)
		return err
	})
}

func nullIfEmpty(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}
