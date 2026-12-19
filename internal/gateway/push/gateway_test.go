package push

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/l3ssthanthree/avito_labs/internal/config"
	pb "github.com/l3ssthanthree/avito_labs/internal/generated/push/v1"
	"github.com/l3ssthanthree/avito_labs/internal/infra/retry"
)

func TestPushContractCodesAndDeadline(t *testing.T) {
	t.Parallel()
	for _, code := range []codes.Code{codes.OK, codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted, codes.InvalidArgument} {
		t.Run(code.String(), func(t *testing.T) {
			t.Parallel()
			client := NewMockpushClient(gomock.NewController(t))
			duration, err := noop.NewMeterProvider().Meter("test").Float64Histogram("rpc.client.duration")
			if err != nil {
				t.Fatal(err)
			}
			gateway := &Gateway{protection: testGuard(t, 10), client: client, timeout: time.Second, duration: duration}
			tripID, driverID := uuid.New(), uuid.New()
			client.EXPECT().SendPush(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, req *pb.SendPushRequest, _ ...grpc.CallOption) (*pb.SendPushResponse, error) {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > gateway.timeout {
					t.Fatal("missing outgoing deadline")
				}
				if _, err := uuid.Parse(req.GetRequestId()); err != nil {
					t.Fatal(err)
				}
				if req.GetRecipientId() != driverID.String() || req.GetData()["trip_id"] != tripID.String() || req.GetKind() != pb.PushKind_PUSH_KIND_REQUEST_POSITION {
					t.Fatalf("wrong push: %+v", req)
				}
				return &pb.SendPushResponse{}, status.Error(code, "stub failure")
			})
			err = gateway.RequestPosition(t.Context(), tripID, driverID)
			if status.Code(err) != code {
				t.Fatalf("lost gRPC code: %v", err)
			}
			if code != codes.OK && !strings.Contains(err.Error(), code.String()) {
				t.Fatal("missing diagnostic code")
			}
		})
	}
}

func TestPushRetries(t *testing.T) {
	for _, tc := range []struct {
		code     codes.Code
		attempts int
		elapsed  time.Duration
	}{
		{codes.InvalidArgument, 1, 0},
		{codes.Internal, 1, 0},
		{codes.Unavailable, 2, 100 * time.Millisecond},
		{codes.DeadlineExceeded, 2, 100 * time.Millisecond},
		{codes.ResourceExhausted, 2, time.Second},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				meter := noop.NewMeterProvider().Meter("test")
				duration, err := meter.Float64Histogram("rpc.client.duration")
				if err != nil {
					t.Fatal(err)
				}
				policy, err := retry.New(config.RetryConfig{Attempts: 3, Initial: 100 * time.Millisecond, Max: 200 * time.Millisecond, Multiplier: 2}, slog.New(slog.DiscardHandler), meter)
				if err != nil {
					t.Fatal(err)
				}
				client := NewMockpushClient(gomock.NewController(t))
				gateway := &Gateway{client: client, timeout: 2 * time.Second, protection: testGuard(t, 10), duration: duration, policy: policy}
				start := time.Now()
				var requestID string
				client.EXPECT().SendPush(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(tc.attempts).DoAndReturn(
					func(ctx context.Context, req *pb.SendPushRequest, opts ...grpc.CallOption) (*pb.SendPushResponse, error) {
						deadline, ok := ctx.Deadline()
						if !ok || deadline.Sub(start) != gateway.timeout {
							t.Fatal("task deadline changed")
						}
						if requestID != "" {
							if req.GetRequestId() != requestID {
								t.Fatal("request ID changed")
							}
							return &pb.SendPushResponse{}, nil
						}
						requestID = req.GetRequestId()
						if tc.code == codes.ResourceExhausted {
							*opts[0].(grpc.HeaderCallOption).HeaderAddr = metadata.Pairs("retry-after", "1")
						}
						return nil, status.Error(tc.code, "failure")
					})
				err = gateway.RequestPosition(t.Context(), uuid.New(), uuid.New())
				if (tc.attempts == 2 && err != nil) || (tc.attempts == 1 && status.Code(err) != tc.code) || time.Since(start) != tc.elapsed {
					t.Fatalf("elapsed=%s err=%v", time.Since(start), err)
				}
			})
		})
	}
}

func measuredGateway(t *testing.T, burst int) (*Gateway, *MockpushClient, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	meter := provider.Meter("test")
	duration, err := meter.Float64Histogram("rpc.client.duration")
	if err != nil {
		t.Fatal(err)
	}
	policy, err := retry.New(config.RetryConfig{Attempts: 3, Initial: 800 * time.Millisecond, Max: time.Second, Multiplier: 2}, slog.New(slog.DiscardHandler), meter)
	if err != nil {
		t.Fatal(err)
	}
	client := NewMockpushClient(gomock.NewController(t))
	guard := testGuard(t, burst)
	guard.cfg.RPS = 1
	return &Gateway{client: client, timeout: 3 * time.Second, protection: guard, duration: duration, policy: policy}, client, reader
}

func retryCount(t *testing.T, reader *sdkmetric.ManualReader) int64 {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "tripgo.retry.attempts" {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				op, _ := point.Attributes.Value("operation")
				outcome, _ := point.Attributes.Value("outcome")
				if op.AsString() == "push" && outcome.AsString() == "retry" {
					return point.Value
				}
			}
		}
	}
	return 0
}

func TestOpeningBreakerInterruptsBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, client, reader := measuredGateway(t, 10)
		client.EXPECT().SendPush(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, status.Error(codes.Unavailable, "offline")).Times(2)
		call := func() error { return g.RequestPosition(t.Context(), uuid.New(), uuid.New()) }
		started := time.Now()
		done := make(chan error, 1)
		go func() { done <- call() }()
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("first call did not enter backoff")
		default:
		}
		if err := call(); status.Code(err) != codes.Unavailable {
			t.Fatal(err)
		}
		if err := <-done; status.Code(err) != codes.Unavailable {
			t.Fatal(err)
		}
		if err := call(); !errors.Is(err, errOpen) {
			t.Fatalf("expected open breaker, got %v", err)
		}
		if time.Since(started) != 0 || retryCount(t, reader) != 0 {
			t.Fatal("interrupted backoff waited or counted a retry")
		}
	})
}

func TestRetryCountAfterAdmission(t *testing.T) {
	for _, burst := range []int{1, 2} {
		synctest.Test(t, func(t *testing.T) {
			g, client, reader := measuredGateway(t, burst)
			client.EXPECT().SendPush(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, status.Error(codes.Unavailable, "offline"))
			if burst == 2 {
				client.EXPECT().SendPush(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(&pb.SendPushResponse{}, nil)
			}
			err := g.RequestPosition(t.Context(), uuid.New(), uuid.New())
			if (burst == 1 && !errors.Is(err, errLimited)) || (burst == 2 && err != nil) {
				t.Fatalf("burst %d: %v", burst, err)
			}
			if got := retryCount(t, reader); got != int64(burst-1) {
				t.Fatalf("burst %d: counted %d retries", burst, got)
			}
		})
	}
}
