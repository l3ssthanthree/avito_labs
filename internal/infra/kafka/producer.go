package kafka

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/l3ssthanthree/avito_labs/internal/config"
	"github.com/l3ssthanthree/avito_labs/internal/infra/retry"
	"github.com/l3ssthanthree/avito_labs/internal/model"
)

type Producer struct {
	client   producerClient
	policy   retry.Policy
	timeout  time.Duration
	tracer   trace.Tracer
	duration metric.Float64Histogram
}

func NewProducer(cfg config.BrokerConfig, policy retry.Policy, traces trace.TracerProvider, meter metric.Meter) (*Producer, error) {
	duration, err := meter.Float64Histogram("messaging.publish.duration", metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10))
	if err != nil {
		return nil, fmt.Errorf("create publish duration histogram: %w", err)
	}
	client, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.RecordRetries(1), kgo.RecordDeliveryTimeout(cfg.Timeout),
		kgo.DialTimeout(cfg.Timeout), kgo.RequestTimeoutOverhead(cfg.Timeout), kgo.ProducerBatchMaxBytes(2<<20),
		kgo.MaxBufferedRecords(cfg.BatchSize), kgo.MaxBufferedBytes(16<<20), kgo.RequiredAcks(kgo.AllISRAcks()))
	if err != nil {
		return nil, fmt.Errorf("create Kafka producer: %w", err)
	}
	return &Producer{policy: policy, client: client, timeout: cfg.Timeout, tracer: traces.Tracer("tripgo/kafka"), duration: duration}, nil
}

func (p *Producer) Publish(ctx context.Context, message model.Message) error {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	ctx, span := p.tracer.Start(ctx, "publish", trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(attribute.String("messaging.destination.name", message.Topic)))
	defer span.End()
	message.Headers = append([]model.Header(nil), message.Headers...)
	propagation.TraceContext{}.Inject(ctx, &message)
	started := time.Now()
	err := p.policy.Do(ctx, "kafka.publish", retryable, func(ctx context.Context, attempt *retry.Attempt) error {
		attempt.Start(ctx, nil)
		return p.send(ctx, message)
	})
	p.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(attribute.String("messaging.destination.name", message.Topic)))
	if err != nil {
		span.SetStatus(codes.Error, "publish failed")
		return fmt.Errorf("publish Kafka record: %w", err)
	}
	return nil
}

func retryable(err error) bool {
	var netErr net.Error
	return kerr.IsRetriable(err) || errors.Is(err, kgo.ErrRecordTimeout) || errors.Is(err, kgo.ErrRecordRetries) ||
		errors.Is(err, kgo.ErrMaxBuffered) || errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
}

func (p *Producer) send(ctx context.Context, message model.Message) error {
	record := &kgo.Record{Topic: message.Topic, Key: message.Key, Value: message.Value}
	for _, header := range message.Headers {
		record.Headers = append(record.Headers, kgo.RecordHeader{Key: header.Key, Value: header.Value})
	}
	confirmed := make(chan error, 1)
	p.client.TryProduce(ctx, record, func(_ *kgo.Record, err error) { confirmed <- err })
	select {
	case err := <-confirmed:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Producer) Close() { p.client.Close() }
