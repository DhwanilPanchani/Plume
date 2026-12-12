package ingest

import (
	"testing"
	"time"
)

// Regression: Postgres returns timestamptz in the session's local zone; day() must truncate the UTC day, not the local one.
func TestDayTruncatesUTCNotLocal(t *testing.T) {
	pdt := time.FixedZone("PDT", -7*3600)
	got := day(time.Date(2021, 8, 9, 17, 0, 0, 0, pdt)) // == 2021-08-10 00:00Z
	if want := time.Date(2021, 8, 10, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("day()=%v want %v", got, want)
	}
}

func utc(y int, m time.Month, d, h, mi int) time.Time {
	return time.Date(y, m, d, h, mi, 0, 0, time.UTC)
}

func TestObsDayCompleteOnlyAfterTheDayHasPassed(t *testing.T) {
	d := utc(2023, 8, 20, 0, 0)
	for _, c := range []struct {
		now  time.Time
		want bool
	}{
		{utc(2023, 8, 20, 15, 0), false},                          // the current day is still filling
		{utc(2023, 8, 21, 0, 0), false},                           // just ended: late hours may still arrive
		{utc(2023, 8, 21, 0, 0).Add(ObsDaySettle).Add(-1), false}, // one tick before the settle delay
		{utc(2023, 8, 21, 0, 0).Add(ObsDaySettle), true},          // settled
		{utc(2023, 9, 30, 0, 0), true},                            // long past
		{utc(2023, 8, 19, 12, 0), false},                          // a day in the future
	} {
		if got := obsDayComplete(d, c.now); got != c.want {
			t.Errorf("now=%v complete=%v want %v", c.now, got, c.want)
		}
	}
}

func TestObsDayDoneIgnoresAnOkThatWasLoggedBeforeTheDayEnded(t *testing.T) {
	d, now := utc(2023, 8, 20, 0, 0), utc(2023, 8, 20, 15, 0)
	if obsDayDone("ok", d, now) {
		t.Fatal("an 'ok' for the still-current day must not count as done (legacy rows self-heal)")
	}
	if !obsDayDone("ok", utc(2023, 8, 18, 0, 0), now) {
		t.Fatal("a completed earlier day logged ok must be skipped")
	}
	if obsDayDone("failed", utc(2023, 8, 18, 0, 0), now) || obsDayDone("", utc(2023, 8, 18, 0, 0), now) {
		t.Fatal("only ok counts as done")
	}
}

func TestRunPublishedWaitsForTheLag(t *testing.T) {
	r := utc(2023, 8, 20, 6, 0)
	if HRRRPublishLag != 90*time.Minute {
		t.Fatalf("publish lag is specified as 90 minutes, got %v", HRRRPublishLag)
	}
	if runPublished(r, r) || runPublished(r, r.Add(HRRRPublishLag-time.Second)) {
		t.Fatal("run must not be fetched before cycle + lag")
	}
	if !runPublished(r, r.Add(HRRRPublishLag)) {
		t.Fatal("run is due exactly at cycle + lag")
	}
}
