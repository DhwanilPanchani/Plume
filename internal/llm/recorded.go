package llm

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"plume/internal/store"
)

// Recorded serves ONE fixed, pre-recorded briefing to selected tenants (by name; the public "demo" tenant by default) and
// never calls a model, never touches the spend guard and never writes llm_calls for them. Other tenants are unaffected:
// the handler only consults it first, and anything it does not claim goes down the normal live, spend-guarded path.
//
// The recorded layout is the arrangement the live model produced for "Which sites are worst in the next 6 hours?" (the
// 05-live-briefing capture): a ranked list at +6 h, the map focused on one site, and that site's fan chart. Like every layout
// it carries IDs and lead hours only; all numbers on screen are still read live from the API by ID. Its one site is named by
// its stable AirNow id (site primary keys differ per database) and resolved per tenant.
type Recorded struct {
	St      *store.Store
	Tenants map[string]bool // tenant NAMES served the recorded briefing
	Log     func(string, ...any)

	mu    sync.Mutex
	cache map[string]bool // tenant id -> claimed (a tenant's name does not change underneath a running server)
}

const (
	RecordedRequest = "Which sites are worst in the next 6 hours?"
	// Hillsboro - Hare Field (Oregon): the site the captured briefing focused on.
	recordedSource, recordedExternalID = "airnow", "410670004"
)

// ParseRecordedTenants reads PLUME_RECORDED_BRIEFING_TENANTS: comma-separated tenant names; "none" or "-" disables it.
func ParseRecordedTenants(v string) map[string]bool {
	out := map[string]bool{}
	for _, n := range strings.Split(v, ",") {
		if n = strings.TrimSpace(n); n != "" && n != "none" && n != "-" {
			out[n] = true
		}
	}
	return out
}

// Applies reports whether this tenant gets the recorded briefing. An error means "unknown": callers must NOT fall through
// to the live model on error.
func (r *Recorded) Applies(ctx context.Context, tenant string) (bool, error) {
	if r == nil || len(r.Tenants) == 0 {
		return false, nil
	}
	r.mu.Lock()
	hit, ok := r.cache[tenant]
	r.mu.Unlock()
	if ok {
		return hit, nil
	}
	name, err := r.St.TenantName(ctx, tenant)
	if err != nil {
		return false, err
	}
	r.mu.Lock()
	if r.cache == nil {
		r.cache = map[string]bool{}
	}
	r.cache[tenant] = r.Tenants[name]
	r.mu.Unlock()
	return r.Tenants[name], nil
}

// Usage is what /v1/briefing/status reports for a recorded tenant: always available, nothing to exhaust.
func (r *Recorded) Usage() Usage { return Usage{Enabled: true, Configured: true, Recorded: true} }

// Result returns the recorded layout, validated by the same Validate every live layout passes through. If the tenant has no
// such site, the site-specific components are dropped and the ranked list alone is returned.
func (r *Recorded) Result(ctx context.Context, tenant string) (Result, error) {
	sites, err := r.St.ListSites(ctx, tenant, false)
	if err != nil {
		return Result{}, err
	}
	known := Known{Sites: map[int64]bool{}, Alerts: map[int64]bool{}}
	var focus int64
	for _, s := range sites {
		known.Sites[s.ID] = true
		if s.Source == recordedSource && s.ExternalID == recordedExternalID {
			focus = s.ID
		}
	}
	comps := []map[string]any{{"type": "ranked-site-list", "lead_h": 6}}
	if focus != 0 {
		comps = append(comps, map[string]any{"type": "map-focus", "site_id": focus, "lead_h": 6}, map[string]any{"type": "fan-chart", "site_id": focus})
	}
	raw, _ := json.Marshal(map[string]any{"components": comps})
	layout, err := Validate(string(raw), known)
	if err != nil {
		if r.Log != nil {
			r.Log("recorded briefing failed validation: %v", err)
		}
		return Result{Status: StatusInvalid, Reason: "The recorded briefing does not fit this tenant's sites; the default dashboard is shown.", Recorded: true}, nil
	}
	return Result{Status: StatusOK, Layout: &layout, Recorded: true, Reason: "Pre-recorded example: " + RecordedRequest}, nil
}
