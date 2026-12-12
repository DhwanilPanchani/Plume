// Package llm implements the A2UI briefing: a language model that ONLY selects and arranges registered UI components by ID.
//
// Contract (enforced here, in Go, before anything reaches a browser):
//   - the model sees the user's request plus a catalog of components and a numbers-free summary of the tenant's sites/alerts;
//   - it must answer with one JSON object {"components":[...]} whose components are parameterised by integer IDs and lead hours only;
//   - Validate rejects anything else: unknown component types or fields, strings other than the component type, non-integers,
//     lead hours the model does not predict, IDs that do not exist for this tenant, too many components, oversized output.
//
// The model never supplies a value. Components fetch their own data from the API by ID, so a hallucinated number cannot be rendered.
package llm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Leads are the only forecast horizons the model predicts (hours).
var Leads = []int{1, 3, 6, 12}

const (
	MaxComponents = 8
	MaxSiteIDs    = 20
	MaxOutputByte = 4096
)

// spec: which fields a component type allows/requires. All field values are integers (or an integer list for site_ids).
type spec struct {
	required []string
	optional []string
	desc     string
}

var catalog = map[string]spec{
	"map-focus":        {required: []string{"site_id"}, optional: []string{"lead_h"}, desc: "pan/zoom the map to one site, optionally switching the time scrubber to lead_h"},
	"ranked-site-list": {required: []string{"lead_h"}, optional: []string{"site_ids"}, desc: "sites ranked by risk at lead_h; site_ids (max 20) restricts the list to those sites"},
	"fan-chart":        {required: []string{"site_id"}, desc: "forecast fan chart (quantile bands over the lead horizon) for one site"},
	"alert-summary":    {required: []string{"alert_id"}, desc: "one fired alert and its delivery status"},
}

// CatalogText renders the component catalog for the system prompt (stable order).
func CatalogText() string {
	names := make([]string, 0, len(catalog))
	for n := range catalog {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		s := catalog[n]
		fmt.Fprintf(&b, "- {\"type\":%q", n)
		for _, f := range s.required {
			fmt.Fprintf(&b, ",%q:<%s>", f, fieldKind(f))
		}
		for _, f := range s.optional {
			fmt.Fprintf(&b, ",[%q:<%s>]", f, fieldKind(f))
		}
		fmt.Fprintf(&b, "}  %s\n", s.desc)
	}
	return b.String()
}

func fieldKind(f string) string {
	switch f {
	case "lead_h":
		return "1|3|6|12"
	case "site_ids":
		return "list of site_id"
	default:
		return "integer id from the context"
	}
}

// Component is the validated, re-serialised form: only these fields can ever reach the frontend.
type Component struct {
	Type    string  `json:"type"`
	SiteID  *int64  `json:"site_id,omitempty"`
	AlertID *int64  `json:"alert_id,omitempty"`
	LeadH   *int    `json:"lead_h,omitempty"`
	SiteIDs []int64 `json:"site_ids,omitempty"`
}

type Layout struct {
	Components []Component `json:"components"`
}

// Known is the set of IDs that exist for the tenant; the model may reference nothing else.
type Known struct {
	Sites  map[int64]bool
	Alerts map[int64]bool
}

var ErrInvalid = errors.New("invalid A2UI output")

func bad(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// extractJSON accepts the bare object, or the object wrapped in a single ```json fence; anything else (prose around it) is rejected.
func extractJSON(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		s = strings.TrimPrefix(s, "```")
		s = strings.TrimPrefix(s, "json")
		s = strings.TrimSpace(s)
		if !strings.HasSuffix(s, "```") {
			return "", bad("unterminated code fence")
		}
		s = strings.TrimSpace(strings.TrimSuffix(s, "```"))
	}
	if !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
		return "", bad("output is not a single JSON object")
	}
	return s, nil
}

