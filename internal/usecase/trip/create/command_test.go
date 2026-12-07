package create_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
	"github.com/l3ssthanthree/avito_labs/internal/usecase/trip/create"
)

func TestCreateCommandReservesInsideTransaction(t *testing.T) {
	const duplicateCase = "duplicate"
	type transactionKey struct{}
	t.Parallel()
	for _, kind := range []string{"created", duplicateCase, "reservation_error", "create_error"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			repo, tx := NewMocktripRepository(ctrl), NewMocktxManager(ctrl)
			id := uuid.New()
			ctx := context.WithValue(t.Context(), transactionKey{}, "transaction")
			tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, fn func(context.Context) error) error { return fn(ctx) })
			var reserveErr, errorCreate error
			if kind == "reservation_error" {
				reserveErr = errors.New("database failure")
			}
			if kind == "create_error" {
				errorCreate = domain.ErrDriverBusy
			}
			repo.EXPECT().ReserveCommand(ctx, id, gomock.Any()).Return(kind != duplicateCase, reserveErr)
			if kind == duplicateCase {
				repo.EXPECT().GetCommandTrip(ctx, id).Return(domain.Trip{ID: uuid.New()}, nil)
			}
			if kind == "created" || kind == "create_error" {
				repo.EXPECT().Create(ctx, gomock.Any()).Return(errorCreate)
			}
			if kind == "created" {
				repo.EXPECT().AddStatusHistory(ctx, gomock.Any(), nil, domain.StatusActive, nil).Return(nil)
			}
			creator := create.New(repo, tx, time.Second, time.Hour)
			_, duplicate, err := creator.CreateCommand(t.Context(), domain.CreateInput{UserID: uuid.New(), DriverID: uuid.New()}, id)
			if (err != nil) != (reserveErr != nil || errorCreate != nil) || duplicate != (kind == duplicateCase) {
				t.Fatalf("unexpected result %v %v", duplicate, err)
			}
		})
	}
}

func TestCreateCommandRejectsNilID(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	creator := create.New(NewMocktripRepository(ctrl), NewMocktxManager(ctrl), time.Second, time.Hour)
	if _, _, err := creator.CreateCommand(t.Context(), domain.CreateInput{}, uuid.Nil); err == nil {
		t.Fatal("zero command ID accepted")
	}
}
