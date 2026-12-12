package tests

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"plume/internal/alerts"
	"plume/internal/api"
	"plume/internal/config"
	"plume/internal/store"
)

type apiEnv struct {
	cfg *config.Config
	st  *store.Store
	srv *httptest.Server
}

func newAPIEnv(t *testing.T) *apiEnv {
	t.Helper()
	cfg, _ := scratch(t)
	st, err := store.New(context.Background(), cfg.DSN("app"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Pool.Close)
	srv := httptest.NewServer((&api.Server{St: st, Log: t.Logf}).Handler())
	t.Cleanup(srv.Close)
	return &apiEnv{cfg, st, srv}
}

func (e *apiEnv) key(t *testing.T, tenantName string) (tenant, key string) {
	t.Helper()
	tenant = tenantID(t, e.cfg, tenantName)
	key, _, err := e.st.CreateKey(context.Background(), tenant, tenantName+"-key", "test")
	if err != nil {
		t.Fatal(err)
	}
	return tenant, key
}

func (e *apiEnv) do(t *testing.T, method, path, key string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	b, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(b, &out)
	return resp.StatusCode, out
}

func num(m map[string]any, k string) int64 { v, _ := m[k].(float64); return int64(v) }

func seedForecast(t *testing.T, st *store.Store, tenant string, site int64, issue time.Time, lead int, p35, p55 float64) {
	t.Helper()
	err := st.InsertForecasts(context.Background(), tenant, []store.Forecast{{SiteID: site, IssueTS: issue, ValidTS: issue.Add(time.Duration(lead) * time.Hour), LeadH: lead, ModelVersion: "test",
		Levels: []float32{0.1, 0.5, 0.9}, Q: []float32{1, 5, 40}, QRaw: []float32{1, 5, 38},
		Exceed: map[string]float64{"35.5": p35, "55.5": p55}, ExceedRaw: map[string]float64{"35.5": p35, "55.5": p55}}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAPITenantIsolationEndToEnd(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	ta, ka := e.key(t, "tenant-a")
	tb, kb := e.key(t, "tenant-b")

	// --- authentication
	if c, _ := e.do(t, "GET", "/v1/sites", "", nil); c != 401 {
		t.Fatalf("no key: want 401, got %d", c)
	}
	if c, _ := e.do(t, "GET", "/v1/sites", "plk_not-a-key", nil); c != 401 {
		t.Fatalf("bad key: want 401, got %d", c)
	}
	// hashed at rest: the clear key appears nowhere in api_keys
	admin, err := pgx.Connect(ctx, e.cfg.DSN("admin"))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	var leaked int
	admin.QueryRow(ctx, `SELECT count(*) FROM api_keys WHERE key_hash=$1 OR prefix=$1 OR name=$1`, ka).Scan(&leaked)
	var hashLen int
	admin.QueryRow(ctx, `SELECT length(key_hash) FROM api_keys LIMIT 1`).Scan(&hashLen)
	if leaked != 0 || hashLen != 64 {
		t.Fatalf("api key must be stored only as a SHA-256 hash (leaked=%d hashLen=%d)", leaked, hashLen)
	}

	// --- A creates data
	c, r := e.do(t, "POST", "/v1/sites", ka, map[string]any{"name": "Alpha", "lat": 39.5, "lon": -121.5, "source": "airnow", "external_id": "AAA"})
	if c != 201 {
		t.Fatalf("create site: %d %v", c, r)
	}
	siteA := num(r["site"].(map[string]any), "id")
	// the same external id is a different site for another tenant (uniqueness is per tenant)
	c, r = e.do(t, "POST", "/v1/sites", kb, map[string]any{"name": "Bravo", "lat": 40, "lon": -122, "source": "airnow", "external_id": "AAA"})
	if c != 201 {
		t.Fatalf("tenant B same external_id: %d %v", c, r)
	}
	siteB := num(r["site"].(map[string]any), "id")
	if c, _ = e.do(t, "POST", "/v1/sites", ka, map[string]any{"name": "dup", "lat": 1, "lon": 1, "source": "airnow", "external_id": "AAA"}); c != 409 {
		t.Fatalf("duplicate within a tenant: want 409, got %d", c)
	}
	c, r = e.do(t, "POST", "/v1/alert-rules", ka, map[string]any{"site_id": siteA, "name": "usg 6h", "threshold": 35.5, "lead_h": 6, "min_probability": 0.5})
	if c != 201 {
		t.Fatalf("create rule: %d %v", c, r)
	}
	ruleA := num(r, "id")
	if c, r = e.do(t, "PUT", "/v1/webhook", ka, map[string]any{"url": "https://example.org/hook"}); c != 200 || r["signing_secret"] == nil {
		t.Fatalf("set webhook: %d %v", c, r)
	}
	seedForecast(t, e.st, ta, siteA, time.Date(2023, 8, 20, 12, 0, 0, 0, time.UTC), 6, 0.7, 0.2)

	// --- A sees its data
	if c, r = e.do(t, "GET", fmt.Sprintf("/v1/sites/%d/forecast", siteA), ka, nil); c != 200 {
		t.Fatalf("A forecast: %d %v", c, r)
	}
	fc := r["forecasts"].([]any)[0].(map[string]any)
	if fc["exceedance"].(map[string]any)["35.5"].(float64) != 0.7 {
		t.Fatalf("exceedance not returned: %v", fc)
	}

	// --- B must see NOTHING of A, through every endpoint
	if c, r = e.do(t, "GET", "/v1/sites", kb, nil); c != 200 || len(r["sites"].([]any)) != 1 || num(r["sites"].([]any)[0].(map[string]any), "id") != siteB {
		t.Fatalf("B's site list must contain only B's site: %d %v", c, r)
	}
	for _, rq := range []struct{ m, p string }{
		{"GET", fmt.Sprintf("/v1/sites/%d", siteA)}, {"PUT", fmt.Sprintf("/v1/sites/%d", siteA)}, {"DELETE", fmt.Sprintf("/v1/sites/%d", siteA)},
		{"GET", fmt.Sprintf("/v1/sites/%d/forecast", siteA)}, {"PUT", fmt.Sprintf("/v1/alert-rules/%d", ruleA)}, {"DELETE", fmt.Sprintf("/v1/alert-rules/%d", ruleA)},
	} {
		body := any(nil)
		if rq.m == "PUT" {
			body = map[string]any{"name": "hijack"}
		}
		if c, _ = e.do(t, rq.m, rq.p, kb, body); c != 404 {
			t.Errorf("B %s %s: want 404, got %d", rq.m, rq.p, c)
		}
	}
	// B cannot attach a rule to A's site (the FK check itself ignores RLS, so the store verifies visibility)
	if c, r = e.do(t, "POST", "/v1/alert-rules", kb, map[string]any{"site_id": siteA, "name": "x", "threshold": 35.5, "lead_h": 6, "min_probability": 0.5}); c != 400 {
		t.Errorf("B rule on A's site: want 400, got %d %v", c, r)
	}
	for _, p := range []string{"/v1/alert-rules", "/v1/alerts", "/v1/forecasts", "/v1/webhook"} {
		c, r = e.do(t, "GET", p, kb, nil)
		for _, k := range []string{"rules", "alerts", "forecasts"} {
			if l, ok := r[k].([]any); ok && len(l) != 0 {
				t.Errorf("B GET %s leaked %d rows", p, len(l))
			}
		}
		if p == "/v1/webhook" && c != 404 {
			t.Errorf("B must not see A's webhook, got %d", c)
		}
	}
	if c, r = e.do(t, "GET", "/v1/audit", kb, nil); c != 200 {
		t.Fatal(c)
	}
	for _, a := range r["audit"].([]any) {
		if d, _ := json.Marshal(a); strings.Contains(string(d), "Alpha") || strings.Contains(string(d), "usg 6h") {
			t.Errorf("B's audit log contains A's activity: %s", d)
		}
	}
	// dashboard endpoints: latest-per-site forecasts and observations are tenant-scoped too
	v := 7.5
	if _, err := e.st.UpsertObs(ctx, ta, "airnow", []store.Obs{{SiteID: siteA, TS: time.Date(2023, 8, 20, 11, 0, 0, 0, time.UTC), PM25: &v}}); err != nil {
		t.Fatal(err)
	}
	seedForecast(t, e.st, ta, siteA, time.Date(2023, 8, 20, 18, 0, 0, 0, time.UTC), 6, 0.9, 0.5) // a newer issue supersedes the 12Z one
	if c, r = e.do(t, "GET", "/v1/forecasts/latest", ka, nil); c != 200 || len(r["sites"].([]any)) != 1 {
		t.Fatalf("A latest: %d %v", c, r)
	} else if got := r["sites"].([]any)[0].(map[string]any)["issue_time"]; got != "2023-08-20T18:00:00Z" {
		t.Fatalf("latest must be the newest issue time, got %v", got)
	}
	if c, r = e.do(t, "GET", "/v1/forecasts/latest", kb, nil); c != 200 || len(r["sites"].([]any)) != 0 {
		t.Fatalf("B latest must be empty: %d %v", c, r)
	}
	if c, r = e.do(t, "GET", fmt.Sprintf("/v1/sites/%d/observations?until=2023-08-20T12:00:00Z&hours=6", siteA), ka, nil); c != 200 || len(r["observations"].([]any)) != 1 {
		t.Fatalf("A observations: %d %v", c, r)
	}
	if c, _ = e.do(t, "GET", fmt.Sprintf("/v1/sites/%d/observations", siteA), kb, nil); c != 404 {
		t.Errorf("B reading A's observations: want 404, got %d", c)
	}
	if c, _ = e.do(t, "GET", fmt.Sprintf("/v1/sites/%d/observations?hours=0", siteA), ka, nil); c != 400 {
		t.Errorf("hours=0: want 400, got %d", c)
	}

	// A's data is intact after B's attempts
	if c, r = e.do(t, "GET", fmt.Sprintf("/v1/sites/%d", siteA), ka, nil); c != 200 || r["name"] != "Alpha" || r["active"] != true {
		t.Fatalf("A's site was altered by B: %d %v", c, r)
	}

	// --- RLS below the API: the app role with B's tenant set, or with none set, sees no A rows in any new table
	for _, tbl := range []string{"alert_rules", "alerts", "audit_log", "webhooks", "api_keys", "forecasts", "sites"} {
		var n int
		_ = e.st.WithTenant(ctx, tb, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM `+tbl+` WHERE tenant_id=$1::uuid`, ta).Scan(&n)
		})
		if n != 0 {
			t.Errorf("table %s: tenant B session can see %d rows of tenant A", tbl, n)
		}
		var none int
		_ = e.st.WithTenant(ctx, "", func(tx pgx.Tx) error { return tx.QueryRow(ctx, `SELECT count(*) FROM `+tbl).Scan(&none) })
		if none != 0 {
			t.Errorf("table %s: a session with no tenant sees %d rows", tbl, none)
		}
	}
	// the audit log is append-only for the application role
	err = e.st.WithTenant(ctx, ta, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, `DELETE FROM audit_log`); return err })
	if err == nil {
		t.Error("app role must not be able to delete audit rows")
	}
	err = e.st.WithTenant(ctx, ta, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, `UPDATE audit_log SET action='x'`); return err })
	if err == nil {
		t.Error("app role must not be able to edit audit rows")
	}

	// --- audit of A's changes, with actor
	c, r = e.do(t, "GET", "/v1/audit", ka, nil)
	actions := map[string]bool{}
	for _, a := range r["audit"].([]any) {
		m := a.(map[string]any)
		actions[m["action"].(string)] = true
		if m["action"] != "api_key.created" && !strings.HasPrefix(m["actor"].(string), "key:") {
			t.Errorf("audit actor should be the API key, got %v", m["actor"])
		}
	}
	for _, want := range []string{"site.created", "rule.created", "webhook.set", "api_key.created"} {
		if !actions[want] {
			t.Errorf("audit log missing %q (have %v)", want, actions)
		}
	}
	// the webhook signing secret is never written to the audit log
	if c, r = e.do(t, "GET", "/v1/audit", ka, nil); strings.Contains(fmt.Sprint(r), "whsec_") {
		t.Error("audit log leaks the webhook secret")
	}

	// --- validation
	for name, body := range map[string]map[string]any{
		"bad threshold": {"site_id": siteA, "name": "x", "threshold": 12.0, "lead_h": 6, "min_probability": 0.5},
		"bad lead":      {"site_id": siteA, "name": "x", "threshold": 35.5, "lead_h": 5, "min_probability": 0.5},
		"bad prob":      {"site_id": siteA, "name": "x", "threshold": 35.5, "lead_h": 6, "min_probability": 1.5},
		"unknown field": {"site_id": siteA, "name": "x", "threshold": 35.5, "lead_h": 6, "min_probability": 0.5, "evil": 1},
	} {
		if c, _ = e.do(t, "POST", "/v1/alert-rules", ka, body); c != 400 {
			t.Errorf("%s: want 400, got %d", name, c)
		}
	}
	if c, _ = e.do(t, "POST", "/v1/sites", ka, map[string]any{"name": "x", "lat": 95, "lon": 0, "source": "airnow", "external_id": "Z"}); c != 400 {
		t.Errorf("lat 95: want 400, got %d", c)
	}
	if c, _ = e.do(t, "PUT", "/v1/webhook", ka, map[string]any{"url": "ftp://x"}); c != 400 {
		t.Errorf("ftp webhook: want 400, got %d", c)
	}

	// --- DELETE deactivates (history kept), then revoked keys stop working
	if c, _ = e.do(t, "DELETE", fmt.Sprintf("/v1/sites/%d", siteA), ka, nil); c != 204 {
		t.Fatalf("delete site: %d", c)
	}
	if c, r = e.do(t, "GET", "/v1/sites", ka, nil); len(r["sites"].([]any)) != 0 {
		t.Errorf("deactivated site still listed: %v", r)
	}
	keys, _ := e.st.ListKeys(ctx, ta)
	if err := e.st.RevokeKey(ctx, ta, keys[0].ID, "test"); err != nil {
		t.Fatal(err)
	}
	if c, _ = e.do(t, "GET", "/v1/sites", ka, nil); c != 401 {
		t.Fatalf("revoked key: want 401, got %d", c)
	}
	_ = tb
}

// ---------- alert engine ----------

func alertFixture(t *testing.T, e *apiEnv, tenantName string, rearm int) (tenant string, site int64, rule store.Rule) {
	t.Helper()
	tenant = tenantID(t, e.cfg, tenantName)
	ctx := context.Background()
	site, err := e.st.UpsertSite(ctx, tenant, store.Site{Name: "S", Source: "airnow", ExternalID: "S1", Lat: 40, Lon: -122})
	if err != nil {
		t.Fatal(err)
	}
	rule, err = e.st.CreateRule(ctx, tenant, "test", store.Rule{SiteID: site, Name: "usg", Threshold: 35.5, LeadH: 6, MinProb: 0.5, RearmHours: rearm, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return
}

func TestAlertDedupDoesNotSpam(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	tenant, site, rule := alertFixture(t, e, "dedup", 24)
	off, _ := e.st.CreateRule(ctx, tenant, "test", store.Rule{SiteID: site, Name: "disabled", Threshold: 35.5, LeadH: 6, MinProb: 0.01, RearmHours: 1, Enabled: false})
	eng := &alerts.Engine{St: e.st, Log: t.Logf}
	t0 := time.Date(2023, 8, 20, 0, 0, 0, 0, time.UTC)
	step := func(hours int, p float64, wantFired int, why string) {
		t.Helper()
		issue := t0.Add(time.Duration(hours) * time.Hour)
		seedForecast(t, e.st, tenant, site, issue, 6, p, p/3)
		n, err := eng.Evaluate(ctx, tenant, site, issue)
		if err != nil || n != wantFired {
			t.Fatalf("+%dh p=%.1f (%s): fired %d err %v, want %d", hours, p, why, n, err, wantFired)
		}
	}
	step(0, 0.2, 0, "below threshold")
	step(6, 0.7, 1, "first exceedance fires")
	step(12, 0.8, 0, "still exceeding: suppressed")
	step(18, 0.9, 0, "still exceeding, 12h < rearm 24h: suppressed")
	step(30, 0.9, 1, "24h since the last alert: one reminder")
	step(36, 0.9, 0, "suppressed again")
	step(42, 0.1, 0, "condition cleared: re-armed")
	step(48, 0.6, 1, "new exceedance after clearing fires immediately")
	// re-running the same issue time (service re-run) must not fire again
	if n, err := eng.Evaluate(ctx, tenant, site, t0.Add(48*time.Hour)); err != nil || n != 0 {
		t.Fatalf("re-evaluating an already judged issue fired %d (err %v)", n, err)
	}
	// replaying an OLDER issue must not touch state
	if n, _ := eng.Evaluate(ctx, tenant, site, t0.Add(6*time.Hour)); n != 0 {
		t.Fatalf("older issue fired %d", n)
	}
	al, _ := e.st.ListAlerts(ctx, tenant, site, 100)
	if len(al) != 3 {
		t.Fatalf("want exactly 3 alerts over 9 runs (first fire, one reminder, fire after clearing), got %d", len(al))
	}
	rules, _ := e.st.ListRules(ctx, tenant, site)
	for _, r := range rules {
		if r.ID == off.ID && (r.Firing || r.LastFiredAt != nil) {
			t.Error("disabled rule must never fire")
		}
		if r.ID == rule.ID && !r.Firing {
			t.Error("rule should be in the firing state at the end")
		}
	}
	reminders := 0
	for _, a := range al {
		var p alerts.Payload
		_ = json.Unmarshal(a.Payload, &p)
		if p.Repeat {
			reminders++
		}
		if a.Status != "no_webhook" {
			t.Errorf("no webhook configured: status should be no_webhook (logged in-app only), got %s", a.Status)
		}
	}
	if reminders != 1 {
		t.Errorf("want 1 reminder alert, got %d", reminders)
	}
	// every fired alert is in the audit log
	au, _ := e.st.ListAudit(ctx, tenant, 100)
	fired := 0
	for _, a := range au {
		if a.Action == "alert.fired" {
			fired++
		}
	}
	if fired != 3 {
		t.Errorf("audit log has %d alert.fired entries, want 3", fired)
	}
	// changing a rule's meaning re-arms it
	thr := float32(55.5)
	if r, err := e.st.UpdateRule(ctx, tenant, "test", rule.ID, store.RulePatch{Threshold: &thr}); err != nil || r.Firing {
		t.Fatalf("editing the threshold must reset dedup state: %+v %v", r, err)
	}
}

type hookServer struct {
	*httptest.Server
	mu     sync.Mutex
	hits   int
	bodies [][]byte
	sigs   []string
	times  []time.Time
}

func newHook(t *testing.T, failFirst int, always bool) *hookServer {
	h := &hookServer{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		h.hits++
		n := h.hits
		h.bodies, h.sigs = append(h.bodies, b), append(h.sigs, r.Header.Get("X-Plume-Signature"))
		h.times = append(h.times, time.Now())
		h.mu.Unlock()
		if always || n <= failFirst {
			http.Error(w, "boom", 500)
			return
		}
		w.WriteHeader(204)
	}))
	t.Cleanup(h.Close)
	return h
}

func fireOnce(t *testing.T, e *apiEnv, eng *alerts.Engine, tenant string, site int64) store.AlertRow {
	t.Helper()
	issue := time.Date(2023, 8, 21, 0, 0, 0, 0, time.UTC)
	seedForecast(t, e.st, tenant, site, issue, 6, 0.9, 0.4)
	if n, err := eng.Evaluate(context.Background(), tenant, site, issue); err != nil || n != 1 {
		t.Fatalf("fired %d err %v", n, err)
	}
	al, _ := e.st.ListAlerts(context.Background(), tenant, site, 10)
	if len(al) != 1 {
		t.Fatalf("want 1 alert row, got %d", len(al))
	}
	return al[0]
}

func TestWebhookDeliveryRetriesWithBackoffAndLogsFailures(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	mkEng := func() *alerts.Engine {
		return &alerts.Engine{St: e.st, HTTP: alerts.NewClient(true), RetryDelay: 10 * time.Millisecond, Log: t.Logf}
	}

	t.Run("first attempt fails, retry succeeds", func(t *testing.T) {
		tenant, site, _ := alertFixture(t, e, "hook-retry", 12)
		h := newHook(t, 1, false)
		secret, err := e.st.SetWebhook(ctx, tenant, "test", h.URL, false)
		if err != nil || secret == "" {
			t.Fatal(err)
		}
		a := fireOnce(t, e, mkEng(), tenant, site)
		if a.Status != "delivered" || a.Attempts != 2 || h.hits != 2 || a.DeliveredAt == nil {
			t.Fatalf("want delivered after exactly 2 attempts, got status=%s attempts=%d hits=%d", a.Status, a.Attempts, h.hits)
		}
		// payload + signature
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(h.bodies[1])
		if h.sigs[1] != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
			t.Error("bad X-Plume-Signature")
		}
		var p alerts.Payload
		if err := json.Unmarshal(h.bodies[1], &p); err != nil {
			t.Fatal(err)
		}
		if p.Event != "alert.fired" || p.AlertID != a.ID || p.Site.ID != site || p.Prob != 0.9 || p.Condition.Threshold != 35.5 || p.Condition.LeadH != 6 || p.TenantID != tenant {
			t.Fatalf("unexpected payload: %+v", p)
		}
	})

	t.Run("permanent failure is logged, not dropped", func(t *testing.T) {
		tenant, site, _ := alertFixture(t, e, "hook-fail", 12)
		h := newHook(t, 0, true)
		_, _ = e.st.SetWebhook(ctx, tenant, "test", h.URL, false)
		a := fireOnce(t, e, mkEng(), tenant, site)
		if a.Status != "failed" || a.Attempts != 3 || h.hits != 3 || a.LastError == nil || !strings.Contains(*a.LastError, "HTTP 500") {
			t.Fatalf("want failed after 3 attempts (the cap) with the error kept, got %+v hits=%d", a, h.hits)
		}
		au, _ := e.st.ListAudit(ctx, tenant, 50)
		found := false
		for _, x := range au {
			found = found || x.Action == "alert.delivery_failed"
		}
		if !found {
			t.Error("permanent failure must be audited")
		}
	})

	t.Run("exponential backoff, capped at 3 attempts, no retry afterwards", func(t *testing.T) {
		tenant, site, _ := alertFixture(t, e, "hook-backoff", 12)
		h := newHook(t, 0, true)
		_, _ = e.st.SetWebhook(ctx, tenant, "test", h.URL, false)
		eng := &alerts.Engine{St: e.st, HTTP: alerts.NewClient(true), RetryDelay: 60 * time.Millisecond, Log: t.Logf}
		a := fireOnce(t, e, eng, tenant, site)
		if h.hits != alerts.MaxAttempts || a.Status != "failed" {
			t.Fatalf("hits=%d status=%s", h.hits, a.Status)
		}
		g1, g2 := h.times[1].Sub(h.times[0]), h.times[2].Sub(h.times[1])
		if g1 < 55*time.Millisecond || g2 < 115*time.Millisecond || g2 < g1+40*time.Millisecond {
			t.Fatalf("backoff gaps not exponential: %v then %v", g1, g2)
		}
		time.Sleep(300 * time.Millisecond) // nothing keeps retrying in the background
		if h.hits != 3 {
			t.Fatalf("permanently failed alert retried again: %d hits", h.hits)
		}
	})

	t.Run("unreachable endpoint", func(t *testing.T) {
		tenant, site, _ := alertFixture(t, e, "hook-down", 12)
		h := newHook(t, 0, false)
		url := h.URL
		h.Close()
		_, _ = e.st.SetWebhook(ctx, tenant, "test", url, false)
		if a := fireOnce(t, e, mkEng(), tenant, site); a.Status != "failed" || a.Attempts != 3 {
			t.Fatalf("want failed/3, got %s/%d", a.Status, a.Attempts)
		}
	})

	t.Run("SSRF guard refuses private addresses by default", func(t *testing.T) {
		tenant, site, _ := alertFixture(t, e, "hook-ssrf", 12)
		h := newHook(t, 0, false)
		_, _ = e.st.SetWebhook(ctx, tenant, "test", h.URL, false) // 127.0.0.1
		eng := &alerts.Engine{St: e.st, RetryDelay: 10 * time.Millisecond, Log: t.Logf}
		a := fireOnce(t, e, eng, tenant, site)
		if a.Status != "failed" || h.hits != 0 || a.LastError == nil || !strings.Contains(*a.LastError, "not a public address") {
			t.Fatalf("loopback target must be refused without any request, got %+v hits=%d", a, h.hits)
		}
	})
}

// Any table carrying tenant_id must have RLS enabled AND forced with a policy; this catches a future migration that forgets.
func TestEveryTenantTableHasForcedRLS(t *testing.T) {
	cfg, _ := scratch(t)
	ctx := context.Background()
	c, err := pgx.Connect(ctx, cfg.DSN("admin"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	rows, err := c.Query(ctx, `SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity, (SELECT count(*) FROM pg_policy p WHERE p.polrelid=c.oid)
		FROM pg_class c JOIN pg_attribute a ON a.attrelid=c.oid AND a.attname='tenant_id' AND NOT a.attisdropped
		WHERE c.relkind='r' AND c.relnamespace='public'::regnamespace`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var name string
		var on, forced bool
		var pol int
		_ = rows.Scan(&name, &on, &forced, &pol)
		n++
		if !on || !forced || pol == 0 {
			t.Errorf("table %s has tenant_id but RLS enabled=%v forced=%v policies=%d", name, on, forced, pol)
		}
	}
	if n < 10 {
		t.Errorf("expected at least 10 tenant tables, found %d", n)
	}
}

// Editing a rule re-arms it AND makes the current forecast eligible again, so the new definition takes effect immediately.
func TestEditingRuleRejudgesCurrentForecast(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	tenant, site, rule := alertFixture(t, e, "edit", 12)
	eng := &alerts.Engine{St: e.st, Log: t.Logf}
	issue := time.Date(2023, 8, 20, 0, 0, 0, 0, time.UTC)
	seedForecast(t, e.st, tenant, site, issue, 6, 0.6, 0.2)
	if n, _ := eng.Evaluate(ctx, tenant, site, issue); n != 1 {
		t.Fatalf("first evaluation should fire, got %d", n)
	}
	on := true
	if _, err := e.st.UpdateRule(ctx, tenant, "test", rule.ID, store.RulePatch{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	if n, _ := eng.Evaluate(ctx, tenant, site, issue); n != 1 {
		t.Fatalf("after an edit the same forecast must be judged again, got %d", n)
	}
}

func TestRedeliverFailedWebhook(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	tenant, site, _ := alertFixture(t, e, "redeliver", 12)
	dead := newHook(t, 0, false)
	deadURL := dead.URL
	dead.Close()
	if _, err := e.st.SetWebhook(ctx, tenant, "test", deadURL, false); err != nil {
		t.Fatal(err)
	}
	eng := &alerts.Engine{St: e.st, HTTP: alerts.NewClient(true), RetryDelay: 10 * time.Millisecond, Log: t.Logf}
	a := fireOnce(t, e, eng, tenant, site)
	if a.Status != "failed" {
		t.Fatalf("setup: want failed, got %s", a.Status)
	}
	// 1) the SSRF guard applies to redelivery too: default client refuses loopback, alert stays failed, outcome is audited
	guarded := &alerts.Engine{St: e.st, RetryDelay: 10 * time.Millisecond, Log: t.Logf}
	live := newHook(t, 0, false)
	_, _ = e.st.SetWebhook(ctx, tenant, "test", live.URL, false)
	if st, err := guarded.Redeliver(ctx, tenant, a.ID, "cli"); err != nil || st != "failed" || live.hits != 0 {
		t.Fatalf("guarded redelivery must refuse a private target (status %s err %v hits %d)", st, err, live.hits)
	}
	// 2) endpoint fixed: redelivery succeeds with the ORIGINAL payload and a valid signature
	st, err := eng.Redeliver(ctx, tenant, a.ID, "cli")
	if err != nil || st != "delivered" || live.hits != 1 {
		t.Fatalf("redelivery: status %s err %v hits %d", st, err, live.hits)
	}
	var p alerts.Payload
	_ = json.Unmarshal(live.bodies[0], &p)
	if p.AlertID != a.ID || p.Prob != 0.9 || string(live.bodies[0]) != strings.TrimSpace(string(a.Payload)) {
		t.Fatalf("redelivered payload differs from the stored one: %s", live.bodies[0])
	}
	got, _ := e.st.ListAlerts(ctx, tenant, site, 5)
	if got[0].Status != "delivered" || got[0].Attempts != 3+3+1 || got[0].DeliveredAt == nil {
		t.Fatalf("alert row after redelivery: %+v", got[0])
	}
	// 3) audit trail: request + each outcome, attributed to the actor
	actions := map[string]int{}
	au, _ := e.st.ListAudit(ctx, tenant, 100)
	for _, x := range au {
		if strings.HasPrefix(x.Action, "alert.redeliver") {
			actions[x.Action]++
			if x.Actor != "cli" {
				t.Errorf("redelivery audit actor = %s", x.Actor)
			}
		}
	}
	if actions["alert.redelivery_requested"] != 2 || actions["alert.redelivery_failed"] != 1 || actions["alert.redelivery_delivered"] != 1 {
		t.Fatalf("audit actions: %v", actions)
	}
	// 4) delivered alerts, and unknown/foreign ones, are refused
	if _, err := eng.Redeliver(ctx, tenant, a.ID, "cli"); err == nil {
		t.Fatal("an already delivered alert must not be redelivered")
	}
	if _, err := eng.Redeliver(ctx, tenantID(t, e.cfg, "someone-else"), a.ID, "cli"); err != store.ErrNotFound {
		t.Fatalf("another tenant's alert must look like it does not exist, got %v", err)
	}
}
