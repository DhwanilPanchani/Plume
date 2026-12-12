package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"plume/internal/store"
)

// Static demo raster assets (smoke PNG + wind vectors per valid time) baked by `worker bake-demo-raster` into data/demo_assets.
// Physical, regional data, identical for every tenant: so these routes require a valid API key like every other route, but nothing
// here is tenant-scoped (no RLS). Files are served straight from disk; nothing is computed per request, and only paths listed in the
// manifest can be served (the {time} parameter is looked up, never joined into a path).

type rasterFrame struct {
	Time  string `json:"time"`
	Smoke string `json:"smoke"`
	Wind  string `json:"wind"`
}

type rasterManifest struct {
	raw    json.RawMessage
	smoke  map[string]string // canonical time -> relative file
	wind   map[string]string
	bounds string // "west,south,east,north"
	mod    time.Time
}

var (
	rasterMu    sync.Mutex
	rasterCache = map[string]*rasterManifest{}
)

// loadManifest reads (and caches by mtime) <dir>/manifest.json.
func loadManifest(dir string) (*rasterManifest, error) {
	p := filepath.Join(dir, "manifest.json")
	fi, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	rasterMu.Lock()
	defer rasterMu.Unlock()
	if c := rasterCache[dir]; c != nil && c.mod.Equal(fi.ModTime()) {
		return c, nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var m struct {
		Smoke struct {
			Bounds struct{ West, South, East, North float64 } `json:"bounds"`
		} `json:"smoke"`
		Frames []rasterFrame `json:"frames"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	c := &rasterManifest{raw: b, smoke: map[string]string{}, wind: map[string]string{}, mod: fi.ModTime(),
		bounds: fmt.Sprintf("%g,%g,%g,%g", m.Smoke.Bounds.West, m.Smoke.Bounds.South, m.Smoke.Bounds.East, m.Smoke.Bounds.North)}
	for _, f := range m.Frames {
		t, err := time.Parse(time.RFC3339, f.Time)
		if err != nil {
			return nil, fmt.Errorf("manifest frame time %q: %w", f.Time, err)
		}
		k := t.UTC().Format(time.RFC3339)
		c.smoke[k], c.wind[k] = f.Smoke, f.Wind
	}
	rasterCache[dir] = c
	return c, nil
}

func (s *Server) manifest(w http.ResponseWriter) *rasterManifest {
	if s.AssetsDir == "" {
		fail(w, 503, "raster assets are not configured")
		return nil
	}
	m, err := loadManifest(s.AssetsDir)
	if err != nil {
		fail(w, 503, "demo raster assets are not baked yet (run scripts/demo.sh, or: python worker/hrrr_worker.py bake-demo-raster)")
		return nil
	}
	return m
}

// canonTime accepts an RFC 3339 time or the compact form used in file names (20230820T0900Z) and returns the manifest key.
func canonTime(v string) (string, bool) {
	for _, layout := range []string{time.RFC3339, "20060102T1504Z"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t.UTC().Format(time.RFC3339), true
		}
	}
	return "", false
}

func (s *Server) serveFrame(w http.ResponseWriter, r *http.Request, files func(*rasterManifest) map[string]string, ctype string, withBounds bool) {
	m := s.manifest(w)
	if m == nil {
		return
	}
	key, ok := canonTime(r.PathValue("time"))
	rel := files(m)[key]
	if !ok || rel == "" {
		fail(w, 404, "no frame for that time (see GET /v1/raster/smoke/times)")
		return
	}
	full := filepath.Join(s.AssetsDir, filepath.Clean(rel))
	if !strings.HasPrefix(full, filepath.Clean(s.AssetsDir)+string(os.PathSeparator)) { // belt and braces: rel comes from our own manifest
		fail(w, 404, "no frame for that time")
		return
	}
	f, err := os.Open(full)
	if err != nil {
		fail(w, 404, "frame file is missing; re-bake the demo assets")
		return
	}
	defer f.Close()
	fi, _ := f.Stat()
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if withBounds {
		w.Header().Set("X-Plume-Bounds", m.bounds) // west,south,east,north (degrees)
		w.Header().Set("Access-Control-Expose-Headers", "X-Plume-Bounds")
	}
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// GET /v1/raster/smoke/times: the manifest (valid times, files, bounds, resolutions, palette legend, per-frame provenance).
func (s *Server) rasterTimes(w http.ResponseWriter, _ *http.Request, _ store.Principal) {
	m := s.manifest(w)
	if m == nil {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, max-age=300")
	_, _ = w.Write(m.raw)
}

// GET /v1/raster/smoke/{time}: the baked PNG (ug/m3 colored; transparent where clean). Bounds in the X-Plume-Bounds header and the manifest.
func (s *Server) rasterSmoke(w http.ResponseWriter, r *http.Request, _ store.Principal) {
	s.serveFrame(w, r, func(m *rasterManifest) map[string]string { return m.smoke }, "image/png", true)
}

// GET /v1/raster/wind/{time}: the baked 10 m wind vectors (earth-relative u/v, m/s) on the coarse regular grid.
func (s *Server) rasterWind(w http.ResponseWriter, r *http.Request, _ store.Principal) {
	s.serveFrame(w, r, func(m *rasterManifest) map[string]string { return m.wind }, "application/json", false)
}
