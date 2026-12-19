package middleware

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestPanicRecoveryLogsAndMetrics(t *testing.T) {
	t.Parallel()
	reader := metric.NewManualReader()
	provider := metric.NewMeterProvider(metric.WithReader(reader))
	defer func() { _ = provider.Shutdown(t.Context()) }()
	var logs bytes.Buffer
	interceptors, err := New(slog.New(slog.NewJSONHandler(&logs, nil)), provider.Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = interceptors.Unary(t.Context(), nil, &grpc.UnaryServerInfo{FullMethod: "/Trip/Get"}, func(context.Context, any) (any, error) { panic("private panic") })
	if status.Code(err) != codes.Internal || strings.Contains(status.Convert(err).Message(), "private") {
		t.Fatalf("panic leaked: %v", err)
	}
	if strings.Count(logs.String(), `"level":"ERROR"`) != 1 || !strings.Contains(logs.String(), "stack") {
		t.Fatal("panic not logged exactly once")
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.ScopeMetrics) == 0 {
		t.Fatal("RPC metric missing")
	}
	histogram := data.ScopeMetrics[0].Metrics[0].Data.(metricdata.Histogram[float64])
	if len(histogram.DataPoints) != 1 || histogram.DataPoints[0].Count != 1 {
		t.Fatal("panic not counted")
	}
}
