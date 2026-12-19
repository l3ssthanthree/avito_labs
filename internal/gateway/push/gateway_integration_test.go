//go:build integration

package push

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/l3ssthanthree/avito_labs/internal/config"
	pb "github.com/l3ssthanthree/avito_labs/internal/generated/push/v1"
	"github.com/l3ssthanthree/avito_labs/internal/infra/retry"
)

type blockingPush struct {
	pb.UnimplementedPushServiceServer
	received chan metadata.MD
}

func (s *blockingPush) SendPush(ctx context.Context, _ *pb.SendPushRequest) (*pb.SendPushResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	s.received <- md
	<-ctx.Done()
	return nil, status.FromContextError(ctx.Err()).Err()
}

func TestPushClientTimeoutAndPropagation(t *testing.T) {
	t.Parallel()
	var lc net.ListenConfig
	listener, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	stub := &blockingPush{received: make(chan metadata.MD, 1)}
	pb.RegisterPushServiceServer(server, stub)
	go func() { _ = server.Serve(listener) }()
	defer server.Stop()
	gateway, err := New(listener.Addr().String(), 500*time.Millisecond, config.PushConfig{RPS: 1, Burst: 1, Failures: 1}, retry.Policy{}, noop.NewTracerProvider(), metricnoop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	defer gateway.Close()
	spanCtx := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1}, TraceFlags: trace.FlagsSampled})
	ctx := trace.ContextWithSpanContext(t.Context(), spanCtx)
	if err := gateway.RequestPosition(ctx, uuid.New(), uuid.New()); status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("deadline not enforced: %v", err)
	}
	select {
	case md := <-stub.received:
		if len(md.Get("traceparent")) != 1 {
			t.Fatal("missing trace context")
		}
	case <-time.After(time.Second):
		t.Fatal("push never reached gRPC server")
	}
}
