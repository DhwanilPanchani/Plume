package api

import (
	"errors"
	"net/http"

	"plume/internal/llm"
	"plume/internal/store"
)

// POST /v1/briefing {"request": "brief me on tomorrow's sites"}
// Always 200 with {"status": ok|disabled|budget_exhausted|not_configured|upstream_error|invalid_output, ...}: those are states the UI
// renders, not transport errors. Only "layout" (validated component IDs) is ever returned from the model; never its raw text.
func (s *Server) briefing(w http.ResponseWriter, r *http.Request, p store.Principal) {
	var in struct {
		Request string `json:"request"`
	}
	if !decode(w, r, &in) {
		return
	}
	// Tenants served the pre-recorded briefing (the public demo) never reach the model or the spend guard. If we cannot tell
	// whether this tenant is one of them, fail closed rather than fall through to a paid call.
	if rec, err := s.Recorded.Applies(r.Context(), p.TenantID); err != nil {
		s.storeErr(w, r, err)
		return
	} else if rec {
		res, err := s.Recorded.Result(r.Context(), p.TenantID)
		if err != nil {
			s.storeErr(w, r, err)
			return
		}
		writeJSON(w, 200, res)
		return
	}
	if s.Briefing == nil {
		writeJSON(w, 200, llm.Result{Status: llm.StatusNotConfigured, Reason: "AI briefings are not set up on this server."})
		return
	}
	res, err := s.Briefing.Compose(r.Context(), p.TenantID, p.Actor(), in.Request)
	if errors.Is(err, llm.ErrBadRequest) {
		fail(w, 400, "%s", "request must be 1-400 characters of plain text")
		return
	}
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

// GET /v1/briefing/status: the persisted counters and caps, so the UI can show remaining briefings and pre-empt exhausted/disabled states.
func (s *Server) briefingStatus(w http.ResponseWriter, r *http.Request, p store.Principal) {
	if rec, err := s.Recorded.Applies(r.Context(), p.TenantID); err != nil {
		s.storeErr(w, r, err)
		return
	} else if rec {
		writeJSON(w, 200, s.Recorded.Usage())
		return
	}
	if s.Briefing == nil {
		writeJSON(w, 200, llm.Usage{Reason: llm.StatusNotConfigured})
		return
	}
	u, err := s.Briefing.Usage(r.Context(), p.TenantID)
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, 200, u)
}

// GET /v1/llm-calls: the per-call audit (model, duration, estimated cost, outcome) for this tenant.
func (s *Server) listLLMCalls(w http.ResponseWriter, r *http.Request, p store.Principal) {
	out, err := s.St.ListLLMCalls(r.Context(), p.TenantID, limitParam(r))
	if err != nil {
		s.storeErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"calls": nonNil(out), "note": "est_cost_usd is an estimate (duration x configured $/s); the RunPod invoice is authoritative"})
}
