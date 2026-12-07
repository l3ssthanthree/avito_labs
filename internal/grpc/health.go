package grpc

import (
	"context"
	"sync"

	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

type Health struct {
	*health.Server
	done chan struct{}
	stop sync.Once
}

func newHealth() *Health {
	return &Health{Server: health.NewServer(), done: make(chan struct{})}
}

func (h *Health) Shutdown() {
	h.stop.Do(func() {
		h.Server.Shutdown()
		close(h.done)
	})
}

type healthStream struct {
	healthpb.Health_WatchServer
	ctx context.Context
}

func (s healthStream) Context() context.Context { return s.ctx }

func (h *Health) Watch(request *healthpb.HealthCheckRequest, stream healthpb.Health_WatchServer) error {
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	go func() {
		select {
		case <-h.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	err := h.Server.Watch(request, healthStream{Health_WatchServer: stream, ctx: ctx})
	select {
	case <-h.done:
		return nil
	default:
		return err
	}
}
