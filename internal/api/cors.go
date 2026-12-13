package api

import (
	"net/http"
	"strings"
)

// withCORS lets a browser app on another origin (e.g. the hosted dashboard) call the API. origins is PLUME_CORS_ORIGIN:
// "*" (the default, for local dev) or a comma-separated list of exact origins such as "https://plume.pages.dev". Auth is a
// Bearer header, never a cookie, so "*" does not expose any ambient credentials; set the real origin in production anyway.
// Preflights are answered here, before authentication (browsers send no Authorization header on them).
func withCORS(next http.Handler, origins string) http.Handler {
	allowed := map[string]bool{}
	star := false
	for _, o := range strings.Split(origins, ",") {
		if o = strings.TrimRight(strings.TrimSpace(o), "/"); o == "*" {
			star = true
		} else if o != "" {
			allowed[o] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		switch {
		case origin == "":
		case star:
			w.Header().Set("Access-Control-Allow-Origin", "*")
		case allowed[origin]:
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
		}
		if w.Header().Get("Access-Control-Allow-Origin") != "" {
			w.Header().Set("Access-Control-Expose-Headers", "X-Plume-Bounds")
		}
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			if w.Header().Get("Access-Control-Allow-Origin") != "" {
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
				w.Header().Set("Access-Control-Max-Age", "600")
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
