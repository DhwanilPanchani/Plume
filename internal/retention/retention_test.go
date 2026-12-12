package retention

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPruneRelativeToNewestRun(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"2021080100_f01.zarr", "2021080912_f03.zarr", "2021081012_f06.zarr", "2021083100_f12.zarr", "notes.txt"} {
		if err := os.MkdirAll(filepath.Join(root, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := Prune(root, 30) // newest = 08-31; cutoff = 08-01 00Z; only 08-01 00Z itself is NOT before cutoff
	if err != nil || len(removed) != 0 {
		t.Fatalf("30d: removed=%v err=%v", removed, err)
	}
	removed, _ = Prune(root, 20) // cutoff 08-11 00Z: removes 08-01, 08-09, 08-10
	if len(removed) != 3 {
		t.Fatalf("20d: want 3 removed, got %v", removed)
	}
	if _, err := os.Stat(filepath.Join(root, "2021083100_f12.zarr")); err != nil {
		t.Fatal("newest store must survive")
	}
	if _, err := os.Stat(filepath.Join(root, "notes.txt")); err != nil {
		t.Fatal("non-store entries must be untouched")
	}
}

func TestPruneMissingRootIsNoop(t *testing.T) {
	if r, err := Prune(filepath.Join(t.TempDir(), "nope"), 5); err != nil || r != nil {
		t.Fatal("missing root should be a no-op")
	}
}
