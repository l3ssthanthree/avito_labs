package push

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"go.opentelemetry.io/otel/metric/noop"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/l3ssthanthree/avito_labs/internal/config"
)

func testGuard(t *testing.T, burst int) *guard {
	t.Helper()
	g, err := newGuard(config.PushConfig{RPS: 10, Burst: burst, Failures: 2, Successes: 2, Cooldown: time.Second}, noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestBurstAndRefill(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := testGuard(t, 7)
		var wg sync.WaitGroup
		var passed atomic.Int64
		for range 100 {
			wg.Go(func() {
				if _, err := g.admit(t.Context()); err == nil {
					passed.Add(1)
				} else if !errors.Is(err, errLimited) {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if passed.Load() != 7 {
			t.Fatalf("burst: %d", passed.Load())
		}
		for range 10 {
			<-time.After(100 * time.Millisecond)
			if _, err := g.admit(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := g.admit(t.Context()); !errors.Is(err, errLimited) {
				t.Fatal("extra token")
			}
		}
		<-time.After(time.Hour)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := g.admit(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		for range 7 {
			if _, err := g.admit(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := g.admit(t.Context()); !errors.Is(err, errLimited) {
			t.Fatal("refill exceeded capacity")
		}
	})
}

func TestBreakerRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := testGuard(t, 10)
		ctx := t.Context()
		failure := status.Error(codes.Unavailable, "unavailable")
		admit := func() <-chan struct{} {
			gen, err := g.admit(ctx)
			if err != nil {
				t.Fatal(err)
			}
			return gen
		}
		blocked := func() {
			if _, err := g.admit(ctx); !errors.Is(err, errOpen) {
				t.Fatalf("want open, got %v", err)
			}
		}
		old := admit()
		g.finish(ctx, admit(), failure)
		g.finish(ctx, admit(), failure)
		blocked()
		<-time.After(time.Second)
		probe := admit()
		if g.state != halfOpen {
			t.Fatal(g.state)
		}
		blocked()
		g.finish(ctx, old, nil)
		blocked()
		g.finish(ctx, probe, failure)
		blocked()
		<-time.After(time.Second)
		g.finish(ctx, admit(), status.Error(codes.Internal, "server failed"))
		blocked()
		<-time.After(time.Second)
		g.finish(ctx, admit(), nil)
		if g.state != halfOpen {
			t.Fatal(g.state)
		}
		g.finish(ctx, admit(), nil)
		if g.state != closed {
			t.Fatal(g.state)
		}
	})
}
