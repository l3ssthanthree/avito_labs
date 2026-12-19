package middleware

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Interceptors struct {
	logger   *slog.Logger
	duration metric.Float64Histogram
}

func New(logger *slog.Logger, meter metric.Meter) (*Interceptors, error) {
	duration, err := meter.Float64Histogram("rpc.server.duration", metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10))
	if err != nil {
		return nil, fmt.Errorf("create RPC server histogram: %w", err)
	}
	return &Interceptors{logger: logger, duration: duration}, nil
}

func (i *Interceptors) finish(ctx context.Context, method string, started time.Time, err *error) {
	if recovered := recover(); recovered != nil {
		i.logger.ErrorContext(ctx, "gRPC handler panic", "panic", recovered, "stack", string(debug.Stack()))
		*err = status.Error(codes.Internal, "internal server error")
	} else if status.Code(*err) == codes.Internal || status.Code(*err) == codes.Unknown {
		i.logger.ErrorContext(ctx, "gRPC request failed", "rpc_method", method, "error", *err)
	}
	code := status.Code(*err).String()
	i.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(attribute.String("rpc.method", method), attribute.String("rpc.grpc.status_code", code)))
	i.logger.InfoContext(ctx, "gRPC request completed", "rpc_method", method, "grpc_code", code, "duration", time.Since(started))
}

func (i *Interceptors) Unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (response any, err error) {
	defer i.finish(ctx, info.FullMethod, time.Now(), &err)
	return next(ctx, req)
}

func (i *Interceptors) Stream(server any, stream grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) (err error) {
	defer i.finish(stream.Context(), info.FullMethod, time.Now(), &err)
	return next(server, stream)
}
