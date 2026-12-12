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
