package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func fastBackoff(t *testing.T, n int) {
	t.Helper()
	old := connectBackoff
	connectBackoff = make([]time.Duration, n)
	for i := range connectBackoff {
		connectBackoff[i] = time.Millisecond
	}
	t.Cleanup(func() { connectBackoff = old })
}

func TestDefaultBackoffIsAShortBoundedWait(t *testing.T) {
	var total time.Duration
	for _, d := range connectBackoff {
		total += d
	}
	if len(connectBackoff)+1 < 4 || total < 8*time.Second || total > 15*time.Second {
		t.Fatalf("want a handful of attempts over ~10-15 s, got %d attempts over %v", len(connectBackoff)+1, total)
	}
}

func TestRetryLogsEachFailedAttemptWithoutErrorText(t *testing.T) {
	fastBackoff(t, 4)
	var lines []string
	old := connectLog
	connectLog = func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }
	defer func() { connectLog = old }()
	secret := &pgconn.PgError{Code: "57P03", Message: "host=ep-secret.example user=svc password=hunter2"}
	calls := 0
	_, _ = retryConnect(context.Background(), func() (int, error) {
		calls++
		if calls < 3 {
			return 0, secret
		}
		return 1, nil
	})
	if len(lines) != 2 || lines[0] != "db connect attempt 1/5 failed; retrying in 1ms" || lines[1] != "db connect attempt 2/5 failed; retrying in 1ms" {
		t.Fatalf("log lines: %q", lines)
	}
	for _, l := range lines {
		if strings.Contains(l, "secret") || strings.Contains(l, "hunter2") || strings.Contains(l, "svc") {
			t.Fatalf("log line leaks error text: %q", l)
		}
	}
	lines = nil
	_, _ = retryConnect(context.Background(), func() (int, error) { return 1, nil })
	if len(lines) != 0 {
		t.Fatalf("a first-try success must log nothing, got %q", lines)
	}
}

func TestRetrySucceedsAfterTransientFailures(t *testing.T) {
	fastBackoff(t, 4)
	calls := 0
	v, err := retryConnect(context.Background(), func() (string, error) {
		calls++
		if calls <= 2 {
			return "", &pgconn.PgError{Code: "57P03", Message: "the database system is starting up"} // a waking server
		}
		return "connected", nil
	})
	if err != nil || v != "connected" || calls != 3 {
		t.Fatalf("v=%q err=%v calls=%d, want success on the 3rd attempt", v, err, calls)
	}
}

func TestRetryExhaustionReturnsAClearErrorWrappingTheLastFailure(t *testing.T) {
	fastBackoff(t, 4)
	calls := 0
	last := &pgconn.ConnectError{Config: &pgconn.Config{}}
	_, err := retryConnect(context.Background(), func() (int, error) { calls++; return 0, last })
	if err == nil {
		t.Fatal("exhausted retries must return an error, not swallow it")
	}
	if calls != 5 || !strings.Contains(err.Error(), "after 5 attempts") || !errors.Is(err, last) {
		t.Fatalf("calls=%d err=%v: want 5 attempts, a clear message, and the underlying error preserved", calls, err)
	}
}

func TestDefinitiveFailuresAreNotRetried(t *testing.T) {
	fastBackoff(t, 4)
	for name, e := range map[string]error{
		"bad password":    &pgconn.PgError{Code: "28P01", Message: "password authentication failed"},
		"unknown db":      &pgconn.PgError{Code: "3D000", Message: "database does not exist"},
		"bad config":      &pgconn.ParseConfigError{},
		"context aborted": context.Canceled,
	} {
		calls := 0
		_, err := retryConnect(context.Background(), func() (int, error) { calls++; return 0, e })
		if calls != 1 || err == nil || strings.Contains(err.Error(), "attempts") {
			t.Errorf("%s: calls=%d err=%v, want exactly one attempt and the original error", name, calls, err)
		}
	}
}

func TestCancellationDuringBackoffStopsPromptly(t *testing.T) {
	old := connectBackoff
	connectBackoff = []time.Duration{time.Minute}
	defer func() { connectBackoff = old }()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := retryConnect(ctx, func() (int, error) { return 0, &pgconn.ConnectError{Config: &pgconn.Config{}} })
	if !errors.Is(err, context.Canceled) || time.Since(start) > 5*time.Second {
		t.Fatalf("err=%v after %v: must stop on cancel instead of sleeping out the backoff", err, time.Since(start))
	}
}

// End to end against a port nothing listens on: both entry points (pool and single connection) retry then fail clearly.
func TestUnreachableServerFailsWithAClearError(t *testing.T) {
	fastBackoff(t, 2)
	dsn := "postgres://u:pw@127.0.0.1:1/db?sslmode=disable&connect_timeout=1"
	if _, err := New(context.Background(), dsn); err == nil || !strings.Contains(err.Error(), "after 3 attempts") {
		t.Fatalf("New: %v", err)
	}
	if _, err := Connect(context.Background(), dsn); err == nil || !strings.Contains(err.Error(), "after 3 attempts") {
		t.Fatalf("Connect: %v", err)
	}
	if _, err := New(context.Background(), dsn); err != nil && strings.Contains(err.Error(), "pw") {
		t.Fatal("the password must never appear in the error")
	}
}
