package finish

import (
	"context"

	pb "github.com/l3ssthanthree/avito_labs/internal/generated/trip/v1"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/domainerror"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip"
)

type Handler struct{ usecase finisher }

func New(usecase finisher) *Handler { return &Handler{usecase: usecase} }
func (h *Handler) FinishTrip(ctx context.Context, in *pb.FinishTripRequest) (*pb.Trip, error) {
	id, err := trip.ID(in.GetTripId())
	if err != nil {
		return nil, domainerror.Map(err)
	}
	entity, err := h.usecase.Finish(ctx, id)
	if err != nil {
		return nil, domainerror.Map(err)
	}
	return trip.ToProto(entity), nil
}
