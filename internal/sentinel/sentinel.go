// Package sentinel is the per-batch unit-correction cross-check: at the cleanest reference site, on clear-air hours,
// the (corrected) HRRR near-surface smoke must be physically plausible. If not, the batch must not be written silently.
package sentinel

import (
	"fmt"
	"math"
	"sort"
)

const (
	ClearObs = 5.0  // ug/m3: hours with observed PM2.5 below this count as "clear"
	MaxP95   = 20.0 // corrected HRRR p95 on clear hours must stay below this (ug/m3)
	// Field-level bounds on the CORRECTED regional max of each file (ug/m3). Observed: ug/m3-era files have max >= 25,
	// kg/m3-era files correct to >= 190. Uncorrected kg/m3 would sit at ~1e-6; a wrong x1e9 on ug/m3 would be ~1e10.
	MinFieldMax  = 1.0
	MaxFieldMax  = 1e5
	MaxRefP90    = 10.0 // a reference site must itself be clean (obs p90 below this)
	MinObsHours  = 12
	MinClearRows = 8
	PoolSize     = 3   // reference sites judged together
	MinRefMean   = 0.5 // ug/m3: a reference whose mean obs is below this looks dead/stuck at zero
	MaxZeroFrac  = 0.5 // ... or reports exact zeros this often
	MinDistinct  = 2   // ... or has fewer distinct hourly values
)

type Status string

const (
	OK          Status = "ok"
	Implausible Status = "implausible"
	Unavailable Status = "unavailable"
)

// Point is one (site, valid hour) pair with the observed PM2.5 and the corrected HRRR near-surface smoke.
type Point struct {
	SiteID int64
	Obs    float64
	Smoke  float64
}

type Result struct {
	Status      Status
	SiteID      int64
	ClearRows   int
	Median, P95 float64
	Detail      string
}

func quantile(v []float64, q float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return s[int(math.Round(q*float64(len(s)-1)))]
}

// Check evaluates two independent plausibility tests.
//  1. fieldMax: the corrected regional max of every file in the batch must lie in [MinFieldMax, MaxFieldMax].
//     (A clean-air site median cannot be used for this: HRRR smoke is legitimately ~1e-16 far from any fire.)
//  2. site: at the cleanest reference site (lowest obs p90), on clear-air hours, corrected HRRR p95 must be < MaxP95.
func Check(pts []Point, fieldMax []float64) Result {
	for _, m := range fieldMax {
		if m < MinFieldMax || m > MaxFieldMax {
			return Result{Status: Implausible, Detail: fmt.Sprintf("a file's corrected regional max is %.3g ug/m3, outside [%.0f, %.0e]: unit correction wrong or missing", m, MinFieldMax, MaxFieldMax)}
		}
	}
	return checkSite(pts)
}

// refStats summarises one candidate reference site's observations within the batch.
type refStats struct {
	id  int64
	p90 float64
	pts []Point
}

// reliableRef reports whether a candidate's own observations look trustworthy as a "clean air" reference: enough hours, clean
// (p90 low), not near-zero / stuck (mean >= MinRefMean, < MaxZeroFrac exact zeros, >= MinDistinct distinct values).
func reliableRef(ps []Point) (refStats, bool) {
	if len(ps) < MinObsHours {
		return refStats{}, false
	}
	o := make([]float64, len(ps))
	zeros, sum := 0, 0.0
	seen := map[float64]bool{}
	for i, p := range ps {
		o[i] = p.Obs
		sum += p.Obs
		seen[p.Obs] = true
		if p.Obs <= 0 {
			zeros++
		}
	}
	p90 := quantile(o, 0.9)
	ok := p90 <= MaxRefP90 && sum/float64(len(ps)) >= MinRefMean && float64(zeros)/float64(len(ps)) < MaxZeroFrac && len(seen) >= MinDistinct
	return refStats{p90: p90, pts: ps}, ok
}

// checkSite picks a small pool (<= PoolSize) of the cleanest RELIABLE reference sites, skipping any whose own readings look
// flaky (all-zero, stuck, too sparse), and judges the batch on the pool's lower-median clear-hour HRRR p95. A genuine unit
// scale error moves every site; one site's real HRRR over-forecast must not quarantine a batch by itself.
func checkSite(pts []Point) Result {
	bySite := map[int64][]Point{}
	for _, p := range pts {
		if !math.IsNaN(p.Obs) && !math.IsNaN(p.Smoke) {
			bySite[p.SiteID] = append(bySite[p.SiteID], p)
		}
	}
	var cands []refStats
	skipped := 0
	for id, ps := range bySite {
		if r, ok := reliableRef(ps); ok {
			r.id = id
			cands = append(cands, r)
		} else {
			skipped++
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].p90 != cands[j].p90 {
			return cands[i].p90 < cands[j].p90
		}
		return cands[i].id < cands[j].id
	})
	var p95s, medians []float64
	var ids []int64
	rows := 0
	for _, c := range cands {
		if len(ids) == PoolSize {
			break
		}
		var clear []float64
		for _, p := range c.pts {
			if p.Obs < ClearObs {
				clear = append(clear, p.Smoke)
			}
		}
		if len(clear) < MinClearRows {
			continue
		}
		ids = append(ids, c.id)
		p95s, medians = append(p95s, quantile(clear, 0.95)), append(medians, quantile(clear, 0.5))
		rows += len(clear)
	}
	if len(ids) == 0 {
		return Result{Status: Unavailable, Detail: fmt.Sprintf("no reliable clean reference site (%d candidate sites skipped as flaky/dirty/sparse; need obs p90<%.0f, mean>=%.1f, >=%d hours, >=%d clear rows)", skipped, MaxRefP90, MinRefMean, MinObsHours, MinClearRows)}
	}
	sort.Float64s(p95s)
	sort.Float64s(medians)
	r := Result{SiteID: ids[0], ClearRows: rows, Median: medians[(len(medians)-1)/2], P95: p95s[(len(p95s)-1)/2]}
	pool := fmt.Sprintf("pool of %d reference site(s) %v, %d ineligible (flaky, smoky or sparse)", len(ids), ids, skipped)
	if r.P95 > MaxP95 {
		r.Status, r.Detail = Implausible, fmt.Sprintf("%s: median clear-hour HRRR p95 %.3g ug/m3 > %.0f: units look wrongly scaled UP", pool, r.P95, MaxP95)
	} else {
		r.Status, r.Detail = OK, fmt.Sprintf("%s: clear-hour HRRR median %.3g, p95 %.3g ug/m3 over %d rows", pool, r.Median, r.P95, rows)
	}
	return r
}
