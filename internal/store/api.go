package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

// utcp normalises a nullable timestamp scanned from Postgres (which arrives in the local zone) to UTC.
func utcp(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func nf(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return ErrConflict
	}
	return err
}

// Audit appends to audit_log inside the caller's tenant transaction, so a change and its audit record commit together.
func Audit(ctx context.Context, tx pgx.Tx, tenant, actor, action, entity, entityID string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_log (tenant_id, actor, action, entity, entity_id, detail) VALUES ($1::uuid,$2,$3,$4,$5,$6)`, tenant, actor, action, entity, entityID, b)
	return err
}

// ---------- API keys ----------

func HashKey(key string) string { h := sha256.Sum256([]byte(key)); return hex.EncodeToString(h[:]) }

type APIKey struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	Prefix    string     `json:"prefix"`
	CreatedAt time.Time  `json:"created_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

// CreateKey makes a new key for the tenant and returns it in clear exactly once; only its hash is stored.
func (s *Store) CreateKey(ctx context.Context, tenant, name, actor string) (key string, k APIKey, err error) {
	var raw [32]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return
	}
	key = "plk_" + base64.RawURLEncoding.EncodeToString(raw[:])
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO api_keys (tenant_id, name, prefix, key_hash) VALUES ($1::uuid,$2,$3,$4) RETURNING id, name, prefix, created_at`,
			tenant, name, key[:8], HashKey(key)).Scan(&k.ID, &k.Name, &k.Prefix, &k.CreatedAt); err != nil {
			return err
		}
		return Audit(ctx, tx, tenant, actor, "api_key.created", "api_key", fmt.Sprint(k.ID), map[string]any{"name": name})
	})
	return
}

func (s *Store) ListKeys(ctx context.Context, tenant string) (out []APIKey, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, name, prefix, created_at, revoked_at FROM api_keys ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k APIKey
			if err := rows.Scan(&k.ID, &k.Name, &k.Prefix, &k.CreatedAt, &k.RevokedAt); err != nil {
				return err
			}
			k.CreatedAt, k.RevokedAt = k.CreatedAt.UTC(), utcp(k.RevokedAt)
			out = append(out, k)
		}
		return rows.Err()
	})
	return
}

func (s *Store) RevokeKey(ctx context.Context, tenant string, id int64, actor string) error {
	return s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		ct, err := tx.Exec(ctx, `UPDATE api_keys SET revoked_at = now() WHERE id=$1 AND revoked_at IS NULL`, id)
		if err != nil {
			return err
		}
		if ct.RowsAffected() == 0 {
			return ErrNotFound
		}
		return Audit(ctx, tx, tenant, actor, "api_key.revoked", "api_key", fmt.Sprint(id), map[string]any{})
	})
}

// Principal is the authenticated actor: one API key = one actor.
type Principal struct {
	KeyID    int64
	TenantID string
	KeyName  string
}

func (p Principal) Actor() string { return fmt.Sprintf("key:%d:%s", p.KeyID, p.KeyName) }

// Authenticate resolves a presented key to its tenant via the SECURITY DEFINER lookup (the only cross-tenant read).
func (s *Store) Authenticate(ctx context.Context, key string) (p Principal, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT key_id, tenant_id::text, key_name FROM plume_auth_key($1)`, HashKey(key)).Scan(&p.KeyID, &p.TenantID, &p.KeyName)
	return p, nf(err)
}

// ---------- sites ----------

type APISite struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Source     string    `json:"source"`
	ExternalID string    `json:"external_id"`
	Lat        float64   `json:"lat"`
	Lon        float64   `json:"lon"`
	Active     bool      `json:"active"`
	CreatedAt  time.Time `json:"created_at"`
}

