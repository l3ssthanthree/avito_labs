//go:build integration

package trip_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
	"github.com/l3ssthanthree/avito_labs/internal/infra/postgres/transaction"
	repository "github.com/l3ssthanthree/avito_labs/internal/repository/trip"
	"github.com/l3ssthanthree/avito_labs/internal/usecase/trip/create"
)

func TestCommandConcurrentDuplicateAndRollback(t *testing.T) {
	t.Parallel()
	pool := isolatedPool(t)
	repo := repository.New(transaction.New(pool))
	creator := create.New(repo, transaction.New(pool), databaseTimeout, databaseTimeout)
	ctx, cancel := context.WithTimeout(t.Context(), databaseTimeout)
	defer cancel()
	input := newTrip(t).CreateInput
	id := uuid.New()
	type result struct {
		duplicate bool
		err       error
	}
	results := make(chan result, 2)
	var workers sync.WaitGroup
	for range 2 {
		workers.Go(func() { _, duplicate, err := creator.CreateCommand(ctx, input, id); results <- result{duplicate, err} })
	}
	workers.Wait()
	close(results)
	duplicates := 0
	for result := range results {
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.duplicate {
			duplicates++
		}
	}
	if duplicates != 1 {
		t.Fatalf("got %d duplicates", duplicates)
	}
	var trips, commands, history int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM trips),(SELECT count(*) FROM processed_commands),(SELECT count(*) FROM trip_status_history)`).Scan(&trips, &commands, &history); err != nil {
		t.Fatal(err)
	}
	if trips != 1 || commands != 1 || history != 1 {
		t.Fatalf("not atomic: %d trips %d commands %d history", trips, commands, history)
	}
	failedID := uuid.New()
	if _, _, err := creator.CreateCommand(ctx, input, failedID); !errors.Is(err, domain.ErrDriverBusy) {
		t.Fatalf("want driver conflict: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM processed_commands WHERE command_id=$1)`, failedID).Scan(&exists); err != nil || exists {
		t.Fatalf("failed command reserved: %v %v", exists, err)
	}
	input.DriverID = uuid.New()
	if _, duplicate, err := creator.CreateCommand(ctx, input, failedID); err != nil || duplicate {
		t.Fatalf("rollback did not free command ID: %v %v", duplicate, err)
	}
}
