package telemetry

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
)

type CommandEvents struct {
	creator commandCreator
	logger  *slog.Logger
	created metric.Int64Counter
}

func NewCommandEvents(creator commandCreator, logger *slog.Logger, meter metric.Meter) (*CommandEvents, error) {
	created, err := meter.Int64Counter("tripgo.trips.created", metric.WithUnit("{trip}"))
	if err != nil {
		return nil, fmt.Errorf("create command trip counter: %w", err)
	}
	return &CommandEvents{creator: creator, logger: logger, created: created}, nil
}

func (e *CommandEvents) CreateCommand(ctx context.Context, input domain.CreateInput, id uuid.UUID) (domain.Trip, bool, error) {
	entity, duplicate, err := e.creator.CreateCommand(ctx, input, id)
	if err == nil && !duplicate {
		e.created.Add(ctx, 1)
		e.logger.InfoContext(ctx, "trip created", "trip_id", entity.ID)
	}
	return entity, duplicate, err
}
