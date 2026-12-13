package config

import (
	"os"
	"regexp"
	"testing"
)

// Regression guard: every PLUME_DB_* setting config.go reads must be mapped in the live-refresh workflow. When
// PLUME_DB_ADMIN_USER was left out, config.go silently fell back to its local default "plume_admin", which does not exist on
// a hosted database, and the failure looked like a wrong username.
func TestLiveRefreshWorkflowMapsEveryDBSetting(t *testing.T) {
	src, err := os.ReadFile("config.go")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := os.ReadFile("../../.github/workflows/live-refresh.yml")
	if err != nil {
		t.Fatal(err)
	}
	read := regexp.MustCompile(`get\("(PLUME_DB_[A-Z_]+)"`).FindAllStringSubmatch(string(src), -1)
	if len(read) < 8 {
		t.Fatalf("expected config.go to read at least 8 PLUME_DB_* settings, found %d (did the lookup change?)", len(read))
	}
	for _, m := range read {
		if !regexp.MustCompile(`(?m)^\s+` + m[1] + `:\s*\$\{\{ secrets\.` + m[1] + `\b`).Match(wf) {
			t.Errorf("%s is read by config.go but not mapped from secrets.%s in .github/workflows/live-refresh.yml", m[1], m[1])
		}
	}
}
