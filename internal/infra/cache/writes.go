package cache

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
)

// Writes invalidates reads only after the underlying usecase commits.
type Writes struct {
	cache    *Cache
	creator  creator
	finisher finisher
	saver    saver
}

func NewWrites(c *Cache, create creator, finish finisher, save saver) *Writes {
	return &Writes{cache: c, creator: create, finisher: finish, saver: save}
}

func (w *Writes) Create(ctx context.Context, in domain.CreateInput, key *uuid.UUID) (domain.Trip, bool, error) {
	trip, replayed, err := w.creator.Create(ctx, in, key)
	if err == nil && !replayed {
		w.cache.invalidate(trip.ID)
	}
	return trip, replayed, err
}

func (w *Writes) CreateCommand(ctx context.Context, in domain.CreateInput, id uuid.UUID) (domain.Trip, bool, error) {
	trip, duplicate, err := w.creator.CreateCommand(ctx, in, id)
	if err == nil && !duplicate {
		w.cache.invalidate(trip.ID)
	}
	return trip, duplicate, err
}

func (w *Writes) Finish(ctx context.Context, id uuid.UUID) (domain.Trip, error) {
	trip, err := w.finisher.Finish(ctx, id)
	if err == nil {
		w.cache.invalidate(id)
	}
	return trip, err
}

func (w *Writes) Save(ctx context.Context, id uuid.UUID, in domain.PositionInput) (domain.Position, error) {
	position, err := w.saver.Save(ctx, id, in)
	if err == nil {
		w.cache.invalidate(id)
	}
	return position, err
}
