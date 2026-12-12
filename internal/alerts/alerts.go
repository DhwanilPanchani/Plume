// Package alerts evaluates per-site threshold rules against fresh forecasts and delivers fired alerts.
//
// Rule: "P(PM2.5 > threshold at lead L) >= min_prob". Dedup state lives on the rule (alert_rules.firing):
//   - condition true and not firing                      -> fire, firing=true
//   - condition true, firing, >= rearm_hours since the last alert (in issue time) -> fire again (reminder)
//   - condition true, firing, sooner                      -> suppressed
//   - condition false                                     -> firing=false (re-armed; the next exceedance fires immediately)
//
// The in-app `alerts` row is the log of record and is written (with the rule state) in one transaction BEFORE any delivery is
// attempted. Delivery is a webhook POST to the tenant's URL: up to 3 attempts with exponential backoff, and a delivery that still fails is kept as status
// 'failed' with the error, plus an audit entry, never dropped.
package alerts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"plume/internal/store"
)

// MaxAttempts caps automatic delivery: the first POST plus two retries with exponential backoff, then the alert is permanently 'failed'.
const MaxAttempts = 3

type Engine struct {
	St         *store.Store
	HTTP       *http.Client  // nil => NewClient(false)
	RetryDelay time.Duration // base backoff: waits RetryDelay, then 2x, between attempts (default 2s)
	Log        func(string, ...any)
}

// NewClient is the webhook HTTP client: 5s timeout, no redirects, and (unless allowPrivate) it refuses to connect to loopback,
// private, link-local or unspecified addresses -- checked after DNS resolution, so a tenant cannot aim webhooks at internal services.
func NewClient(allowPrivate bool) *http.Client {
	d := &net.Dialer{Timeout: 3 * time.Second, Control: func(network, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if !allowPrivate && (ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()) {
			return fmt.Errorf("webhook target %s is not a public address", host)
		}
		return nil
	}}
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: d.DialContext},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (e *Engine) logf(f string, a ...any) {
	if e.Log != nil {
		e.Log(f, a...)
	}
}