// TenantName returns the tenant's own name (an app session can only see its own tenants row).
func (s *Store) TenantName(ctx context.Context, tenant string) (name string, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT name FROM tenants WHERE id = $1::uuid`, tenant).Scan(&name)
	})
	return
}

const siteCols = `id, name, source, external_id, lat, lon, active, created_at`

func scanSite(r pgx.Row) (x APISite, err error) {
	err = r.Scan(&x.ID, &x.Name, &x.Source, &x.ExternalID, &x.Lat, &x.Lon, &x.Active, &x.CreatedAt)
	x.CreatedAt = x.CreatedAt.UTC()
	return
}

func (s *Store) ListSites(ctx context.Context, tenant string, all bool) (out []APISite, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+siteCols+` FROM sites WHERE active OR $1 ORDER BY id`, all)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scanSite(rows)
			if err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return
}

func (s *Store) GetAPISite(ctx context.Context, tenant string, id int64) (x APISite, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		var e error
		x, e = scanSite(tx.QueryRow(ctx, `SELECT `+siteCols+` FROM sites WHERE id=$1`, id))
		return e
	})
	return x, nf(err)
}

func (s *Store) CreateSite(ctx context.Context, tenant, actor string, in Site) (x APISite, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		var e error
		x, e = scanSite(tx.QueryRow(ctx, `INSERT INTO sites (tenant_id, name, lat, lon, source, external_id) VALUES ($1::uuid,$2,$3,$4,$5,$6) RETURNING `+siteCols,
			tenant, in.Name, in.Lat, in.Lon, in.Source, in.ExternalID))
		if e != nil {
			return e
		}
		return Audit(ctx, tx, tenant, actor, "site.created", "site", fmt.Sprint(x.ID), x)
	})
	return x, nf(err)
}

type SitePatch struct {
	Name     *string
	Lat, Lon *float64
	Active   *bool
}

func (s *Store) UpdateSite(ctx context.Context, tenant, actor string, id int64, p SitePatch) (x APISite, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		var e error
		x, e = scanSite(tx.QueryRow(ctx, `UPDATE sites SET name=coalesce($2,name), lat=coalesce($3,lat), lon=coalesce($4,lon), active=coalesce($5,active) WHERE id=$1 RETURNING `+siteCols,
			id, p.Name, p.Lat, p.Lon, p.Active))
		if e != nil {
			return e
		}
		return Audit(ctx, tx, tenant, actor, "site.updated", "site", fmt.Sprint(id), x)
	})
	return x, nf(err)
}

// DeactivateSite is the DELETE of the API: sites keep their history (observations, features, forecasts, alerts) and stop being
// ingested/forecast/alerted. UpdateSite {"active":true} brings one back.
func (s *Store) DeactivateSite(ctx context.Context, tenant, actor string, id int64) error {
	f := false
	_, err := s.UpdateSite(ctx, tenant, actor, id, SitePatch{Active: &f})
	return err
}

// ---------- stored forecasts ----------

type StoredForecast struct {
	ID           int64              `json:"id"`
	SiteID       int64              `json:"site_id"`
	IssueTS      time.Time          `json:"issue_time"`
	ValidTS      time.Time          `json:"valid_time"`
	LeadH        int                `json:"lead_h"`
	ModelVersion string             `json:"model_version"`
	Levels       []float32          `json:"quantile_levels"`
	Q            []float32          `json:"quantiles"`
	Exceed       map[string]float64 `json:"exceedance"`
	ExceedRaw    map[string]float64 `json:"exceedance_uncalibrated"`
	ObsLast      *float32           `json:"last_observed_pm25,omitempty"`
	CreatedAt    time.Time          `json:"created_at"`
}

const fcCols = `id, site_id, issue_ts, valid_ts, lead_h, model_version, quantile_levels, quantiles, exceedance, exceedance_raw, obs_last, created_at`

func scanFC(r pgx.Rows) (f StoredForecast, err error) {
	err = r.Scan(&f.ID, &f.SiteID, &f.IssueTS, &f.ValidTS, &f.LeadH, &f.ModelVersion, &f.Levels, &f.Q, &f.Exceed, &f.ExceedRaw, &f.ObsLast, &f.CreatedAt)
	f.IssueTS, f.ValidTS, f.CreatedAt = f.IssueTS.UTC(), f.ValidTS.UTC(), f.CreatedAt.UTC()
	return
}

func (s *Store) queryForecasts(ctx context.Context, tenant, q string, args ...any) (out []StoredForecast, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			f, err := scanFC(rows)
			if err != nil {
				return err
			}
			out = append(out, f)
		}
		return rows.Err()
	})
	return
}

// LatestForecast returns every lead of the site's newest live (non-backtest) issue time; the newest write wins per lead.
func (s *Store) LatestForecast(ctx context.Context, tenant string, site int64) ([]StoredForecast, error) {
	return s.queryForecasts(ctx, tenant, `SELECT `+fcCols+` FROM (
		SELECT DISTINCT ON (lead_h) * FROM forecasts
		WHERE site_id=$1 AND backtest_run_id IS NULL AND issue_ts = (SELECT max(issue_ts) FROM forecasts WHERE site_id=$1 AND backtest_run_id IS NULL)
		ORDER BY lead_h, created_at DESC) x ORDER BY lead_h`, site)
}

// LatestForecasts returns, for every site of the tenant, each lead of its newest live issue time: the map's one-call view.
func (s *Store) LatestForecasts(ctx context.Context, tenant string) ([]StoredForecast, error) {
	return s.queryForecasts(ctx, tenant, `SELECT `+fcCols+` FROM (
		SELECT DISTINCT ON (f.site_id, f.lead_h) f.* FROM forecasts f JOIN sites s ON s.id = f.site_id AND s.active
		WHERE f.backtest_run_id IS NULL
		  AND f.issue_ts = (SELECT max(issue_ts) FROM forecasts g WHERE g.site_id = f.site_id AND g.backtest_run_id IS NULL)
		ORDER BY f.site_id, f.lead_h, f.created_at DESC) x ORDER BY site_id, lead_h`)
}

type ObsPoint struct {
	TS   time.Time `json:"ts"`
	PM25 float64   `json:"pm25"`
}

// ObsSeries returns the site's hourly PM2.5 in (from, to], oldest first (AirNow preferred over OpenAQ for the same hour).
func (s *Store) ObsSeries(ctx context.Context, tenant string, site int64, from, to time.Time) (out []ObsPoint, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (ts) ts, pm25 FROM observations WHERE site_id=$1 AND ts > $2 AND ts <= $3 AND pm25 IS NOT NULL
			ORDER BY ts, (source='airnow') DESC`, site, from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p ObsPoint
			if err := rows.Scan(&p.TS, &p.PM25); err != nil {
				return err
			}
			p.TS = p.TS.UTC()
			out = append(out, p)
		}
		return rows.Err()
	})
	return
}

