// Package api is the tenant-facing REST surface. Authentication: "Authorization: Bearer plk_..." (one key = one actor, hashed at
// rest). The key resolves to a tenant, and EVERY data access then runs through store.WithTenant, so Postgres RLS (not handler
// code) is what keeps tenants apart. Forecasts are read from the `forecasts` table; they are produced by `bin/forecast run`.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"plume/internal/llm"
	"plume/internal/store"
)

type Server struct {
	St         *store.Store
	Thresholds []float32    // PM2.5 thresholds rules may use; must match what the forecaster emits (default 35.5, 55.5)
	AssetsDir  string       // baked demo raster/wind assets; empty => raster endpoints answer 503
	Briefing   *llm.Service // nil => /v1/briefing answers "not_configured"
	Log        func(string, ...any)
	Recorded   *llm.Recorded // nil => every tenant uses the live briefing path
	CORSOrigin string        // PLUME_CORS_ORIGIN: "*" (default when empty) or comma-separated exact origins
}

var leads = map[int]bool{1: true, 3: true, 6: true, 12: true}

type ctxKey struct{}

func (s *Server) Handler() http.Handler {
	if len(s.Thresholds) == 0 {
		s.Thresholds = []float32{35.5, 55.5}
	}
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	a := func(h func(http.ResponseWriter, *http.Request, store.Principal)) http.HandlerFunc { return s.auth(h) }
	m.HandleFunc("GET /v1/sites", a(s.listSites))
	m.HandleFunc("POST /v1/sites", a(s.createSite))
	m.HandleFunc("GET /v1/sites/{id}", a(s.getSite))
	m.HandleFunc("PUT /v1/sites/{id}", a(s.updateSite))
	m.HandleFunc("DELETE /v1/sites/{id}", a(s.deleteSite))
	m.HandleFunc("GET /v1/sites/{id}/forecast", a(s.siteForecast))
	m.HandleFunc("GET /v1/forecasts", a(s.recentForecasts))
	m.HandleFunc("GET /v1/forecasts/latest", a(s.latestForecasts))
	m.HandleFunc("GET /v1/sites/{id}/observations", a(s.siteObservations))
	m.HandleFunc("GET /v1/alert-rules", a(s.listRules))
	m.HandleFunc("POST /v1/alert-rules", a(s.createRule))
	m.HandleFunc("PUT /v1/alert-rules/{id}", a(s.updateRule))
	m.HandleFunc("DELETE /v1/alert-rules/{id}", a(s.deleteRule))
	m.HandleFunc("GET /v1/alerts", a(s.listAlerts))
	m.HandleFunc("GET /v1/webhook", a(s.getWebhook))
	m.HandleFunc("PUT /v1/webhook", a(s.setWebhook))
	m.HandleFunc("DELETE /v1/webhook", a(s.deleteWebhook))
	m.HandleFunc("GET /v1/audit", a(s.listAudit))
	m.HandleFunc("GET /v1/raster/smoke/times", a(s.rasterTimes))
	m.HandleFunc("GET /v1/raster/smoke/{time}", a(s.rasterSmoke))
	m.HandleFunc("GET /v1/raster/wind/{time}", a(s.rasterWind))
	m.HandleFunc("POST /v1/briefing", a(s.briefing))
	m.HandleFunc("GET /v1/briefing/status", a(s.briefingStatus))
	m.HandleFunc("GET /v1/llm-calls", a(s.listLLMCalls))
	if s.CORSOrigin == "" {
		s.CORSOrigin = "*"
	}
	return withCORS(m, s.CORSOrigin)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, format string, a ...any) {
	writeJSON(w, code, map[string]string{"error": fmt.Sprintf(format, a...)})
}

// storeErr maps store errors to HTTP. Anything unexpected is a 500 with a generic message (details go to the log).
func (s *Server) storeErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		fail(w, 404, "not found")
	case errors.Is(err, store.ErrConflict):
		fail(w, 409, "already exists")
	default:
		if s.Log != nil {
			s.Log("%s %s: %v", r.Method, r.URL.Path, err)
		}
		fail(w, 500, "internal error")
	}
}

