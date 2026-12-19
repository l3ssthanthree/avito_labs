package retry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/l3ssthanthree/avito_labs/internal/config"
)

type Policy struct {
	cfg      config.RetryConfig
	attempts metric.Int64Counter
	logger   *slog.Logger
}

func New(cfg config.RetryConfig, logger *slog.Logger, meter metric.Meter) (Policy, error) {
	attempts, err := meter.Int64Counter("tripgo.retry.attempts")
	if err != nil {
		return Policy{}, fmt.Errorf("create retry counter: %w", err)
	}
	return Policy{cfg: cfg, attempts: attempts, logger: logger}, nil
}

// After carries a server-specified delay, including an explicit zero.
type After struct {
	Err   error
	Delay time.Duration
}

func (a *After) Error() string { return a.Err.Error() }
func (a *After) Unwrap() error { return a.Err }

func (p Policy) delay(attempt int, sample float64) time.Duration {
	base := min(float64(p.cfg.Max), float64(p.cfg.Initial)*math.Pow(p.cfg.Multiplier, float64(attempt)))
	d := base * (1 + p.cfg.Jitter*(2*sample-1))
	if d >= float64(p.cfg.Max) {
		return p.cfg.Max
	}
	return time.Duration(d)
}

func (p Policy) record(ctx context.Context, operation, outcome string) {
	p.attempts.Add(ctx, 1, metric.WithAttributes(attribute.String("operation", operation), attribute.String("outcome", outcome)))
}

// Attempt tracks a single admitted call. Closing stop interrupts only its backoff.
type Attempt struct {
	policy    Policy
	operation string
	number    int
	delay     time.Duration
	stop      <-chan struct{}
}

// Start is called after local admission, immediately before sending.
func (a *Attempt) Start(ctx context.Context, stop <-chan struct{}) {
	a.stop = stop
	if a.number > 1 {
		a.policy.record(ctx, a.operation, "retry")
		a.policy.logger.WarnContext(ctx, "retry outgoing call", "operation", a.operation, "attempt", a.number, "delay", a.delay)
	}
}

// Do keeps the caller's deadline across all attempts. The zero policy calls once.
func (p Policy) Do(ctx context.Context, operation string, retryable func(error) bool, call func(context.Context, *Attempt) error) error {
	var delay time.Duration
	for n := 1; ; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		a := Attempt{policy: p, operation: operation, number: n, delay: delay}
		err := call(ctx, &a)
		if p.cfg.Attempts == 0 {
			return err
		}
		if err == nil {
			p.record(ctx, operation, "success")
			return nil
		}
		if !retryable(err) {
			return err
		}
		delay = p.delay(n-1, rand.Float64()) //nolint:gosec // Jitter only spreads retries over time. No secret is generated.
		var after *After
		if errors.As(err, &after) {
			delay = after.Delay
		}
		deadline, limited := ctx.Deadline()
		if n >= p.cfg.Attempts || ctx.Err() != nil || (limited && delay >= time.Until(deadline)) {
			p.record(ctx, operation, "exhausted")
			return err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-a.stop:
			timer.Stop()
			return err
		case <-timer.C:
		}
	}
}
