package trip

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
	"github.com/l3ssthanthree/avito_labs/internal/model"
)

type Producer struct {
	finisher  finisher
	publisher publisher
	topic     string
	logger    *slog.Logger
	count     metric.Int64Counter
}

type completedEvent struct {
	EventID    uuid.UUID  `json:"event_id"`
	EventType  string     `json:"event_type"`
	TripID     uuid.UUID  `json:"trip_id"`
	UserID     uuid.UUID  `json:"user_id"`
	DriverID   uuid.UUID  `json:"driver_id"`
	Price      int64      `json:"price"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	OccurredAt time.Time  `json:"occurred_at"`
}

func New(finisher finisher, publisher publisher, topic string, logger *slog.Logger, meter metric.Meter) (*Producer, error) {
	count, err := meter.Int64Counter("tripgo.events.published", metric.WithUnit("{event}"))
	if err != nil {
		return nil, fmt.Errorf("create published events counter: %w", err)
	}
	return &Producer{finisher: finisher, publisher: publisher, topic: topic, logger: logger, count: count}, nil
}

func (p *Producer) Finish(ctx context.Context, id uuid.UUID) (domain.Trip, error) {
	entity, err := p.finisher.Finish(ctx, id)
	if err != nil {
		return domain.Trip{}, err
	}
	event := completedEvent{
		EventID: uuid.New(), EventType: "trip.completed", TripID: entity.ID,
		UserID: entity.UserID, DriverID: entity.DriverID, Price: entity.Price, StartedAt: entity.StartedAt.UTC(),
		FinishedAt: entity.FinishedAt(), OccurredAt: time.Now().UTC(),
	}
	if event.FinishedAt != nil {
		at := event.FinishedAt.UTC()
		event.FinishedAt = &at
	}
	body, err := json.Marshal(event)
	if err == nil {
		message := model.Message{Topic: p.topic, Key: []byte(entity.ID.String()), Value: body}
		message.Set("event_type", event.EventType)
		message.Set("event_id", event.EventID.String())
		message.Set("content-type", "application/json")
		err = p.publisher.Publish(ctx, message)
	}
	result := "ok"
	if err != nil {
		result = "error"
		p.logger.ErrorContext(ctx, "trip completed event lost", "event_id", event.EventID, "trip_id", id, "error", err)
	}
	p.count.Add(ctx, 1, metric.WithAttributes(attribute.String("event_type", event.EventType), attribute.String("result", result)))
	return entity, nil
}