func (s *Server) auth(h func(http.ResponseWriter, *http.Request, store.Principal)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || tok == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="plume"`)
			fail(w, 401, "missing API key (Authorization: Bearer <key>)")
			return
		}
		p, err := s.St.Authenticate(r.Context(), tok)
		if errors.Is(err, store.ErrNotFound) {
			fail(w, 401, "invalid or revoked API key")
			return
		}
		if err != nil {
			s.storeErr(w, r, err)
			return
		}
		h(w, r, p)
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		fail(w, 400, "invalid JSON body: %v", err)
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, 400, "invalid id")
		return 0, false
	}
	return id, true
}

func limitParam(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n < 1 {
		return 50
	}
	return min(n, 500)
}

func siteParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	v := r.URL.Query().Get("site_id")
	if v == "" {
		return 0, true
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		fail(w, 400, "invalid site_id")
		return 0, false
	}
	return id, true
}

// ---------- sites ----------

type siteIn struct {
	Name       *string  `json:"name"`
	Source     *string  `json:"source"`
	ExternalID *string  `json:"external_id"`
	Lat        *float64 `json:"lat"`
	Lon        *float64 `json:"lon"`
	Active     *bool    `json:"active"`
}

func checkLatLon(lat, lon *float64) string {
	if lat != nil && (*lat < -90 || *lat > 90) {
		return "lat must be within [-90, 90]"
	}
	if lon != nil && (*lon < -180 || *lon > 180) {
		return "lon must be within [-180, 180]"
	}
	return ""
}

func (s *Server) listSites(w http.ResponseWriter, r *http.Request, p store.Principal) {
	out, err := s.St.ListSites(r.Context(), p.TenantID, r.URL.Query().Get("include_inactive") == "true")
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"sites": nonNil(out)})
}

func (s *Server) createSite(w http.ResponseWriter, r *http.Request, p store.Principal) {
	var in siteIn
	if !decode(w, r, &in) {
		return
	}
	if in.Name == nil || strings.TrimSpace(*in.Name) == "" || len(*in.Name) > 200 || in.Lat == nil || in.Lon == nil || in.Source == nil || in.ExternalID == nil || strings.TrimSpace(*in.ExternalID) == "" {
		fail(w, 400, "name, lat, lon, source and external_id are required")
		return
	}
	if *in.Source != "airnow" && *in.Source != "openaq" {
		fail(w, 400, `source must be "airnow" or "openaq"`)
		return
	}
	if m := checkLatLon(in.Lat, in.Lon); m != "" {
		fail(w, 400, "%s", m)
		return
	}
	x, err := s.St.CreateSite(r.Context(), p.TenantID, p.Actor(), store.Site{Name: strings.TrimSpace(*in.Name), Lat: *in.Lat, Lon: *in.Lon, Source: *in.Source, ExternalID: strings.TrimSpace(*in.ExternalID)})
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, 201, map[string]any{"site": x, "note": "forecasts for a new site start once observations and HRRR features have been ingested for it (bin/ingest backfill --site ID) and `bin/forecast run` has run"})
}

func (s *Server) getSite(w http.ResponseWriter, r *http.Request, p store.Principal) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	x, err := s.St.GetAPISite(r.Context(), p.TenantID, id)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, 200, x)
}

func (s *Server) updateSite(w http.ResponseWriter, r *http.Request, p store.Principal) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in siteIn
	if !decode(w, r, &in) {
		return
	}
	if in.Source != nil || in.ExternalID != nil {
		fail(w, 400, "source and external_id are immutable; create a new site instead")
		return
	}
	if in.Name != nil && (strings.TrimSpace(*in.Name) == "" || len(*in.Name) > 200) {
		fail(w, 400, "invalid name")
		return
	}
	if m := checkLatLon(in.Lat, in.Lon); m != "" {
		fail(w, 400, "%s", m)
		return
	}
	x, err := s.St.UpdateSite(r.Context(), p.TenantID, p.Actor(), id, store.SitePatch{Name: in.Name, Lat: in.Lat, Lon: in.Lon, Active: in.Active})
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, 200, x)
}

func (s *Server) deleteSite(w http.ResponseWriter, r *http.Request, p store.Principal) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.St.DeactivateSite(r.Context(), p.TenantID, p.Actor(), id); err != nil {
		s.storeErr(w, r, err)
		return
	}
	w.WriteHeader(204)
}

// ---------- forecasts ----------

type fcLead struct {
	LeadH      int                `json:"lead_h"`
	ValidTime  time.Time          `json:"valid_time"`
	Quantiles  map[string]float64 `json:"quantiles"`
	Interval80 [2]float64         `json:"interval80"`
	Exceedance map[string]float64 `json:"exceedance"`
	Raw        map[string]float64 `json:"exceedance_uncalibrated"`
}

func leadView(f store.StoredForecast) fcLead {
	q := map[string]float64{}
	for i, l := range f.Levels {
		q["q"+strconv.FormatFloat(float64(l), 'f', -1, 32)] = float64(int64(float64(f.Q[i])*100+0.5)) / 100
	}
	return fcLead{LeadH: f.LeadH, ValidTime: f.ValidTS, Quantiles: q, Interval80: [2]float64{q["q0.1"], q["q0.9"]}, Exceedance: f.Exceed, Raw: f.ExceedRaw}
}

func (s *Server) siteForecast(w http.ResponseWriter, r *http.Request, p store.Principal) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, err := s.St.GetAPISite(r.Context(), p.TenantID, id); err != nil {
		s.storeErr(w, r, err)
		return
	}
	fs, err := s.St.LatestForecast(r.Context(), p.TenantID, id)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	if len(fs) == 0 {
		fail(w, 404, "no forecast has been issued for this site yet")
		return
	}
	out := map[string]any{"site_id": id, "issue_time": fs[0].IssueTS, "model_version": fs[0].ModelVersion, "last_observed_pm25": fs[0].ObsLast,
		"age_hours": float64(int((time.Since(fs[0].IssueTS).Hours())*10)) / 10, "note": "latest stored forecast; intervals are conformal-calibrated; exceedance = P(PM2.5 > threshold ug/m3)"}
	ls := make([]fcLead, len(fs))
	for i, f := range fs {
		ls[i] = leadView(f)
	}
	out["forecasts"] = ls
	writeJSON(w, 200, out)
}

// latestForecasts is the dashboard's one-call view: every active site's newest forecast, all leads.
func (s *Server) latestForecasts(w http.ResponseWriter, r *http.Request, p store.Principal) {
	fs, err := s.St.LatestForecasts(r.Context(), p.TenantID)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	type site struct {
		SiteID    int64     `json:"site_id"`
		IssueTime time.Time `json:"issue_time"`
		Model     string    `json:"model_version"`
		ObsLast   *float32  `json:"last_observed_pm25,omitempty"`
		Forecasts []fcLead  `json:"forecasts"`
	}
	var out []site
	for _, f := range fs {
		if n := len(out); n == 0 || out[n-1].SiteID != f.SiteID {
			out = append(out, site{SiteID: f.SiteID, IssueTime: f.IssueTS, Model: f.ModelVersion, ObsLast: f.ObsLast})
		}
		out[len(out)-1].Forecasts = append(out[len(out)-1].Forecasts, leadView(f))
	}
	writeJSON(w, 200, map[string]any{"sites": nonNil(out), "units": "ug/m3 PM2.5", "note": "newest stored live forecast per active site"})
}

// siteObservations returns hourly PM2.5 for the `hours` (default 48, max 720) ending at `until` (RFC3339, default now).
func (s *Server) siteObservations(w http.ResponseWriter, r *http.Request, p store.Principal) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	until := time.Now().UTC()
	if v := r.URL.Query().Get("until"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			fail(w, 400, "until must be RFC3339")
			return
		}
		until = t.UTC()
	}
	hours := 48
	if v := r.URL.Query().Get("hours"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 720 {
			fail(w, 400, "hours must be in [1, 720]")
			return
		}
		hours = n
	}
	if _, err := s.St.GetAPISite(r.Context(), p.TenantID, id); err != nil { // 404 for other tenants' sites
		s.storeErr(w, r, err)
		return
	}
	pts, err := s.St.ObsSeries(r.Context(), p.TenantID, id, until.Add(-time.Duration(hours)*time.Hour), until)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"site_id": id, "units": "ug/m3 PM2.5, hourly", "observations": nonNil(pts)})
}

func (s *Server) recentForecasts(w http.ResponseWriter, r *http.Request, p store.Principal) {
	site, ok := siteParam(w, r)
	if !ok {
		return
	}
	fs, err := s.St.RecentForecasts(r.Context(), p.TenantID, site, limitParam(r))
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	type row struct {
		SiteID    int64     `json:"site_id"`
		IssueTime time.Time `json:"issue_time"`
		Model     string    `json:"model_version"`
		fcLead
	}
	out := make([]row, len(fs))
	for i, f := range fs {
		out[i] = row{f.SiteID, f.IssueTS, f.ModelVersion, leadView(f)}
	}
	writeJSON(w, 200, map[string]any{"forecasts": out})
}

// ---------- alert rules ----------

type ruleIn struct {
	SiteID     *int64   `json:"site_id"`
	Name       *string  `json:"name"`
	Threshold  *float32 `json:"threshold"`
	LeadH      *int     `json:"lead_h"`
	MinProb    *float32 `json:"min_probability"`
	RearmHours *int     `json:"rearm_hours"`
	Enabled    *bool    `json:"enabled"`
}

func (s *Server) validRule(in ruleIn) string {
	if in.Threshold != nil {
		ok := false
		for _, t := range s.Thresholds {
			ok = ok || t == *in.Threshold
		}
		if !ok {
			return fmt.Sprintf("threshold must be one of %v (the thresholds the forecaster emits probabilities for)", s.Thresholds)
		}
	}
	if in.LeadH != nil && !leads[*in.LeadH] {
		return "lead_h must be one of 1, 3, 6, 12"
	}
	if in.MinProb != nil && (*in.MinProb <= 0 || *in.MinProb > 1) {
		return "min_probability must be in (0, 1]"
	}
	if in.RearmHours != nil && (*in.RearmHours < 1 || *in.RearmHours > 24*30) {
		return "rearm_hours must be in [1, 720]"
	}
	if in.Name != nil && (strings.TrimSpace(*in.Name) == "" || len(*in.Name) > 200) {
		return "invalid name"
	}
	return ""
}

func (s *Server) listRules(w http.ResponseWriter, r *http.Request, p store.Principal) {
	site, ok := siteParam(w, r)
	if !ok {
		return
	}
	out, err := s.St.ListRules(r.Context(), p.TenantID, site)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"rules": nonNil(out)})
}

func (s *Server) createRule(w http.ResponseWriter, r *http.Request, p store.Principal) {
	var in ruleIn
	if !decode(w, r, &in) {
		return
	}
	if in.SiteID == nil || in.Name == nil || in.Threshold == nil || in.LeadH == nil || in.MinProb == nil {
		fail(w, 400, "site_id, name, threshold, lead_h and min_probability are required")
		return
	}
	if m := s.validRule(in); m != "" {
		fail(w, 400, "%s", m)
		return
	}
	rule := store.Rule{SiteID: *in.SiteID, Name: strings.TrimSpace(*in.Name), Threshold: *in.Threshold, LeadH: *in.LeadH, MinProb: *in.MinProb, RearmHours: 12, Enabled: true}
	if in.RearmHours != nil {
		rule.RearmHours = *in.RearmHours
	}
	if in.Enabled != nil {
		rule.Enabled = *in.Enabled
	}
	x, err := s.St.CreateRule(r.Context(), p.TenantID, p.Actor(), rule)
	if errors.Is(err, store.ErrNotFound) {
		fail(w, 400, "site_id %d does not exist", rule.SiteID)
		return
	}
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, 201, x)
}

func (s *Server) updateRule(w http.ResponseWriter, r *http.Request, p store.Principal) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in ruleIn
	if !decode(w, r, &in) {
		return
	}
	if in.SiteID != nil {
		fail(w, 400, "site_id is immutable; create a new rule instead")
		return
	}
	if m := s.validRule(in); m != "" {
		fail(w, 400, "%s", m)
		return
	}
	x, err := s.St.UpdateRule(r.Context(), p.TenantID, p.Actor(), id, store.RulePatch{Name: in.Name, Threshold: in.Threshold, LeadH: in.LeadH, MinProb: in.MinProb, RearmHours: in.RearmHours, Enabled: in.Enabled})
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, 200, x)
}

func (s *Server) deleteRule(w http.ResponseWriter, r *http.Request, p store.Principal) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.St.DeleteRule(r.Context(), p.TenantID, p.Actor(), id); err != nil {
		s.storeErr(w, r, err)
		return
	}
	w.WriteHeader(204)
}

// ---------- alerts, audit, webhook ----------

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request, p store.Principal) {
	site, ok := siteParam(w, r)
	if !ok {
		return
	}
	out, err := s.St.ListAlerts(r.Context(), p.TenantID, site, limitParam(r))
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"alerts": nonNil(out)})
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request, p store.Principal) {
	out, err := s.St.ListAudit(r.Context(), p.TenantID, limitParam(r))
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"audit": nonNil(out)})
}

func (s *Server) getWebhook(w http.ResponseWriter, r *http.Request, p store.Principal) {
	h, err := s.St.GetWebhook(r.Context(), p.TenantID)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, 200, h) // the signing secret is never returned again after creation
}

func (s *Server) setWebhook(w http.ResponseWriter, r *http.Request, p store.Principal) {
	var in struct {
		URL          string `json:"url"`
		RotateSecret bool   `json:"rotate_secret"`
	}
	if !decode(w, r, &in) {
		return
	}
	u, err := url.Parse(in.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || len(in.URL) > 2000 {
		fail(w, 400, "url must be an absolute http(s) URL without credentials")
		return
	}
	secret, err := s.St.SetWebhook(r.Context(), p.TenantID, p.Actor(), in.URL, in.RotateSecret)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	out := map[string]any{"url": in.URL}
	if secret != "" {
		out["signing_secret"] = secret
		out["note"] = "shown once: deliveries carry X-Plume-Signature: sha256=HMAC_SHA256(secret, body)"
	}
	writeJSON(w, 200, out)
}

func (s *Server) deleteWebhook(w http.ResponseWriter, r *http.Request, p store.Principal) {
	if err := s.St.DeleteWebhook(r.Context(), p.TenantID, p.Actor()); err != nil {
		s.storeErr(w, r, err)
		return
	}
	w.WriteHeader(204)
}

// nonNil makes empty lists encode as [] rather than null.
func nonNil[T any](x []T) []T {
	if x == nil {
		return []T{}
	}
	return x
}
