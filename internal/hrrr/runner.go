// Package hrrr drives the Python worker (GRIB decode + Zarr cache + per-site extraction) over JSON lines.
package hrrr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
)

type Runner struct {
	Python, Worker, ZarrRoot, RawDir string
	MaxDownloadBytes                 int64
	Threads                          int
	GribOverride                     string // tests: decode a local GRIB instead of fetching
}

type Req struct {
	Run  string `json:"run"` // ISO timestamp (UTC)
	Lead int    `json:"lead"`
}

type Result struct {
	Run       string  `json:"run"`
	Lead      int     `json:"lead"`
	Status    string  `json:"status"`
	Detail    string  `json:"detail"`
	Bytes     int64   `json:"bytes"`
	Zarr      string  `json:"zarr"`
	UnitScale float64 `json:"unit_scale"`
	Corrected bool    `json:"corrected"`
	StoredMax float64 `json:"stored_max"`
}

type SiteLoc struct {
	ID       int64
	Lat, Lon float64
}

func (s SiteLoc) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]any{"id": s.ID, "lat": s.Lat, "lon": s.Lon})
}

type SiteFeatures struct {
	SiteID        int64    `json:"site_id"`
	SmokeSfc      *float64 `json:"smoke_sfc"`
	SmokeSfcMean3 *float64 `json:"smoke_sfc_mean3"`
	SmokeSfcMax3  *float64 `json:"smoke_sfc_max3"`
	SmokeCol      *float64 `json:"smoke_col"`
	WindU         *float64 `json:"wind_u"`
	WindV         *float64 `json:"wind_v"`
}

type Extract struct {
	Zarr      string         `json:"zarr"`
	Status    string         `json:"status"`
	Detail    string         `json:"detail"`
	Corrected bool           `json:"corrected"`
	UnitScale float64        `json:"unit_scale"`
	Features  []SiteFeatures `json:"features"`
}

func (r *Runner) run(ctx context.Context, stdin []byte, args ...string) ([][]byte, error) {
	cmd := exec.CommandContext(ctx, r.Python, append([]string{"-I", r.Worker}, args...)...)
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.Stderr = os.Stderr // worker logs are JSON lines, contain no secrets
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var lines [][]byte
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		lines = append(lines, append([]byte(nil), sc.Bytes()...))
	}
	if err := cmd.Wait(); err != nil {
		return lines, fmt.Errorf("worker %v: %w", args[0], err)
	}
	return lines, nil
}

func (r *Runner) Decode(ctx context.Context, reqs []Req) ([]Result, error) {
	var in bytes.Buffer
	for _, q := range reqs {
		b, _ := json.Marshal(q)
		in.Write(b)
		in.WriteByte('\n')
	}
	args := []string{"decode", "--zarr-root", r.ZarrRoot, "--raw-dir", r.RawDir}
	if r.GribOverride != "" {
		args = append(args, "--grib", r.GribOverride)
	}
	if r.Threads > 0 {
		args = append(args, "--threads", fmt.Sprint(r.Threads))
	}
	if r.MaxDownloadBytes > 0 {
		args = append(args, "--max-download-bytes", fmt.Sprint(r.MaxDownloadBytes))
	}
	lines, err := r.run(ctx, in.Bytes(), args...)
	var res []Result
	for _, l := range lines {
		var x Result
		if e := json.Unmarshal(l, &x); e != nil {
			return res, fmt.Errorf("bad worker line: %w", e)
		}
		res = append(res, x)
	}
	return res, err
}

func (r *Runner) Extract(ctx context.Context, zarrs []string, sites []SiteLoc) ([]Extract, error) {
	in, _ := json.Marshal(map[string]any{"zarr": zarrs, "sites": sites})
	lines, err := r.run(ctx, in, "extract")
	var res []Extract
	for _, l := range lines {
		var x Extract
		if e := json.Unmarshal(l, &x); e != nil {
			return res, fmt.Errorf("bad worker line: %w", e)
		}
		res = append(res, x)
	}
	return res, err
}
