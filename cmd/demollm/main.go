// Command demollm is a deterministic stand-in for the RunPod LLM endpoint, used ONLY by scripts/demo.sh so the A2UI briefing can be
// shown with zero live dependencies and zero cost. It speaks the same OpenAI-style /chat/completions route, reads the numbers-free
// CONTEXT the real prompt carries, and answers with a layout (IDs and lead hours only). It is a dumb rule, not a model.
//
//	demollm [--addr 127.0.0.1:8099]      then: PLUME_LLM_BASE_URL=http://127.0.0.1:8099/v1 bin/api serve
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"strings"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8099", "listen address (loopback only)")
	flag.Parse()
	if !strings.HasPrefix(*addr, "127.0.0.1:") && !strings.HasPrefix(*addr, "localhost:") {
		log.Fatal("demollm only listens on loopback")
	}
	http.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		user := ""
		for _, m := range req.Messages {
			if m.Role == "user" {
				user = m.Content
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": compose(user)}}}})
	})
	log.Printf("demollm (stand-in, no model) on %s", *addr)
	log.Fatal(http.ListenAndServe(*addr, nil))
}

func compose(user string) string {
	ctxJSON, req, _ := strings.Cut(strings.TrimPrefix(user, "CONTEXT:\n"), "\n\nUSER REQUEST")
	var c struct {
		Sites []struct {
			ID int64 `json:"site_id"`
		} `json:"sites_most_at_risk_first"`
		Alerts []struct {
			ID int64 `json:"alert_id"`
		} `json:"alerts"`
	}
	_ = json.Unmarshal([]byte(ctxJSON), &c)
	req = strings.ToLower(req)
	lead := 6
	switch {
	case strings.Contains(req, "tomorrow") || strings.Contains(req, "later") || strings.Contains(req, "12"):
		lead = 12
	case strings.Contains(req, "next hour") || strings.Contains(req, "now"):
		lead = 1
	case strings.Contains(req, "3 h") || strings.Contains(req, "3h"):
		lead = 3
	}
	comps := []map[string]any{{"type": "ranked-site-list", "lead_h": lead}}
	if len(c.Sites) > 0 {
		comps = append(comps, map[string]any{"type": "map-focus", "site_id": c.Sites[0].ID, "lead_h": lead})
		for i := 0; i < 2 && i < len(c.Sites); i++ {
			comps = append(comps, map[string]any{"type": "fan-chart", "site_id": c.Sites[i].ID})
		}
	}
	if strings.Contains(req, "alert") {
		for i := 0; i < 2 && i < len(c.Alerts); i++ {
			comps = append(comps, map[string]any{"type": "alert-summary", "alert_id": c.Alerts[i].ID})
		}
	}
	b, _ := json.Marshal(map[string]any{"components": comps})
	return string(b)
}