// RecentForecasts lists live forecasts newest first (site 0 = all of the tenant's sites).
func (s *Store) RecentForecasts(ctx context.Context, tenant string, site int64, limit int) ([]StoredForecast, error) {
	return s.queryForecasts(ctx, tenant, `SELECT `+fcCols+` FROM forecasts WHERE backtest_run_id IS NULL AND ($1 = 0 OR site_id = $1)
		ORDER BY issue_ts DESC, site_id, lead_h LIMIT $2`, site, limit)
}

// ---------- alert rules ----------

type Rule struct {
	ID          int64      `json:"id"`
	SiteID      int64      `json:"site_id"`
	Name        string     `json:"name"`
	Threshold   float32    `json:"threshold"`
	LeadH       int        `json:"lead_h"`
	MinProb     float32    `json:"min_probability"`
	RearmHours  int        `json:"rearm_hours"`
	Enabled     bool       `json:"enabled"`
	Firing      bool       `json:"firing"`
	LastFiredAt *time.Time `json:"last_fired_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

const ruleCols = `id, site_id, name, threshold, lead_h, min_prob, rearm_hours, enabled, firing, last_fired_at, created_at`

func scanRule(r pgx.Row) (x Rule, err error) {
	err = r.Scan(&x.ID, &x.SiteID, &x.Name, &x.Threshold, &x.LeadH, &x.MinProb, &x.RearmHours, &x.Enabled, &x.Firing, &x.LastFiredAt, &x.CreatedAt)
	x.CreatedAt, x.LastFiredAt = x.CreatedAt.UTC(), utcp(x.LastFiredAt)
	return
}

func (s *Store) ListRules(ctx context.Context, tenant string, site int64) (out []Rule, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+ruleCols+` FROM alert_rules WHERE ($1=0 OR site_id=$1) ORDER BY id`, site)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scanRule(rows)
			if err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return
}

func (s *Store) CreateRule(ctx context.Context, tenant, actor string, r Rule) (x Rule, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		// The FK to sites ignores RLS, so verify the site is visible to THIS tenant first.
		var one int
		if e := tx.QueryRow(ctx, `SELECT 1 FROM sites WHERE id=$1`, r.SiteID).Scan(&one); e != nil {
			return e
		}
		var e error
		x, e = scanRule(tx.QueryRow(ctx, `INSERT INTO alert_rules (tenant_id, site_id, name, threshold, lead_h, min_prob, rearm_hours, enabled)
			VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8) RETURNING `+ruleCols, tenant, r.SiteID, r.Name, r.Threshold, r.LeadH, r.MinProb, r.RearmHours, r.Enabled))
		if e != nil {
			return e
		}
		return Audit(ctx, tx, tenant, actor, "rule.created", "alert_rule", fmt.Sprint(x.ID), x)
	})
	return x, nf(err)
}

type RulePatch struct {
	Name       *string
	Threshold  *float32
	LeadH      *int
	MinProb    *float32
	RearmHours *int
	Enabled    *bool
}

func (s *Store) UpdateRule(ctx context.Context, tenant, actor string, id int64, p RulePatch) (x Rule, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		var e error
		// changing what a rule means resets its dedup state so the new condition is judged afresh
		x, e = scanRule(tx.QueryRow(ctx, `UPDATE alert_rules SET name=coalesce($2,name), threshold=coalesce($3,threshold), lead_h=coalesce($4,lead_h),
			min_prob=coalesce($5,min_prob), rearm_hours=coalesce($6,rearm_hours), enabled=coalesce($7,enabled),
			firing = CASE WHEN $3 IS NOT NULL OR $4 IS NOT NULL OR $5 IS NOT NULL OR $7 IS NOT NULL THEN false ELSE firing END,
			last_eval_issue = CASE WHEN $3 IS NOT NULL OR $4 IS NOT NULL OR $5 IS NOT NULL OR $7 IS NOT NULL THEN NULL ELSE last_eval_issue END, updated_at=now()
			WHERE id=$1 RETURNING `+ruleCols, id, p.Name, p.Threshold, p.LeadH, p.MinProb, p.RearmHours, p.Enabled))
		if e != nil {
			return e
		}
		return Audit(ctx, tx, tenant, actor, "rule.updated", "alert_rule", fmt.Sprint(id), x)
	})
	return x, nf(err)
}

func (s *Store) DeleteRule(ctx context.Context, tenant, actor string, id int64) error {
	return s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		ct, err := tx.Exec(ctx, `DELETE FROM alert_rules WHERE id=$1`, id)
		if err != nil {
			return err
		}
		if ct.RowsAffected() == 0 {
			return ErrNotFound
		}
		return Audit(ctx, tx, tenant, actor, "rule.deleted", "alert_rule", fmt.Sprint(id), map[string]any{})
	})
}

// ---------- alerts, audit, webhook ----------

type AlertRow struct {
	ID          int64           `json:"id"`
	RuleID      int64           `json:"rule_id"`
	SiteID      int64           `json:"site_id"`
	IssueTS     time.Time       `json:"issue_time"`
	ValidTS     time.Time       `json:"valid_time"`
	LeadH       int             `json:"lead_h"`
	Threshold   float32         `json:"threshold"`
	Prob        float32         `json:"probability"`
	MinProb     float32         `json:"min_probability"`
	Status      string          `json:"delivery_status"`
	Attempts    int             `json:"delivery_attempts"`
	LastError   *string         `json:"delivery_error,omitempty"`
	FiredAt     time.Time       `json:"fired_at"`
	DeliveredAt *time.Time      `json:"delivered_at,omitempty"`
	Payload     json.RawMessage `json:"payload"`
}

func (s *Store) ListAlerts(ctx context.Context, tenant string, site int64, limit int) (out []AlertRow, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, rule_id, site_id, issue_ts, valid_ts, lead_h, threshold, prob, min_prob, status, attempts, last_error, fired_at, delivered_at, payload
			FROM alerts WHERE ($1=0 OR site_id=$1) ORDER BY id DESC LIMIT $2`, site, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a AlertRow
			if err := rows.Scan(&a.ID, &a.RuleID, &a.SiteID, &a.IssueTS, &a.ValidTS, &a.LeadH, &a.Threshold, &a.Prob, &a.MinProb, &a.Status, &a.Attempts, &a.LastError, &a.FiredAt, &a.DeliveredAt, &a.Payload); err != nil {
				return err
			}
			a.IssueTS, a.ValidTS, a.FiredAt, a.DeliveredAt = a.IssueTS.UTC(), a.ValidTS.UTC(), a.FiredAt.UTC(), utcp(a.DeliveredAt)
			out = append(out, a)
		}
		return rows.Err()
	})
	return
}

