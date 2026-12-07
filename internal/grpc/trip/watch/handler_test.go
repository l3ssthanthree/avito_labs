package watch

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
	pb "github.com/l3ssthanthree/avito_labs/internal/generated/trip/v1"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func TestWatchDeliveryAndTermination(t *testing.T) {
	const notFoundCase = "not_found"
	t.Parallel()
	for _, kind := range []string{"finish", "slow", "cancel", "shutdown", "completed", notFoundCase} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			getter, subscriptions, stream := NewMockgetter(ctrl), NewMocksubscriptions(ctrl), NewMockpositionStream(ctrl)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stream.EXPECT().Context().Return(ctx).AnyTimes()
			id := uuid.New()
			points, end := make(chan domain.Position, 1), make(chan error, 1)
			unsubscribed := false
			subscriptions.EXPECT().Subscribe(id).Return((<-chan domain.Position)(points), (<-chan error)(end), func() { unsubscribed = true })
			entity := domain.Restore(id, domain.CreateInput{}, time.Now(), domain.StatusActive, nil)
			var getErr error
			if kind == "completed" {
				entity = domain.Restore(id, domain.CreateInput{}, time.Now(), domain.StatusCompleted, nil)
			}
			if kind == notFoundCase {
				getErr = domain.ErrTripNotFound
			}
			getter.EXPECT().Get(gomock.Any(), id).Return(entity, getErr)
			if kind != "completed" && kind != notFoundCase {
				stream.EXPECT().SendHeader(gomock.Any()).Return(nil)
				points <- domain.Position{ID: 1, TripID: id}
				stream.EXPECT().Send(gomock.Any()).DoAndReturn(func(position *pb.Position) error {
					if position.Id != 1 {
						t.Error("incorrect position sent")
					}
					switch kind {
					case "finish":
						close(points)
						end <- nil
					case "slow":
						end <- errors.New("buffer full")
					case "shutdown":
						end <- context.Canceled
					case "cancel":
						cancel()
					}
					return nil
				})
			}
			err := New(getter, subscriptions, time.Second).WatchTripPositions(&pb.WatchTripPositionsRequest{TripId: id.String()}, stream)
			want := codes.OK
			switch kind {
			case "slow":
				want = codes.ResourceExhausted
			case "cancel":
				want = codes.Canceled
			case "shutdown":
				want = codes.Unavailable
			case notFoundCase:
				want = codes.NotFound
			}
			if status.Code(err) != want || !unsubscribed {
				t.Fatalf("watch result %v, unsubscribe %v", err, unsubscribed)
			}
		})
	}
}

func TestWatchDrainsQueuedPositionsOnFinish(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	getter, subscriptions, stream := NewMockgetter(ctrl), NewMocksubscriptions(ctrl), NewMockpositionStream(ctrl)
	id := uuid.New()
	points, end := make(chan domain.Position, 2), make(chan error, 1)
	points <- domain.Position{ID: 1, TripID: id}
	points <- domain.Position{ID: 2, TripID: id}
	close(points)
	end <- nil
	subscriptions.EXPECT().Subscribe(id).Return((<-chan domain.Position)(points), (<-chan error)(end), func() {})
	stream.EXPECT().Context().Return(t.Context()).AnyTimes()
	stream.EXPECT().SendHeader(gomock.Any()).Return(nil)
	getter.EXPECT().Get(gomock.Any(), id).Return(domain.Restore(id, domain.CreateInput{}, time.Now(), domain.StatusActive, nil), nil)
	var sent []int64
	stream.EXPECT().Send(gomock.Any()).DoAndReturn(func(position *pb.Position) error {
		sent = append(sent, position.GetId())
		return nil
	}).Times(2)
	if err := New(getter, subscriptions, time.Second).WatchTripPositions(&pb.WatchTripPositionsRequest{TripId: id.String()}, stream); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent[0] != 1 || sent[1] != 2 {
		t.Fatalf("queued positions sent out of order: %v", sent)
	}
}

func TestWatchFinishTimesOutIfSendIsBlocked(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctrl := gomock.NewController(t)
		getter, subscriptions, stream := NewMockgetter(ctrl), NewMocksubscriptions(ctrl), NewMockpositionStream(ctrl)
		id := uuid.New()
		points, end := make(chan domain.Position, 1), make(chan error, 1)
		points <- domain.Position{ID: 1, TripID: id}
		subscriptions.EXPECT().Subscribe(id).Return((<-chan domain.Position)(points), (<-chan error)(end), func() {})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stream.EXPECT().Context().Return(ctx).AnyTimes()
		stream.EXPECT().SendHeader(gomock.Any()).Return(nil)
		getter.EXPECT().Get(gomock.Any(), id).Return(domain.Restore(id, domain.CreateInput{}, time.Now(), domain.StatusActive, nil), nil)
		stream.EXPECT().Send(gomock.Any()).DoAndReturn(func(*pb.Position) error {
			close(points)
			end <- nil
			<-ctx.Done()
			return ctx.Err()
		})
		start := time.Now()
		err := New(getter, subscriptions, time.Second).WatchTripPositions(&pb.WatchTripPositionsRequest{TripId: id.String()}, stream)
		if status.Code(err) != codes.DeadlineExceeded || time.Since(start) != time.Second {
			t.Fatalf("blocked stream did not respect finish deadline: %v", err)
		}
	})
}