// Payload is the JSON body of a webhook POST (and the stored alerts.payload).
type Payload struct {
	Event     string    `json:"event"` // "alert.fired"
	AlertID   int64     `json:"alert_id"`
	TenantID  string    `json:"tenant_id"`
	Rule      PRule     `json:"rule"`
	Site      PSite     `json:"site"`
	Condition PCond     `json:"condition"`
	Prob      float64   `json:"probability"`
	IssueTime time.Time `json:"issue_time"`
	ValidTime time.Time `json:"valid_time"`
	Model     string    `json:"model_version"`
	FiredAt   time.Time `json:"fired_at"`
	Repeat    bool      `json:"repeat"` // true when this is a reminder for a condition that has persisted
}
type PRule struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}
type PSite struct {
	ID   int64   `json:"id"`
	Name string  `json:"name"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
}
type PCond struct {
	Threshold float64 `json:"pm25_threshold_ugm3"`
	LeadH     int     `json:"lead_h"`
	MinProb   float64 `json:"min_probability"`
}

type pending struct {
	id      int64
	payload []byte
	prior   int    // delivery attempts made before this run (redelivery)
	actor   string // non-empty for a manual redelivery: the audit actor
}

// Evaluate judges every enabled rule of the site against the live forecasts of one issue time, records fired alerts, then
// delivers them. It returns the number of alerts fired. Safe to call repeatedly for the same issue time (idempotent).
func (e *Engine) Evaluate(ctx context.Context, tenant string, site int64, issue time.Time) (int, error) {
	var todo []pending
	err := e.St.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		type fc struct {
			id     int64
			valid  time.Time
			model  string
			exceed map[string]float64
		}
		fcs := map[int]fc{}
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (lead_h) lead_h, id, valid_ts, model_version, exceedance FROM forecasts
			WHERE site_id=$1 AND issue_ts=$2 AND backtest_run_id IS NULL ORDER BY lead_h, created_at DESC`, site, issue)
		if err != nil {
			return err
		}
		for rows.Next() {
			var lead int
			var f fc
			if err := rows.Scan(&lead, &f.id, &f.valid, &f.model, &f.exceed); err != nil {
				rows.Close()
				return err
			}
			fcs[lead] = f
		}
		rows.Close()
		if len(fcs) == 0 {
			return nil
		}
		var ps PSite
		if err := tx.QueryRow(ctx, `SELECT id, name, lat, lon FROM sites WHERE id=$1 AND active`, site).Scan(&ps.ID, &ps.Name, &ps.Lat, &ps.Lon); err != nil {
			if err == pgx.ErrNoRows {
				return nil // inactive/foreign site: nothing to alert on
			}
			return err
		}
		rrows, err := tx.Query(ctx, `SELECT id, name, threshold, lead_h, min_prob, rearm_hours, firing, last_eval_issue,
				(SELECT max(issue_ts) FROM alerts a WHERE a.rule_id = r.id)
			FROM alert_rules r WHERE site_id=$1 AND enabled ORDER BY id FOR UPDATE`, site)
		if err != nil {
			return err
		}
		type rule struct {
			id                  int64
			name                string
			thr, minp           float32
			lead, rearm         int
			firing              bool
			lastEval, lastAlert *time.Time
		}
		var rules []rule
		for rrows.Next() {
			var r rule
			if err := rrows.Scan(&r.id, &r.name, &r.thr, &r.lead, &r.minp, &r.rearm, &r.firing, &r.lastEval, &r.lastAlert); err != nil {
				rrows.Close()
				return err
			}
			rules = append(rules, r)
		}
		rrows.Close()
		for _, r := range rules {
			f, ok := fcs[r.lead]
			if !ok || (r.lastEval != nil && !issue.After(*r.lastEval)) {
				continue // no forecast for this lead yet, or this issue time (or a later one) was already judged
			}
			p, have := f.exceed[strconv.FormatFloat(float64(r.thr), 'f', -1, 32)]
			if !have {
				continue
			}
			cond := float32(p) >= r.minp
			fire, repeat := false, false
			switch {
			case cond && !r.firing:
				fire = true
			case cond && r.firing:
				if r.lastAlert == nil || issue.Sub(*r.lastAlert) >= time.Duration(r.rearm)*time.Hour {
					fire, repeat = true, true
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE alert_rules SET firing=$2, last_eval_issue=$3, last_fired_at=CASE WHEN $4 THEN now() ELSE last_fired_at END WHERE id=$1`,
				r.id, cond, issue, fire); err != nil {
				return err
			}
			if !fire {
				continue
			}
			pl := Payload{Event: "alert.fired", TenantID: tenant, Rule: PRule{r.id, r.name}, Site: ps,
				Condition: PCond{float64(r.thr), r.lead, float64(r.minp)}, Prob: p, IssueTime: issue.UTC(), ValidTime: f.valid.UTC(), Model: f.model, Repeat: repeat}
			var id int64
			var firedAt time.Time
			if err := tx.QueryRow(ctx, `INSERT INTO alerts (tenant_id, rule_id, site_id, issue_ts, valid_ts, lead_h, threshold, prob, min_prob, model_version, payload, status)
				VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9,$10,'{}','pending') RETURNING id, fired_at`,
				tenant, r.id, site, issue, f.valid, r.lead, r.thr, p, r.minp, f.model).Scan(&id, &firedAt); err != nil {
				return err
			}
			pl.AlertID, pl.FiredAt = id, firedAt.UTC()
			b, _ := json.Marshal(pl)
			if _, err := tx.Exec(ctx, `UPDATE alerts SET payload=$2 WHERE id=$1`, id, b); err != nil {
				return err
			}
			if err := store.Audit(ctx, tx, tenant, "system", "alert.fired", "alert", fmt.Sprint(id),
				map[string]any{"rule_id": r.id, "site_id": site, "probability": p, "threshold": r.thr, "lead_h": r.lead, "repeat": repeat}); err != nil {
				return err
			}
			todo = append(todo, pending{id: id, payload: b})
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, d := range todo {
		e.deliver(ctx, tenant, d)
	}
	return len(todo), nil
}

// deliver POSTs one alert to the tenant's webhook (up to MaxAttempts, exponential backoff), then records the outcome. It never returns an error to the
// caller: a failed delivery is data (status 'failed' + audit), and the alert itself is already committed.
func (e *Engine) deliver(ctx context.Context, tenant string, d pending) {
	hook, err := e.St.GetWebhook(ctx, tenant)
	if err == store.ErrNotFound {
		e.finish(ctx, tenant, d, "no_webhook", 0, "", "")
		return
	}
	if err != nil {
		e.finish(ctx, tenant, d, "pending", 0, "webhook lookup failed: "+err.Error(), "")
		return
	}
	client, delay := e.HTTP, e.RetryDelay
	if client == nil {
		client = NewClient(false)
	}
	if delay == 0 {
		delay = 2 * time.Second
	}
	var lastErr string
	for attempt := 1; attempt <= MaxAttempts; attempt++ {
		if lastErr = e.post(ctx, client, hook, d); lastErr == "" {
			e.finish(ctx, tenant, d, "delivered", attempt, "", "")
			return
		}
		e.logf("alert %d webhook attempt %d/%d failed: %s", d.id, attempt, MaxAttempts, lastErr)
		if attempt < MaxAttempts {
			select {
			case <-time.After(delay << (attempt - 1)): // exponential: delay, 2*delay, ...
			case <-ctx.Done():
				e.finish(ctx, tenant, d, "failed", attempt, lastErr+" (cancelled before retry)", "alert.delivery_failed")
				return
			}
		}
	}
	e.finish(ctx, tenant, d, "failed", MaxAttempts, lastErr, "alert.delivery_failed")
}

func (e *Engine) post(ctx context.Context, c *http.Client, h store.Webhook, d pending) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.URL, bytes.NewReader(d.payload))
	if err != nil {
		return err.Error()
	}
	mac := hmac.New(sha256.New, []byte(h.Secret))
	mac.Write(d.payload)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "plume-alerts/1")
	req.Header.Set("X-Plume-Event", "alert.fired")
	req.Header.Set("X-Plume-Delivery", strconv.FormatInt(d.id, 10))
	if d.actor != "" {
		req.Header.Set("X-Plume-Redelivery", "true")
	}
	req.Header.Set("X-Plume-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	resp, err := c.Do(req)
	if err != nil {
		return err.Error()
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Sprintf("webhook returned HTTP %d", resp.StatusCode)
	}
	return ""
}

// finish records the delivery outcome; a permanent failure and every manual redelivery outcome also go to the audit log.
func (e *Engine) finish(ctx context.Context, tenant string, d pending, status string, attempts int, errMsg, audit string) {
	ctx = context.WithoutCancel(ctx) // the outcome must be recorded even if the caller is shutting down
	id, total := d.id, d.prior+attempts
	err := e.St.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE alerts SET status=$2, attempts=$3, last_error=nullif($4,''), delivered_at=CASE WHEN $2='delivered' THEN now() END WHERE id=$1`, id, status, total, errMsg); err != nil {
			return err
		}
		actor, action := "system", audit
		if d.actor != "" {
			actor, action = d.actor, "alert.redelivery_"+status
		}
		if action != "" {
			return store.Audit(ctx, tx, tenant, actor, action, "alert", fmt.Sprint(id), map[string]any{"attempts": attempts, "total_attempts": total, "error": errMsg})
		}
		return nil
	})
	if err != nil {
		e.logf("!!! alert %d: could not record delivery outcome %q: %v", id, status, err)
	}
	if status == "failed" {
		e.logf("!!! alert %d delivery PERMANENTLY FAILED after %d attempts: %s", id, attempts, errMsg)
	}
}

// Redeliver retries the webhook delivery of a failed (or stuck pending) alert: same payload, same signature scheme, same SSRF-guarded
// client, same retry-once behaviour. Delivered and no_webhook alerts are refused. The request and its outcome are audited under actor.
// Returns the final status.
func (e *Engine) Redeliver(ctx context.Context, tenant string, alertID int64, actor string) (string, error) {
	var status string
	var payload []byte
	var attempts int
	err := e.St.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT status, payload, attempts FROM alerts WHERE id=$1 FOR UPDATE`, alertID).Scan(&status, &payload, &attempts); err != nil {
			return err
		}
		if status != "failed" && status != "pending" {
			return fmt.Errorf("alert %d has status %q: only failed or pending deliveries can be redelivered", alertID, status)
		}
		return store.Audit(ctx, tx, tenant, actor, "alert.redelivery_requested", "alert", fmt.Sprint(alertID), map[string]any{"previous_status": status, "previous_attempts": attempts})
	})
	if err == pgx.ErrNoRows {
		return "", store.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	e.deliver(ctx, tenant, pending{id: alertID, payload: payload, prior: attempts, actor: actor})
	var final string
	err = e.St.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status FROM alerts WHERE id=$1`, alertID).Scan(&final)
	})
	return final, err
}
