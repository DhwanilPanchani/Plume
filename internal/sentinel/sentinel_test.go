package sentinel

import "testing"

func pts(site int64, n int, obs, smoke float64) (o []Point) {
	for i := 0; i < n; i++ {
		o = append(o, Point{site, obs * (1 + float64(i%5)*0.1), smoke * (1 + float64(i%5)*0.1)})
	}
	return
}

func TestOKWhenCorrectedValuesPlausible(t *testing.T) {
	r := Check(append(pts(1, 30, 2.5, 0.3), pts(2, 30, 80, 60)...), []float64{190, 2000})
	if r.Status != OK || r.SiteID != 1 {
		t.Fatalf("want OK at site 1, got %+v", r)
	}
}

func TestCleanAirNearZeroHRRRIsPlausible(t *testing.T) { // regression: real run flagged median 1e-16 far from any fire
	if r := Check(pts(1, 30, 2.5, 1e-16), []float64{190}); r.Status != OK {
		t.Fatalf("near-zero HRRR at a clean site is physically fine, got %+v", r)
	}
}

func TestImplausibleWhenFieldNotCorrected(t *testing.T) { // kg/m3 magnitudes left in place: regional max ~5e-6
	if r := Check(pts(1, 30, 2.5, 3e-10), []float64{5e-6}); r.Status != Implausible {
		t.Fatalf("want Implausible, got %+v", r)
	}
}

func TestImplausibleWhenFieldScaledUp(t *testing.T) { // x1e9 applied to a ug/m3 file
	if r := Check(pts(1, 30, 2.5, 0.3), []float64{8e10}); r.Status != Implausible {
		t.Fatalf("want Implausible, got %+v", r)
	}
}

func TestImplausibleWhenSiteTooHigh(t *testing.T) {
	if r := Check(pts(1, 30, 2.5, 80), []float64{190}); r.Status != Implausible {
		t.Fatalf("want Implausible, got %+v", r)
	}
}

func TestUnavailableWithoutCleanReference(t *testing.T) {
	if r := Check(pts(1, 30, 60, 50), []float64{190}); r.Status != Unavailable { // every site smoky
		t.Fatalf("want Unavailable, got %+v", r)
	}
	if r := Check(pts(1, 5, 2, 0.3), []float64{190}); r.Status != Unavailable { // too few hours
		t.Fatalf("want Unavailable, got %+v", r)
	}
}

// 2022-09-09/10/17: a coastal sensor reading exactly 0 while HRRR (really) forecast smoke there.
func TestStuckZeroSensorIsSkippedNotTrusted(t *testing.T) {
	stuck := pts(1, 30, 0, 89)
	all := append(append(append(stuck, pts(2, 30, 2.5, 0.3)...), pts(3, 30, 3, 0.2)...), pts(4, 30, 4, 1e-16)...)
	r := Check(all, []float64{4000})
	if r.Status != OK || r.SiteID == 1 {
		t.Fatalf("stuck-zero site must be skipped and the batch accepted, got %+v", r)
	}
}

func TestOnlyFlakyReferencesIsUnavailableNotImplausible(t *testing.T) {
	if r := Check(pts(1, 30, 0, 89), []float64{4000}); r.Status != Unavailable {
		t.Fatalf("want Unavailable, got %+v", r)
	}
}

func TestOneOverforecastingReferenceDoesNotQuarantineButAScaleErrorDoes(t *testing.T) {
	local := append(append(pts(1, 30, 2, 60), pts(2, 30, 2.5, 0.3)...), pts(3, 30, 3, 0.2)...) // site 1 alone is high
	if r := Check(local, []float64{4000}); r.Status != OK {
		t.Fatalf("one site's real over-forecast should not fail the batch, got %+v", r)
	}
	global := append(append(pts(1, 30, 2, 60), pts(2, 30, 2.5, 55)...), pts(3, 30, 3, 70)...) // every reference high: units
	if r := Check(global, []float64{4000}); r.Status != Implausible {
		t.Fatalf("a pool-wide excess must still fail, got %+v", r)
	}
}
