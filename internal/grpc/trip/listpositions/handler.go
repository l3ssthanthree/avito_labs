package listpositions

import (
	"context"

	pb "github.com/l3ssthanthree/avito_labs/internal/generated/trip/v1"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/domainerror"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip"
)

type Handler struct{ usecase reader }

func New(usecase reader) *Handler { return &Handler{usecase: usecase} }
func (h *Handler) ListPositions(ctx context.Context, in *pb.ListPositionsRequest) (*pb.ListPositionsResponse, error) {
	id, err := trip.ID(in.GetTripId())
	if err != nil {
		return nil, domainerror.Map(err)
	}
	entities, err := h.usecase.List(ctx, id)
	if err != nil {
		return nil, domainerror.Map(err)
	}
	out := &pb.ListPositionsResponse{Positions: make([]*pb.Position, 0, len(entities))}
	for _, entity := range entities {
		out.Positions = append(out.Positions, trip.Position(entity))
	}
	return out, nil
}
