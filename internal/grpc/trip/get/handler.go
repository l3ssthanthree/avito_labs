package get

import (
	"context"

	pb "github.com/l3ssthanthree/avito_labs/internal/generated/trip/v1"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/domainerror"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip"
)

type Handler struct{ usecase getter }

func New(usecase getter) *Handler { return &Handler{usecase: usecase} }
func (h *Handler) GetTrip(ctx context.Context, in *pb.GetTripRequest) (*pb.Trip, error) {
	id, err := trip.ID(in.GetTripId())
	if err != nil {
		return nil, domainerror.Map(err)
	}
	entity, err := h.usecase.Get(ctx, id)
	if err != nil {
		return nil, domainerror.Map(err)
	}
	return trip.ToProto(entity), nil
}
