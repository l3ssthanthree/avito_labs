package trip

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
)

func (r *Repository) ReserveCommand(ctx context.Context, commandID, tripID uuid.UUID) (bool, error) {
	result, err := r.database.Exec(ctx, `INSERT INTO processed_commands(command_id, trip_id)
		VALUES ($1, $2) ON CONFLICT (command_id) DO NOTHING`, commandID, tripID)
	if err != nil {
		return false, fmt.Errorf("reserve create trip command: %w", err)
	}
	return result.RowsAffected() == 1, nil
}

func (r *Repository) GetCommandTrip(ctx context.Context, commandID uuid.UUID) (domain.Trip, error) {
	var id uuid.UUID
	if err := r.database.QueryRow(ctx, `SELECT trip_id FROM processed_commands WHERE command_id=$1`, commandID).Scan(&id); err != nil {
		return domain.Trip{}, fmt.Errorf("get processed command trip: %w", err)
	}
	return r.Get(ctx, id)
}
