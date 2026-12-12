package forecast

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

// Handler exposes:  GET /healthz   POST|GET /v1/forecast?site_id=N&issue_time=RFC3339 (or JSON body {"site_id":N,"issue_time":"..."}).
// One service instance serves ONE tenant (set at startup); there is no authentication yet: bind to localhost only.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("/v1/forecast", func(w http.ResponseWriter, r *http.Request) {
		var site int64
		var issue string
		if r.Method == http.MethodPost {
			var b struct {
				SiteID    int64  `json:"site_id"`
				IssueTime string `json:"issue_time"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&b); err != nil {
				httpErr(w, 400, "bad JSON body")
				return
			}
			site, issue = b.SiteID, b.IssueTime
		} else {
			site, _ = strconv.ParseInt(r.URL.Query().Get("site_id"), 10, 64)
			issue = r.URL.Query().Get("issue_time")
		}
		t, err := time.Parse(time.RFC3339, issue)
		if site <= 0 || err != nil {
			httpErr(w, 400, "need site_id and issue_time (RFC3339, e.g. 2023-08-21T12:00:00Z)")
			return
		}
		resp, err := s.Forecast(r.Context(), site, t)
		if err != nil {
			httpErr(w, 422, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	})
	return mux
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
