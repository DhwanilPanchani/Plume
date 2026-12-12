// Package forecast turns stored features + observations into calibrated quantile forecasts (via the Python model server),
// persists them (RLS-scoped) and scores backtests.
package forecast

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"time"

	"plume/internal/model"
	"plume/internal/store"
)

type Service struct {
	St     *store.Store
	M      *model.Server
	Tenant string
	Log    func(string, ...any)
	// After, if set, is called once per live forecast issued (not for backtests) with the HRRR cycle the forecast is anchored
	// on; the alert engine hangs here. Its failure never fails the forecast.
	After func(ctx context.Context, site int64, issue time.Time) error
}

// pyRow mirrors one element of the model server's predict response.
type pyRow struct {
	SiteID    int64                `json:"site_id"`
	RunTS     string               `json:"run_ts"`
	LeadH     int                  `json:"lead_h"`
	ValidTS   string               `json:"valid_ts"`
	ObsLast6  float64              `json:"obs_last6"`
	Q         []float64            `json:"q"`
	QRaw      []float64            `json:"q_raw"`
	Exceed    map[string]float64   `json:"exceed"`
	ExceedRaw map[string]float64   `json:"exceed_raw"`
	Baselines map[string][]float64 `json:"baselines,omitempty"`
	Y         *float64             `json:"y,omitempty"`
}

type predictResp struct {
	Status  string    `json:"status"`
	Detail  string    `json:"detail"`
	Version string    `json:"model_version"`
	Levels  []float64 `json:"levels"`
	Rows    []pyRow   `json:"rows"`
	Skipped int       `json:"skipped"`
}

// predict loads features for (sites, runs) and obs context from Postgres and asks the model for forecasts.
func (s *Service) predict(ctx context.Context, sites []int64, from, to time.Time, withTarget, baselines bool) (*predictResp, error) {
	feats, err := s.St.FeaturesFor(ctx, s.Tenant, sites, from, to)
	if err != nil {
		return nil, err
	}
	if len(feats) == 0 {
		return &predictResp{Status: "ok"}, nil
	}
	// obs features need stamps from run-24h up to run-1h; with a target also up to run+12h(+1)
	end := to
	if withTarget {
		end = to.Add(14 * time.Hour)
	}
	obs, err := s.St.ObsFor(ctx, s.Tenant, sites, from.Add(-26*time.Hour), end)
	if err != nil {
		return nil, err
	}
	var resp predictResp
	req := map[string]any{"op": "predict", "features": feats, "obs": obs, "with_target": withTarget, "baselines": baselines}
	if err := s.M.Call(req, &resp); err != nil {
		return nil, err
	}
	if resp.Status != "ok" {
		return nil, fmt.Errorf("model error: %s", resp.Detail)
	}
	return &resp, nil
}

func toF32(v []float64) []float32 {
	o := make([]float32, len(v))
	for i, x := range v {
		o[i] = float32(x)
	}
	return o
}

func (s *Service) persist(ctx context.Context, r *predictResp, backtestID *int64) error {
	fs := make([]store.Forecast, 0, len(r.Rows))
	for _, x := range r.Rows {
		it, _ := time.Parse(time.RFC3339, x.RunTS)
		vt, _ := time.Parse(time.RFC3339, x.ValidTS)
		ol := x.ObsLast6
		fs = append(fs, store.Forecast{SiteID: x.SiteID, IssueTS: it.UTC(), ValidTS: vt.UTC(), LeadH: x.LeadH, ModelVersion: r.Version, BacktestRunID: backtestID,
			Levels: toF32(r.Levels), Q: toF32(x.Q), QRaw: toF32(x.QRaw), Exceed: x.Exceed, ExceedRaw: x.ExceedRaw, ObsLast: &ol})
	}
	for i := 0; i < len(fs); i += 2000 {
		j := min(i+2000, len(fs))
		if err := s.St.InsertForecasts(ctx, s.Tenant, fs[i:j]); err != nil {
			return err
		}
	}
	return nil
}

// ---------- live forecast API ----------

type LeadForecast struct {
	LeadH      int                `json:"lead_h"`
	ValidTime  string             `json:"valid_time"`
	Quantiles  map[string]float64 `json:"quantiles"`  // calibrated, ug/m3
	Interval80 [2]float64         `json:"interval80"` // calibrated [q10, q90]
	Exceedance map[string]float64 `json:"exceedance"` // P(PM2.5 > threshold), calibrated
	Raw        *Raw               `json:"uncalibrated,omitempty"`
}
type Raw struct {
	Interval80 [2]float64         `json:"interval80"`
	Exceedance map[string]float64 `json:"exceedance"`
}

type Response struct {
	SiteID        int64          `json:"site_id"`
	RequestedTime string         `json:"requested_issue_time"`
	RunTime       string         `json:"run_time_used"`
	ModelVersion  string         `json:"model_version"`
	ObsLast       float64        `json:"last_observed_pm25"`
	Forecasts     []LeadForecast `json:"forecasts"`
	Note          string         `json:"note"`
}

func qmap(levels, q []float64) map[string]float64 {
	m := map[string]float64{}
	for i, l := range levels {
		m["q"+strconv.FormatFloat(l, 'f', -1, 64)] = round(q[i])
	}
	return m
}
func round(x float64) float64 { return float64(int64(x*100+0.5)) / 100 }