func asInt(raw json.RawMessage, field string) (int64, error) {
	var f float64
	if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] < '0' || t[0] > '9' { // a JSON number only: json.Number would also accept the string "1"
		return 0, bad("%s must be an integer", field)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var n json.Number
	if err := dec.Decode(&n); err != nil {
		return 0, bad("%s must be an integer", field)
	}
	f, err := n.Float64()
	if err != nil || f != math.Trunc(f) || math.Abs(f) > 1<<53 || strings.ContainsAny(n.String(), ".eE") {
		return 0, bad("%s must be an integer", field)
	}
	return int64(f), nil
}

// Validate parses and strictly checks the model output. On success the returned Layout is safe to hand to the frontend.
func Validate(raw string, known Known) (Layout, error) {
	if len(raw) > MaxOutputByte {
		return Layout{}, bad("output too large (%d bytes)", len(raw))
	}
	s, err := extractJSON(raw)
	if err != nil {
		return Layout{}, err
	}
	var top map[string]json.RawMessage
	dec := json.NewDecoder(strings.NewReader(s))
	if err := dec.Decode(&top); err != nil {
		return Layout{}, bad("not valid JSON: %v", err)
	}
	if dec.More() {
		return Layout{}, bad("trailing data after JSON object")
	}
	if len(top) != 1 || top["components"] == nil {
		return Layout{}, bad(`the only allowed top-level key is "components"`)
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(top["components"], &items); err != nil {
		return Layout{}, bad("components must be an array of objects")
	}
	if len(items) == 0 || len(items) > MaxComponents {
		return Layout{}, bad("need 1..%d components, got %d", MaxComponents, len(items))
	}
	var out Layout
	seen := map[string]bool{}
	for i, it := range items {
		var typ string
		if json.Unmarshal(it["type"], &typ) != nil {
			return Layout{}, bad("component %d: type must be a string", i)
		}
		sp, ok := catalog[typ]
		if !ok {
			return Layout{}, bad("component %d: unknown type %q", i, typ)
		}
		allowed := map[string]bool{"type": true}
		for _, f := range append(append([]string{}, sp.required...), sp.optional...) {
			allowed[f] = true
		}
		for k := range it {
			if !allowed[k] {
				return Layout{}, bad("component %d (%s): field %q not allowed", i, typ, k)
			}
		}
		for _, f := range sp.required {
			if _, ok := it[f]; !ok {
				return Layout{}, bad("component %d (%s): missing %q", i, typ, f)
			}
		}
		c := Component{Type: typ}
		for k, v := range it {
			switch k {
			case "type":
			case "site_id", "alert_id":
				n, err := asInt(v, k)
				if err != nil {
					return Layout{}, err
				}
				if k == "site_id" {
					if !known.Sites[n] {
						return Layout{}, bad("component %d: unknown site_id %d", i, n)
					}
					c.SiteID = &n
				} else {
					if !known.Alerts[n] {
						return Layout{}, bad("component %d: unknown alert_id %d", i, n)
					}
					c.AlertID = &n
				}
			case "lead_h":
				n, err := asInt(v, k)
				if err != nil {
					return Layout{}, err
				}
				if !validLead(int(n)) {
					return Layout{}, bad("component %d: lead_h %d is not a modelled lead (1,3,6,12)", i, n)
				}
				l := int(n)
				c.LeadH = &l
			case "site_ids":
				var ids []json.RawMessage
				if json.Unmarshal(v, &ids) != nil || len(ids) == 0 || len(ids) > MaxSiteIDs {
					return Layout{}, bad("component %d: site_ids must be a list of 1..%d ids", i, MaxSiteIDs)
				}
				for _, r := range ids {
					n, err := asInt(r, "site_ids[]")
					if err != nil {
						return Layout{}, err
					}
					if !known.Sites[n] {
						return Layout{}, bad("component %d: unknown site id %d in site_ids", i, n)
					}
					c.SiteIDs = append(c.SiteIDs, n)
				}
			}
		}
		key, _ := json.Marshal(c) // identical components add nothing
		if seen[string(key)] {
			return Layout{}, bad("component %d duplicates an earlier one", i)
		}
		seen[string(key)] = true
		out.Components = append(out.Components, c)
	}
	return out, nil
}

func validLead(h int) bool {
	for _, l := range Leads {
		if l == h {
			return true
		}
	}
	return false
}
