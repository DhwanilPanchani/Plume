// Package retention prunes the rolling Zarr raster cache. Retention is relative to the NEWEST cached run (not wall clock),
// so backfilling an old date range is never self-deleting; DB features are permanent, only rasters roll off.
package retention

import (
	"os"
	"path/filepath"
	"regexp"
	"time"
)

var nameRE = regexp.MustCompile(`^(\d{10})_f(\d{2})\.zarr$`)

// RunTime parses the run timestamp out of a store directory name like 2021081012_f03.zarr.
func RunTime(name string) (time.Time, bool) {
	m := nameRE.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}, false
	}
	t, err := time.Parse("2006010215", m[1])
	return t, err == nil
}

// Prune removes stores older than (newest run - days). Returns the removed paths.
func Prune(root string, days int) ([]string, error) {
	ents, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var newest time.Time
	times := map[string]time.Time{}
	for _, e := range ents {
		if t, ok := RunTime(e.Name()); ok && e.IsDir() {
			times[e.Name()] = t
			if t.After(newest) {
				newest = t
			}
		}
	}
	cutoff := newest.Add(-time.Duration(days) * 24 * time.Hour)
	var removed []string
	for n, t := range times {
		if t.Before(cutoff) {
			p := filepath.Join(root, n)
			if err := os.RemoveAll(p); err != nil {
				return removed, err
			}
			removed = append(removed, p)
		}
	}
	return removed, nil
}
