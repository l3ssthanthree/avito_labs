package tripcommands

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/l3ssthanthree/avito_labs/internal/model"
)

type Handler struct {
	creator   creator
	publisher publisher
	dlq       string
	logger    *slog.Logger
	tracer    trace.Tracer
	consumed  metric.Int64Counter
}

func New(creator creator, publisher publisher, dlq string, logger *slog.Logger, traces trace.TracerProvider, meter metric.Meter) (*Handler, error) {
	consumed, err := meter.Int64Counter("tripgo.commands.consumed", metric.WithUnit("{command}"))
	if err != nil {
		return nil, fmt.Errorf("create consumed commands counter: %w", err)
	}
	return &Handler{creator: creator, publisher: publisher, dlq: dlq, logger: logger, tracer: traces.Tracer("tripgo/consumer"), consumed: consumed}, nil
}

func (h *Handler) Handle(ctx context.Context, message model.Message) error {
	ctx = propagation.TraceContext{}.Extract(ctx, &message)
	ctx, span := h.tracer.Start(ctx, "consume", trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(attribute.String("messaging.destination.name", message.Topic)))
	defer span.End()
	cmd, input, err := decode(message.Value)
	reason := "invalid_command"
	result := "ok"
	if err == nil {
		reason = "processing_error"
		_, duplicate, createErr := h.creator.CreateCommand(ctx, input, cmd.ID)
		err = createErr
		if duplicate {
			result = "duplicate"
		}
	}
	if err != nil {
		span.SetStatus(codes.Error, reason)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		message.Headers = append([]model.Header(nil), message.Headers...)
		message.Set("dlq.reason", reason)
		description := "create trip command processing failed"
		if reason == "invalid_command" {
			description = invalidCommandDescription(err)
		}
		message.Set("dlq.error", description)
		message.Set("dlq.original_topic", message.Topic)
		message.Set("dlq.original_partition", strconv.FormatInt(int64(message.Partition), 10))
		message.Set("dlq.original_offset", strconv.FormatInt(message.Offset, 10))
		message.Set("dlq.occurred_at", time.Now().UTC().Format(time.RFC3339Nano))
		message.Topic = h.dlq
		if publishErr := h.publisher.Publish(ctx, message); publishErr != nil {
			return fmt.Errorf("publish command to DLQ: %w", publishErr)
		}
		h.logger.ErrorContext(ctx, "command sent to DLQ", "reason", reason, "partition", message.Partition, "offset", message.Offset, "error", description)
		result = "dlq"
	}
	h.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	return nil
}
