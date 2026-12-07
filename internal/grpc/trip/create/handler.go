package create

import (
	"context"

	pb "github.com/l3ssthanthree/avito_labs/internal/generated/trip/v1"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/domainerror"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip"
)

type Handler struct{ usecase creator }

func New(usecase creator) *Handler { return &Handler{usecase: usecase} }
func (h *Handler) CreateTrip(ctx context.Context, in *pb.CreateTripRequest) (*pb.Trip, error) {
	input, err := trip.CreateInput(in)
	if err != nil {
		return nil, domainerror.Map(err)
	}
	entity, _, err := h.usecase.Create(ctx, input, nil)
	if err != nil {
		return nil, domainerror.Map(err)
	}
	return trip.ToProto(entity), nil
}
