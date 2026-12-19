package retry

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"go.opentelemetry.io/otel/metric/noop"

	"github.com/l3ssthanthree/avito_labs/internal/config"
)

func testPolicy(t *testing.T) Policy {
	t.Helper()
	cfg := config.RetryConfig{Attempts: 3, Initial: 100 * time.Millisecond, Max: time.Second, Multiplier: 2}
	p, err := New(cfg, slog.New(slog.DiscardHandler), noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBackoff(t *testing.T) {
	p := testPolicy(t)
	p.cfg.Jitter = 0.2
	for i, ms := range []time.Duration{100, 200, 400, 800, 1000, 1000} {
		base := ms * time.Millisecond
		if p.delay(i, 0.5) != base || p.delay(i, 0) != base*8/10 || p.delay(i, 1) != min(base*12/10, time.Second) {
			t.Fatalf("unexpected delay range on attempt %d", i)
		}
	}
}

func TestRetryBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := testPolicy(t)
		transient := errors.New("temporary")
		permanent := errors.New("permanent")
		for _, tc := range []struct {
			failure  error
			attempts int
			elapsed  time.Duration
		}{
			{permanent, 1, 0},
			{transient, 3, 300 * time.Millisecond},
			{&After{Err: transient, Delay: 400 * time.Millisecond}, 3, 800 * time.Millisecond},
			{&After{Err: transient, Delay: time.Minute}, 1, 0},
		} {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			start := time.Now()
			calls := 0
			err := p.Do(ctx, "test", func(err error) bool { return errors.Is(err, transient) }, func(ctx context.Context, a *Attempt) error { a.Start(ctx, nil); calls++; return tc.failure })
			cancel()
			if !errors.Is(err, tc.failure) || calls != tc.attempts || time.Since(start) != tc.elapsed {
				t.Fatalf("calls=%d elapsed=%v err=%v", calls, time.Since(start), err)
			}
		}
	})
}

func TestCancelWhileWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		p := testPolicy(t)
		done := make(chan error, 1)
		calls := 0
		start := time.Now()
		go func() {
			done <- p.Do(ctx, "test", func(error) bool { return true }, func(ctx context.Context, a *Attempt) error {
				a.Start(ctx, nil)
				calls++
				return context.DeadlineExceeded
			})
		}()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || calls != 1 || time.Since(start) != 0 {
			t.Fatal("backoff ignored cancellation", err)
		}
	})
}
