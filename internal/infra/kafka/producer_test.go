package kafka

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/mock/gomock"

	"github.com/l3ssthanthree/avito_labs/internal/model"
)

func TestPublishDoesNotWaitPastDeadlineForKafkaCallback(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		client := NewMockproducerClient(gomock.NewController(t))
		duration, err := noop.NewMeterProvider().Meter("test").Float64Histogram("messaging.publish.duration")
		if err != nil {
			t.Fatal(err)
		}
		producer := &Producer{client: client, timeout: time.Second, duration: duration, tracer: tracenoop.NewTracerProvider().Tracer("test")}
		var callback func(*kgo.Record, error)
		client.EXPECT().TryProduce(gomock.Any(), gomock.Any(), gomock.Any()).Do(func(_ context.Context, _ *kgo.Record, promise func(*kgo.Record, error)) { callback = promise })
		started := time.Now()
		if err := producer.Publish(t.Context(), model.Message{Topic: "events"}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("publish did not time out: %v", err)
		}
		if time.Since(started) != time.Second {
			t.Fatal("publish exceeded configured timeout")
		}
		callback(nil, nil)
	})
}

func TestPublishReturnsDeliveryFailure(t *testing.T) {
	t.Parallel()
	client := NewMockproducerClient(gomock.NewController(t))
	duration, err := noop.NewMeterProvider().Meter("test").Float64Histogram("messaging.publish.duration")
	if err != nil {
		t.Fatal(err)
	}
	producer := &Producer{client: client, timeout: time.Second, duration: duration, tracer: tracenoop.NewTracerProvider().Tracer("test")}
	failure := errors.New("buffer full")
	client.EXPECT().TryProduce(gomock.Any(), gomock.Any(), gomock.Any()).Do(func(_ context.Context, _ *kgo.Record, promise func(*kgo.Record, error)) { promise(nil, failure) })
	if err := producer.Publish(t.Context(), model.Message{Topic: "events"}); !errors.Is(err, failure) {
		t.Fatal("delivery error lost", err)
	}
}