func idx(levels []float64, v float64) int {
	for i, l := range levels {
		if l == v {
			return i
		}
	}
	return -1
}

// Forecast issues a forecast for one site. The issue time snaps down to the most recent HRRR cycle (00/06/12/18Z) that has
// stored features for the site; all leads of that cycle are returned. The result is persisted to `forecasts`.
func (s *Service) Forecast(ctx context.Context, site int64, issue time.Time) (*Response, error) {
	run, err := s.St.LatestRunFor(ctx, s.Tenant, site, issue.UTC())
	if err != nil || run.IsZero() || run.Year() < 2000 {
		return nil, fmt.Errorf("no stored HRRR features for site %d at or before %s", site, issue.UTC().Format(time.RFC3339))
	}
	if issue.Sub(run) > 24*time.Hour {
		return nil, fmt.Errorf("latest stored features for site %d are from %s, more than 24h before the requested time", site, run.Format(time.RFC3339))
	}
	r, err := s.predict(ctx, []int64{site}, run, run.Add(time.Second), false, false)
	if err != nil {
		return nil, err
	}
	if len(r.Rows) == 0 {
		return nil, fmt.Errorf("cannot forecast site %d for run %s: no observation in the 6h before the run, or missing HRRR smoke features", site, run.Format(time.RFC3339))
	}
	sort.Slice(r.Rows, func(i, j int) bool { return r.Rows[i].LeadH < r.Rows[j].LeadH })
	out := &Response{SiteID: site, RequestedTime: issue.UTC().Format(time.RFC3339), RunTime: run.Format(time.RFC3339), ModelVersion: r.Version, ObsLast: r.Rows[0].ObsLast6,
		Note: "intervals are conformal-calibrated; 'uncalibrated' shows the raw model; issue time snapped to the HRRR cycle used"}
	i10, i90 := idx(r.Levels, 0.1), idx(r.Levels, 0.9)
	for _, x := range r.Rows {
		out.Forecasts = append(out.Forecasts, LeadForecast{LeadH: x.LeadH, ValidTime: x.ValidTS, Quantiles: qmap(r.Levels, x.Q), Exceedance: x.Exceed,
			Interval80: [2]float64{round(x.Q[i10]), round(x.Q[i90])}, Raw: &Raw{Interval80: [2]float64{round(x.QRaw[i10]), round(x.QRaw[i90])}, Exceedance: x.ExceedRaw}})
	}
	if err := s.persist(ctx, r, nil); err != nil {
		return nil, err
	}
	if s.After != nil {
		if err := s.After(ctx, site, run); err != nil && s.Log != nil {
			s.Log("WARN post-forecast hook failed for site %d: %v", site, err)
		}
	}
	return out, nil
}

// ---------- backtest ----------

type BacktestOpts struct {
	Name       string
	Start, End time.Time // issue-time window [Start, End) on the 6h grid
	SiteIDs    []int64   // nil = all active sites with features
	Reps       int
}

// Backtest replays the window through the production path (Postgres features/obs -> Python model -> forecasts table), then
// scores every stored forecast against the observation at its valid time and stores metrics in backtest_runs.
func (s *Service) Backtest(ctx context.Context, o BacktestOpts) (int64, json.RawMessage, error) {
	params, _ := json.Marshal(map[string]any{"sites": len(o.SiteIDs), "reps": o.Reps})
	id, err := s.St.CreateBacktest(ctx, s.Tenant, o.Name, s.M.Version, o.Start, o.End, params)
	if err != nil {
		return 0, nil, err
	}
	fail := func(err error) (int64, json.RawMessage, error) {
		_ = s.St.FinishBacktest(ctx, s.Tenant, id, "failed", nil, err.Error())
		return id, nil, err
	}
	var all []pyRow
	var levels []float64
	for d := time.Date(o.Start.Year(), o.Start.Month(), o.Start.Day(), 0, 0, 0, 0, time.UTC); d.Before(o.End); d = d.AddDate(0, 0, 1) {
		from, to := d, d.Add(24*time.Hour)
		if from.Before(o.Start) {
			from = o.Start
		}
		if to.After(o.End) {
			to = o.End
		}
		r, err := s.predict(ctx, o.SiteIDs, from, to, true, true)
		if err != nil {
			return fail(err)
		}
		if len(r.Rows) == 0 {
			continue
		}
		levels = r.Levels
		if err := s.persist(ctx, r, &id); err != nil {
			return fail(err)
		}
		all = append(all, r.Rows...)
		s.Log("backtest %d: %s -> %d forecasts (%d inputs skipped)", id, d.Format("2006-01-02"), len(r.Rows), r.Skipped)
	}
	_ = levels
	if len(all) == 0 {
		return fail(fmt.Errorf("no forecasts produced in window"))
	}
	var sc struct {
		Status  string          `json:"status"`
		Detail  string          `json:"detail"`
		Metrics json.RawMessage `json:"metrics"`
	}
	req := map[string]any{"op": "score", "rows": all, "reps": o.Reps}
	if err := s.M.Call(req, &sc); err != nil {
		return fail(err)
	}
	if sc.Status != "ok" {
		return fail(fmt.Errorf("scoring: %s", sc.Detail))
	}
	if err := s.St.FinishBacktest(ctx, s.Tenant, id, "ok", sc.Metrics, ""); err != nil {
		return id, nil, err
	}
	return id, sc.Metrics, nil
}
