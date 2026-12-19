package push

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/l3ssthanthree/avito_labs/internal/config"
	pb "github.com/l3ssthanthree/avito_labs/internal/generated/push/v1"
	"github.com/l3ssthanthree/avito_labs/internal/infra/retry"
)

type Gateway struct {
	client     pushClient
	protection *guard
	policy     retry.Policy
	connection *grpc.ClientConn
	timeout    time.Duration
	duration   metric.Float64Histogram
}

func New(endpoint string, timeout time.Duration, cfg config.PushConfig, policy retry.Policy, traces trace.TracerProvider, meter metric.Meter) (*Gateway, error) {
	duration, err := meter.Float64Histogram("rpc.client.duration", metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10))
	if err != nil {
		return nil, fmt.Errorf("create RPC client histogram: %w", err)
	}
	protection, err := newGuard(cfg, meter)
	if err != nil {
		return nil, err
	}
	connection, err := grpc.NewClient(endpoint, grpc.WithDisableRetry(), grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler(otelgrpc.WithTracerProvider(traces), otelgrpc.WithPropagators(propagation.TraceContext{}))))
	if err != nil {
		return nil, fmt.Errorf("create push gRPC client: %w", err)
	}
	return &Gateway{protection: protection, policy: policy, client: pb.NewPushServiceClient(connection), connection: connection, timeout: timeout, duration: duration}, nil
}

func (g *Gateway) RequestPosition(ctx context.Context, tripID, driverID uuid.UUID) error {
	callCtx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	req := &pb.SendPushRequest{
		RequestId: uuid.NewString(), RecipientId: driverID.String(), Kind: pb.PushKind_PUSH_KIND_REQUEST_POSITION,
		Data: map[string]string{"trip_id": tripID.String()},
	}
	return g.policy.Do(callCtx, "push", transient, func(ctx context.Context, attempt *retry.Attempt) error {
		gen, err := g.protection.admit(ctx)
		if err != nil {
			return err
		}
		attempt.Start(ctx, gen)
		err = g.send(ctx, req)
		g.protection.finish(ctx, gen, err)
		return err
	})
}

// Server failures affect breaker health even when replaying the RPC is unsafe.
func serviceFailure(err error) bool {
	switch status.Code(err) {
	case codes.Internal, codes.DataLoss, codes.Unknown:
		return !errors.Is(err, context.Canceled)
	default:
		return transient(err)
	}
}

func transient(err error) bool {
	switch status.Code(err) {
	case codes.Unavailable, codes.ResourceExhausted, codes.DeadlineExceeded:
		return true
	default:
		return errors.Is(err, context.DeadlineExceeded)
	}
}

func (g *Gateway) send(ctx context.Context, req *pb.SendPushRequest) error {
	var header, trailer metadata.MD
	started := time.Now()
	_, err := g.client.SendPush(ctx, req, grpc.Header(&header), grpc.Trailer(&trailer))
	code := status.Code(err)
	g.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(
		attribute.String("rpc.method", pb.PushService_SendPush_FullMethodName), attribute.String("rpc.grpc.status_code", code.String())))
	if code == codes.ResourceExhausted {
		for _, md := range []metadata.MD{header, trailer} {
			if delay, ok := retryAfter(md.Get("retry-after")); ok {
				err = &retry.After{Err: err, Delay: delay}
				break
			}
		}
	}
	if err != nil {
		return fmt.Errorf("send position push (%s): %w", code, err)
	}
	return nil
}

func (g *Gateway) Close() { _ = g.connection.Close() }

func retryAfter(values []string) (time.Duration, bool) {
	if len(values) == 0 {
		return 0, false
	}
	if seconds, err := strconv.ParseUint(values[0], 10, 32); err == nil {
		return time.Duration(seconds) * time.Second, true
	}
	at, err := http.ParseTime(values[0])
	if err != nil {
		return 0, false
	}
	return max(0, time.Until(at)), true
}
