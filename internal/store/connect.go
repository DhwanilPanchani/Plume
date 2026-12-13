package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// connectBackoff is the wait before each retry of the INITIAL connection: 5 attempts over ~10 s, enough for a scale-to-zero
// provider (e.g. Neon) to wake up without a long hang. A var so tests can shrink it.
var connectBackoff = []time.Duration{1 * time.Second, 2 * time.Second, 3 * time.Second, 4 * time.Second}

// retryable reports whether a failed connection attempt is worth repeating. Errors the server answered with a definite
// "no" (bad password, unknown role/database, invalid config) will not fix themselves, so they fail at once instead of
// spending the whole backoff; network errors, timeouts and "starting up" (57P03) are retried.
func retryable(err error) bool {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return strings.HasPrefix(pe.Code, "08") || pe.Code == "57P03" || pe.Code == "53300" // connection exception, starting up, too many connections
	}
	var ce *pgconn.ConnectError
	if errors.As(err, &ce) {
		return true
	}
	var pce *pgconn.ParseConfigError
	return !errors.As(err, &pce) && !errors.Is(err, context.Canceled)
}

// connectLog reports each failed attempt (stderr). It never includes the error text: pgx errors can name the host and user.
var connectLog = func(format string, a ...any) { fmt.Fprintf(os.Stderr, format+"\n", a...) }

func retryConnect[T any](ctx context.Context, op func() (T, error)) (T, error) {
	var zero T
	attempts := len(connectBackoff) + 1
	var err error
	for i := 0; i < attempts; i++ {
		var v T
		if v, err = op(); err == nil {
			return v, nil
		}
		if !retryable(err) || ctx.Err() != nil {
			return zero, err
		}
		if i == attempts-1 {
			break
		}
		connectLog("db connect attempt %d/%d failed; retrying in %s", i+1, attempts, connectBackoff[i])
		select {
		case <-time.After(connectBackoff[i]):
		case <-ctx.Done():
			return zero, ctx.Err()
		}
	}
	return zero, fmt.Errorf("postgres still unreachable after %d attempts: %w", attempts, err)
}
