package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// LLMCaps are the account-wide limits the spend guard enforces. Zero means "block everything" (never "unlimited").
type LLMCaps struct {
	Disabled    bool
	MaxPerDay   int
	MaxTotal    int
	MaxUSD      float64
	ReserveCost float64 // pessimistic cost charged at reservation (worst case: full timeout), replaced by the estimate on finish
}

// LLMReserve atomically checks the caps and records the call. verdict == "ok" means the caller may call the paid endpoint and MUST
// then call LLMFinish; any "blocked_*" verdict is already logged and must not be followed by a call.
func (s *Store) LLMReserve(ctx context.Context, tenant, actor, model string, chars int, c LLMCaps) (id int64, verdict string, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT call_id, verdict FROM plume_llm_reserve($1::uuid,$2,$3,$4,$5,$6,$7,$8::numeric,$9::numeric)`,
			tenant, actor, model, chars, c.Disabled, c.MaxPerDay, c.MaxTotal, c.MaxUSD, c.ReserveCost).Scan(&id, &verdict)
	})
	return
}

// LLMFinish settles a reserved call: status is ok | upstream_error | invalid_output, with the measured duration and estimated cost.
func (s *Store) LLMFinish(ctx context.Context, tenant string, id int64, status string, d time.Duration, cost float64, errMsg string) error {
	return s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `SELECT plume_llm_finish($1::uuid,$2,$3,$4,$5::numeric,$6)`, tenant, id, status, int(d.Milliseconds()), cost, errMsg)
		return err
	})
}

// LLMUsage holds the persisted, account-wide counters of calls that were allowed to reach the paid endpoint (UTC day / lifetime).
type LLMUsage struct {
	Today, Total int
}

func (s *Store) LLMUsageCounts(ctx context.Context, tenant string) (u LLMUsage, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT today, total FROM plume_llm_usage()`).Scan(&u.Today, &u.Total)
	})
	return
}

type LLMCall struct {
	ID         int64     `json:"id"`
	At         time.Time `json:"at"`
	Actor      string    `json:"actor"`
	Model      string    `json:"model"`
	Status     string    `json:"status"`
	Counted    bool      `json:"counted"`
	DurationMS *int      `json:"duration_ms,omitempty"`
	EstCostUSD float64   `json:"est_cost_usd"`
	Error      *string   `json:"error,omitempty"`
}

func (s *Store) ListLLMCalls(ctx context.Context, tenant string, limit int) (out []LLMCall, err error) {
	err = s.WithTenant(ctx, tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, at, actor, model, status, counted, duration_ms, est_cost_usd::float8, error FROM llm_calls ORDER BY id DESC LIMIT $1`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c LLMCall
			if err := rows.Scan(&c.ID, &c.At, &c.Actor, &c.Model, &c.Status, &c.Counted, &c.DurationMS, &c.EstCostUSD, &c.Error); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return
}
