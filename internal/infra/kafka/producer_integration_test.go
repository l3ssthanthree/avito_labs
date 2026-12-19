//go:build integration

package kafka

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	traceapi "go.opentelemetry.io/otel/trace"

	"github.com/l3ssthanthree/avito_labs/internal/config"
	"github.com/l3ssthanthree/avito_labs/internal/infra/retry"
	"github.com/l3ssthanthree/avito_labs/internal/model"
)

func TestPublishTraceContextAndMetric(t *testing.T) {
	if os.Getenv("BROKER_BROKERS") == "" {
		t.Skip("BROKER_BROKERS required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	brokers := strings.Split(os.Getenv("BROKER_BROKERS"), ",")
	topic := "lab4.trace." + uuid.NewString()
	reader, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumeTopics(topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	admin := kadm.NewClient(reader)
	created, err := admin.CreateTopics(ctx, 1, 1, nil, topic)
	if err != nil || created.Error() != nil {
		t.Fatalf("create topic: %v %v", err, created.Error())
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		if _, err := admin.DeleteTopics(ctx, topic); err != nil {
			t.Error(err)
		}
	}()
	recorder := tracetest.NewSpanRecorder()
	traces := trace.NewTracerProvider(trace.WithSpanProcessor(recorder))
	defer func() { _ = traces.Shutdown(t.Context()) }()
	metrics := metric.NewManualReader()
	meters := metric.NewMeterProvider(metric.WithReader(metrics))
	defer func() { _ = meters.Shutdown(t.Context()) }()
	producer, err := NewProducer(config.BrokerConfig{Brokers: brokers, Timeout: 3 * time.Second, BatchSize: 10}, retry.Policy{}, traces, meters.Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	defer producer.Close()
	parentCtx, parent := traces.Tracer("test").Start(ctx, "request")
	defer parent.End()
	message := model.Message{Topic: topic, Key: []byte(uuid.NewString()), Value: []byte(`{"test":true}`)}
	message.Set("content-type", "application/json")
	if err := producer.Publish(parentCtx, message); err != nil {
		t.Fatal(err)
	}
	fetches := reader.PollRecords(ctx, 1)
	if err := fetches.Err(); err != nil {
		t.Fatal(err)
	}
	records := fetches.Records()
	if len(records) != 1 || string(records[0].Key) != string(message.Key) || string(records[0].Value) != string(message.Value) {
		t.Fatal("Kafka message changed")
	}
	var received model.Message
	for _, header := range records[0].Headers {
		received.Headers = append(received.Headers, model.Header{Key: header.Key, Value: header.Value})
	}
	remote := traceapi.SpanContextFromContext(propagation.TraceContext{}.Extract(ctx, &received))
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Name() != "publish" || spans[0].Parent().SpanID() != parent.SpanContext().SpanID() || remote.SpanID() != spans[0].SpanContext().SpanID() || remote.TraceID() != parent.SpanContext().TraceID() {
		t.Fatal("publish did not inject its span context")
	}
	if received.Get("content-type") != "application/json" {
		t.Fatal("original header lost")
	}
	var data metricdata.ResourceMetrics
	if err := metrics.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	histogram := data.ScopeMetrics[0].Metrics[0].Data.(metricdata.Histogram[float64])
	point := histogram.DataPoints[0]
	destination, _ := point.Attributes.Value(attribute.Key("messaging.destination.name"))
	if point.Count != 1 || destination.AsString() != topic {
		t.Fatal("publish metric wrong")
	}
}
