package positions

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func TestFanoutSlowSubscriberAndFinish(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	saver, finisher := NewMocksaver(ctrl), NewMockfinisher(ctrl)
	hub := New(saver, finisher, 1)
	id := uuid.New()
	fast, fastEnd, cancelFast := hub.Subscribe(id)
	defer cancelFast()
	_, slowEnd, cancelSlow := hub.Subscribe(id)
	defer cancelSlow()
	for i := int64(1); i <= 2; i++ {
		position := domain.Position{ID: i, TripID: id}
		saver.EXPECT().Save(gomock.Any(), id, gomock.Any()).Return(position, nil)
		if saved, err := hub.Save(t.Context(), id, domain.PositionInput{}); err != nil || saved.ID != i {
			t.Fatal(err)
		}
		if (<-fast).ID != i {
			t.Fatal("fast subscriber missed position")
		}
	}
	if !errors.Is(<-slowEnd, errSlowSubscriber) {
		t.Fatal("slow subscriber was not disconnected")
	}
	finisher.EXPECT().Finish(gomock.Any(), id).Return(domain.Trip{ID: id}, nil)
	if finished, err := hub.Finish(t.Context(), id); err != nil || finished.ID != id {
		t.Fatal(err)
	}
	if err := <-fastEnd; err != nil {
		t.Fatal(err)
	}
	if _, ok := <-fast; ok {
		t.Fatal("position channel is still open")
	}
	if len(hub.subscribers) != 0 {
		t.Fatal("subscriber memory retained")
	}
	hub.Close()
	hub.Close()
	_, end, cancel := hub.Subscribe(uuid.New())
	defer cancel()
	if !errors.Is(<-end, context.Canceled) {
		t.Fatal("subscription accepted after shutdown")
	}
}

func TestCanceledWaitAndFailedSaveDoNotPublish(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	saver, finisher := NewMocksaver(ctrl), NewMockfinisher(ctrl)
	hub := New(saver, finisher, 1)
	id := uuid.New()
	points, _, unsubscribe := hub.Subscribe(id)
	defer unsubscribe()
	saver.EXPECT().Save(gomock.Any(), id, gomock.Any()).Return(domain.Position{}, domain.ErrTripCompleted)
	if _, err := hub.Save(t.Context(), id, domain.PositionInput{}); !errors.Is(err, domain.ErrTripCompleted) {
		t.Fatal(err)
	}
	select {
	case <-points:
		t.Fatal("uncommitted coordinate published")
	default:
	}
	unlock, err := hub.lock(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := hub.Finish(ctx, id); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled operation stuck behind another request")
	}
}
