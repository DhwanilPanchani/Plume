package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func do(t *testing.T, origins, method, path string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	h := (&Server{CORSOrigin: origins}).Handler()
	r := httptest.NewRequest(method, path, nil)
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestCORSDefaultIsPermissiveForLocalDev(t *testing.T) {
	w := do(t, "", "GET", "/healthz", map[string]string{"Origin": "http://localhost:5173"})
	if w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("code=%d ACAO=%q", w.Code, w.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestCORSPreflightIsAnsweredBeforeAuth(t *testing.T) {
	w := do(t, "https://plume.pages.dev", "OPTIONS", "/v1/forecasts/latest", map[string]string{
		"Origin": "https://plume.pages.dev", "Access-Control-Request-Method": "GET", "Access-Control-Request-Headers": "authorization"})
	h := w.Header()
	if w.Code != 204 || h.Get("Access-Control-Allow-Origin") != "https://plume.pages.dev" || h.Get("Vary") != "Origin" {
		t.Fatalf("code=%d headers=%v", w.Code, h)
	}
	if h.Get("Access-Control-Allow-Headers") != "Authorization, Content-Type" || h.Get("Access-Control-Allow-Methods") == "" {
		t.Fatalf("preflight must allow the Authorization header and the API methods: %v", h)
	}
}

func TestCORSConfiguredOriginIsExactAndOthersGetNoHeaders(t *testing.T) {
	for _, c := range []struct {
		origins, origin string
		want            string
	}{
		{"https://a.example, https://b.example/", "https://b.example", "https://b.example"}, // list, whitespace and trailing slash tolerated
		{"https://a.example", "https://evil.example", ""},
		{"https://a.example", "https://a.example.evil.example", ""}, // no prefix/suffix matching
		{"https://a.example", "", ""},                               // non-browser client: no CORS headers at all
	} {
		hdr := map[string]string{}
		if c.origin != "" {
			hdr["Origin"] = c.origin
		}
		w := do(t, c.origins, "GET", "/healthz", hdr)
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != c.want || w.Code != 200 {
			t.Errorf("origins=%q origin=%q: ACAO=%q code=%d want %q", c.origins, c.origin, got, w.Code, c.want)
		}
	}
	// a disallowed origin's preflight gets no allow headers, so the browser blocks the real request
	w := do(t, "https://a.example", "OPTIONS", "/v1/sites", map[string]string{"Origin": "https://evil.example", "Access-Control-Request-Method": "GET"})
	if w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Access-Control-Allow-Methods") != "" {
		t.Fatalf("disallowed origin must get no CORS allow headers: %v", w.Header())
	}
}

func TestCORSDoesNotBypassAuth(t *testing.T) {
	// a real (non-preflight) request still goes through authentication
	h := (&Server{CORSOrigin: "*"}).Handler()
	r := httptest.NewRequest("GET", "/v1/sites", nil)
	r.Header.Set("Origin", "https://x.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("want 401 without a key, got %d", w.Code)
	}
}
