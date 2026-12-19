package push

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/l3ssthanthree/avito_labs/internal/config"
)

const (
	closed   = "closed"
	open     = "open"
	halfOpen = "half-open"
)

var (
	errOpen    = errors.New("push circuit open")
	errLimited = errors.New("push rate limit exceeded")
)

// One lock makes admitting a probe and spending its token atomic.
type guard struct {
	mu                     sync.Mutex
	cfg                    config.PushConfig
	tokens                 float64
	updated                time.Time
	state                  string
	generation             chan struct{}
	failures, successes    int
	reopenAt               time.Time
	probing                bool
	decisions, transitions metric.Int64Counter
}

func newGuard(cfg config.PushConfig, meter metric.Meter) (*guard, error) {
	decisions, err := meter.Int64Counter("tripgo.ratelimit.decisions")
	if err != nil {
		return nil, fmt.Errorf("create limiter counter: %w", err)
	}
	transitions, err := meter.Int64Counter("tripgo.breaker.transitions")
	if err != nil {
		return nil, fmt.Errorf("create breaker counter: %w", err)
	}
	return &guard{cfg: cfg, tokens: float64(cfg.Burst), updated: time.Now(), state: closed, generation: make(chan struct{}), decisions: decisions, transitions: transitions}, nil
}

func (g *guard) transition(ctx context.Context, to string) {
	g.transitions.Add(ctx, 1, metric.WithAttributes(attribute.String("from", g.state), attribute.String("to", to)))
	g.state = to
	close(g.generation)
	g.generation = make(chan struct{})
	g.successes, g.failures = 0, 0
	if to == open {
		g.reopenAt = time.Now().Add(g.cfg.Cooldown)
	}
}

func (g *guard) admit(ctx context.Context) (<-chan struct{}, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now := time.Now()
	if g.state == open {
		if now.Before(g.reopenAt) {
			return nil, errOpen
		}
		g.transition(ctx, halfOpen)
	}
	if g.probing {
		return nil, errOpen
	}

	g.tokens = min(float64(g.cfg.Burst), g.tokens+now.Sub(g.updated).Seconds()*float64(g.cfg.RPS))
	g.updated = now
	result := "allowed"
	if g.tokens < 1 {
		result = "throttled"
	}
	g.decisions.Add(ctx, 1, metric.WithAttributes(attribute.String("operation", "push"), attribute.String("result", result)))
	if g.tokens < 1 {
		return nil, errLimited
	}
	g.tokens--
	g.probing = g.state == halfOpen
	return g.generation, nil
}

func (g *guard) finish(ctx context.Context, generation <-chan struct{}, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	// Completions from before an open transition must not close a new circuit.
	if generation != g.generation {
		return
	}
	g.probing = false
	if err != nil && !serviceFailure(err) {
		return
	}
	if err != nil {
		g.failures++
		if g.state == halfOpen || g.failures >= g.cfg.Failures {
			g.transition(ctx, open)
		}
		return
	}
	g.failures = 0
	if g.state == halfOpen {
		g.successes++
		if g.successes >= g.cfg.Successes {
			g.transition(ctx, closed)
		}
	}
}