type AuditRow struct {
	ID       int64           `json:"id"`
	At       time.Time       `json:"at"`
	Actor    string          `json:"actor"`
	Action   string          `json:"action"`
	Entity   string          `json:"entity"`
	EntityID *string         `json:"entity_id,omitempty"`
	Detail   json.RawMessage `json:"detail"`
}

func (s *Store) ListAudit(ctx context.Context, tenant string, limit int) (out []AuditRow, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, at, actor, action, entity, entity_id, detail FROM audit_log ORDER BY id DESC LIMIT $1`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a AuditRow
			if err := rows.Scan(&a.ID, &a.At, &a.Actor, &a.Action, &a.Entity, &a.EntityID, &a.Detail); err != nil {
				return err
			}
			a.At = a.At.UTC()
			out = append(out, a)
		}
		return rows.Err()
	})
	return
}

type Webhook struct {
	URL       string    `json:"url"`
	UpdatedAt time.Time `json:"updated_at"`
	Secret    string    `json:"-"`
}

func (s *Store) GetWebhook(ctx context.Context, tenant string) (w Webhook, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT url, secret, updated_at FROM webhooks`).Scan(&w.URL, &w.Secret, &w.UpdatedAt)
	})
	w.UpdatedAt = w.UpdatedAt.UTC()
	return w, nf(err)
}

