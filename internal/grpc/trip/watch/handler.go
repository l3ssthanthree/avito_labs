package watch

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
	pb "github.com/l3ssthanthree/avito_labs/internal/generated/trip/v1"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/domainerror"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip"
)

type Handler struct {
	getter        getter
	subscriptions subscriptions
	drainTimeout  time.Duration
}

func New(getter getter, subscriptions subscriptions, drainTimeout time.Duration) *Handler {
	return &Handler{getter: getter, subscriptions: subscriptions, drainTimeout: drainTimeout}
}

func (h *Handler) WatchTripPositions(in *pb.WatchTripPositionsRequest, stream positionStream) error {
	id, err := trip.ID(in.GetTripId())
	if err != nil {
		return domainerror.Map(err)
	}
	positions, end, unsubscribe := h.subscriptions.Subscribe(id)
	defer unsubscribe()
	entity, err := h.getter.Get(stream.Context(), id)
	if err != nil {
		return domainerror.Map(err)
	}
	if entity.Status() == domain.StatusCompleted {
		return nil
	}
	if err := stream.SendHeader(nil); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	sends := make(chan error, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case position, ok := <-positions:
				if !ok {
					sends <- nil
					return
				}
				if err := stream.Send(trip.Position(position)); err != nil {
					sends <- err
					return
				}
			}
		}
	}()
	select {
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	case err := <-sends:
		return err
	case err := <-end:
		if err == nil {
			timer := time.NewTimer(h.drainTimeout)
			defer timer.Stop()
			select {
			case sendErr := <-sends:
				return sendErr
			case <-ctx.Done():
				return status.FromContextError(ctx.Err()).Err()
			case <-timer.C:
				return status.Error(codes.DeadlineExceeded, "position stream drain timed out")
			}
		}
		if errors.Is(err, context.Canceled) {
			return status.Error(codes.Unavailable, "service is stopping")
		}
		return status.Error(codes.ResourceExhausted, "position subscriber buffer full")
	}
}
