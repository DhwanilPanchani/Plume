package tests

import (
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"plume/internal/api"
)

// realAssets points at the baked demo assets when present (scripts/demo.sh creates them); tests that need them skip otherwise.
func realAssets(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "data", "demo_assets")
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
		t.Skip("demo assets not baked (run scripts/demo.sh)")
	}
	return dir
}

func rasterServer(t *testing.T, e *apiEnv, dir string) *httptest.Server {
	srv := httptest.NewServer((&api.Server{St: e.st, AssetsDir: dir, Log: t.Logf}).Handler())
	t.Cleanup(srv.Close)
	return srv
}

func get(t *testing.T, url, key string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

// tinyAssets writes a 2-frame asset dir so the endpoint contract is tested without the real bake.
func tinyAssets(t *testing.T) string {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "smoke"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "wind"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "smoke", "20230820T0900Z.png"), []byte("\x89PNG\r\n\x1a\nfake"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "wind", "20230820T0900Z.json"), []byte(`{"u":[1],"v":[2]}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("do not serve"), 0o644)
	man := `{"smoke":{"bounds":{"west":-127,"south":31,"east":-112,"north":50}},"frames":[{"time":"2023-08-20T09:00:00Z","smoke":"smoke/20230820T0900Z.png","wind":"wind/20230820T0900Z.json"},
	 {"time":"2023-08-20T10:00:00Z","smoke":"../secret.txt","wind":"wind/none.json"}]}`
	_ = os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(man), 0o644)
	return dir
}

func TestRasterEndpointsRequireAKeyAndServeOnlyManifestFiles(t *testing.T) {
	e := newAPIEnv(t)
	_, key := e.key(t, "raster")
	srv := rasterServer(t, e, tinyAssets(t))
	for _, p := range []string{"/v1/raster/smoke/times", "/v1/raster/smoke/2023-08-20T09:00:00Z", "/v1/raster/wind/2023-08-20T09:00:00Z"} {
		if r, _ := get(t, srv.URL+p, ""); r.StatusCode != 401 {
			t.Errorf("%s without a key: want 401, got %d", p, r.StatusCode)
		}
		if r, _ := get(t, srv.URL+p, "plk_not-a-key"); r.StatusCode != 401 {
			t.Errorf("%s with a bad key: want 401, got %d", p, r.StatusCode)
		}
	}
	r, b := get(t, srv.URL+"/v1/raster/smoke/times", key)
	if r.StatusCode != 200 || !strings.Contains(string(b), `"frames"`) {
		t.Fatalf("times: %d %s", r.StatusCode, b)
	}
	r, b = get(t, srv.URL+"/v1/raster/smoke/2023-08-20T09:00:00Z", key)
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/png" || r.Header.Get("X-Plume-Bounds") != "-127,31,-112,50" || !strings.HasPrefix(string(b), "\x89PNG") {
		t.Fatalf("smoke: %d %v", r.StatusCode, r.Header)
	}
	if r, _ = get(t, srv.URL+"/v1/raster/smoke/20230820T0900Z", key); r.StatusCode != 200 { // compact form accepted
		t.Fatalf("compact time: %d", r.StatusCode)
	}
	r, b = get(t, srv.URL+"/v1/raster/wind/2023-08-20T09:00:00Z", key)
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != "application/json" || string(b) != `{"u":[1],"v":[2]}` {
		t.Fatalf("wind: %d %s", r.StatusCode, b)
	}
	for _, bad := range []string{"2023-08-20T11:00:00Z", "not-a-time", "..%2f..%2fetc%2fpasswd", "2023-08-20T10:00:00Z"} { // unknown / junk / manifest entry escaping the dir
		if r, b := get(t, srv.URL+"/v1/raster/smoke/"+bad, key); r.StatusCode != 404 || strings.Contains(string(b), "do not serve") {
			t.Errorf("smoke/%s: want 404, got %d", bad, r.StatusCode)
		}
	}
}

func TestRasterEndpointsWithoutBakedAssetsSayHowToBake(t *testing.T) {
	e := newAPIEnv(t)
	_, key := e.key(t, "raster-empty")
	srv := rasterServer(t, e, t.TempDir())
	r, b := get(t, srv.URL+"/v1/raster/smoke/times", key)
	if r.StatusCode != 503 || !strings.Contains(string(b), "bake") {
		t.Fatalf("want 503 with instructions, got %d %s", r.StatusCode, b)
	}
}

func TestBakedDemoAssetsServeThroughTheAPI(t *testing.T) {
	dir := realAssets(t)
	e := newAPIEnv(t)
	_, key := e.key(t, "raster-real")
	srv := rasterServer(t, e, dir)
	_, b := get(t, srv.URL+"/v1/raster/smoke/times", key)
	var m struct {
		FrameCount int `json:"frame_count"`
		Smoke      struct{ Width, Height int }
		Frames     []struct{ Time string }
	}
	if err := json.Unmarshal(b, &m); err != nil || m.FrameCount != 169 || len(m.Frames) != 169 {
		t.Fatalf("manifest over the API: %v frames=%d", err, len(m.Frames))
	}
	for _, i := range []int{0, 84, 168} { // first, middle, last
		r, body := get(t, srv.URL+"/v1/raster/smoke/"+m.Frames[i].Time, key)
		img, err := png.Decode(strings.NewReader(string(body)))
		if r.StatusCode != 200 || err != nil || img.Bounds().Dx() != m.Smoke.Width || img.Bounds().Dy() != m.Smoke.Height {
			t.Fatalf("frame %d: %d %v", i, r.StatusCode, err)
		}
		r, body = get(t, srv.URL+"/v1/raster/wind/"+m.Frames[i].Time, key)
		var w struct {
			Nx, Ny int
			U      []float64
		}
		if r.StatusCode != 200 || json.Unmarshal(body, &w) != nil || len(w.U) != w.Nx*w.Ny || len(body) > 200_000 {
			t.Fatalf("wind frame %d: %d %d bytes", i, r.StatusCode, len(body))
		}
	}
}