// SetWebhook stores the tenant's URL. A signing secret is generated on first set (or when rotate); it is returned only then.
func (s *Store) SetWebhook(ctx context.Context, tenant, actor, url string, rotate bool) (newSecret string, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		var have bool
		if e := tx.QueryRow(ctx, `SELECT true FROM webhooks`).Scan(&have); e != nil && !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		if !have || rotate {
			var raw [24]byte
			if _, e := rand.Read(raw[:]); e != nil {
				return e
			}
			newSecret = "whsec_" + hex.EncodeToString(raw[:])
		}
		if _, e := tx.Exec(ctx, `INSERT INTO webhooks (tenant_id, url, secret) VALUES ($1::uuid,$2,coalesce(nullif($3,''),'-'))
			ON CONFLICT (tenant_id) DO UPDATE SET url=EXCLUDED.url, secret=CASE WHEN $3 <> '' THEN $3 ELSE webhooks.secret END, updated_at=now()`, tenant, url, newSecret); e != nil {
			return e
		}
		return Audit(ctx, tx, tenant, actor, "webhook.set", "webhook", "", map[string]any{"url": url, "secret_rotated": newSecret != ""})
	})
	return
}

func (s *Store) DeleteWebhook(ctx context.Context, tenant, actor string) error {
	return s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM webhooks`); err != nil {
			return err
		}
		return Audit(ctx, tx, tenant, actor, "webhook.deleted", "webhook", "", map[string]any{})
	})
}
