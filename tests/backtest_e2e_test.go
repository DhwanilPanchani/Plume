package tests

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"

	"plume/internal/config"
	"plume/internal/store"
)

// Phase 0c reference (spike/REPORT.md), 2023-08 held-out window, per lead hours.
var spike0c = map[string]struct{ frozen, persistence float64 }{
	"1": {1.325, 1.519}, "3": {2.192, 2.575}, "6": {2.811, 3.570}, "12": {3.447, 5.001},
}

// TestBacktestReproducesSpike checks the stored real-data backtest (run `bin/forecast backtest --name phase2_2023_heldout ...`)
// against the Phase 0c numbers. Needs the live database, so it only runs with PLUME_E2E=1.
func TestBacktestReproducesSpike(t *testing.T) {
	if os.Getenv("PLUME_E2E") != "1" {
		t.Skip("set PLUME_E2E=1 (needs the live DB with the Phase 2 backfill and a stored backtest)")
	}
	cfg, st := liveStore(t)
	defer st.Pool.Close()
	ctx := context.Background()
	var raw []byte
	err := st.WithTenant(ctx, defaultTenant(t, cfg), func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT metrics FROM backtest_runs WHERE name='phase2_2023_heldout' AND status='ok' ORDER BY id DESC LIMIT 1`).Scan(&raw)
	})
	if err != nil {
		t.Fatalf("no stored backtest: %v", err)
	}
	var m struct {
		PerLead map[string]map[string]json.RawMessage `json:"per_lead"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	get := func(lead, model string) (pin, cov float64) {
		var y struct {
			P float64 `json:"pinball"`
			C float64 `json:"cov80"`
		}
		if err := json.Unmarshal(m.PerLead[lead][model], &y); err != nil {
			t.Fatal(err)
		}
		return y.P, y.C
	}
	for lead, ref := range spike0c {
		pin, cov := get(lead, "lightgbm_cal")
		per, _ := get(lead, "persistence")
		// different training windows/sites set and calibration => allow 5% relative on pinball
		if d := (pin - ref.frozen) / ref.frozen; d > 0.05 || d < -0.05 {
			t.Errorf("lead %s: pinball %.3f vs spike %.3f (%.1f%%)", lead, pin, ref.frozen, 100*d)
		}
		if d := (per - ref.persistence) / ref.persistence; d > 0.02 || d < -0.02 {
			t.Errorf("lead %s: persistence %.3f vs spike %.3f", lead, per, ref.persistence)
		}
		if per < pin {
			t.Errorf("lead %s: model does not beat persistence", lead)
		}
		if cov < 0.77 || cov > 0.83 { // calibrated 80% interval should land near nominal
			t.Errorf("lead %s: calibrated cov80 %.3f outside [0.77,0.83]", lead, cov)
		}
	}
}

func liveStore(t *testing.T) (*config.Config, *store.Store) {
	t.Helper()
	cfg, err := config.Load(root(t))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.New(context.Background(), cfg.DSN("app"))
	if err != nil {
		t.Fatal(err)
	}
	return cfg, st
}

func defaultTenant(t *testing.T, cfg *config.Config) string { return tenantID(t, cfg, "default") }
