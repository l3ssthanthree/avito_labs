package push

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pb "github.com/l3ssthanthree/avito_labs/internal/generated/push/v1"
)

type Gateway struct {
	client     pushClient
	connection *grpc.ClientConn
	timeout    time.Duration
	duration   metric.Float64Histogram
}

func New(endpoint string, timeout time.Duration, traces trace.TracerProvider, meter metric.Meter) (*Gateway, error) {
	duration, err := meter.Float64Histogram("rpc.client.duration", metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10))
	if err != nil {
		return nil, fmt.Errorf("create RPC client histogram: %w", err)
	}
	connection, err := grpc.NewClient(endpoint, grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler(otelgrpc.WithTracerProvider(traces), otelgrpc.WithPropagators(propagation.TraceContext{}))))
	if err != nil {
		return nil, fmt.Errorf("create push gRPC client: %w", err)
	}
	return &Gateway{client: pb.NewPushServiceClient(connection), connection: connection, timeout: timeout, duration: duration}, nil
}

func (g *Gateway) RequestPosition(ctx context.Context, tripID, driverID uuid.UUID) error {
	callCtx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	started := time.Now()
	_, err := g.client.SendPush(callCtx, &pb.SendPushRequest{
		RequestId: uuid.NewString(), RecipientId: driverID.String(), Kind: pb.PushKind_PUSH_KIND_REQUEST_POSITION,
		Data: map[string]string{"trip_id": tripID.String()},
	})
	code := status.Code(err)
	g.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(
		attribute.String("rpc.method", pb.PushService_SendPush_FullMethodName), attribute.String("rpc.grpc.status_code", code.String())))
	if err != nil {
		return fmt.Errorf("send position push (%s): %w", code, err)
	}
	return nil
}

func (g *Gateway) Close() { _ = g.connection.Close() }
