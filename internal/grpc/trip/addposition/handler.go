package addposition

import (
	"context"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
	pb "github.com/l3ssthanthree/avito_labs/internal/generated/trip/v1"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/domainerror"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip"
)

type Handler struct{ usecase saver }

func New(usecase saver) *Handler { return &Handler{usecase: usecase} }
func (h *Handler) AddPosition(ctx context.Context, in *pb.AddPositionRequest) (*pb.Position, error) {
	id, err := trip.ID(in.GetTripId())
	if err != nil {
		return nil, domainerror.Map(err)
	}
	coords, err := trip.Coordinates(in.GetCoordinates(), "coordinates")
	if err != nil {
		return nil, domainerror.Map(err)
	}
	at, err := trip.Time(in.GetRecordedAt())
	if err != nil {
		return nil, domainerror.Map(err)
	}
	entity, err := h.usecase.Save(ctx, id, domain.PositionInput{Coordinates: coords, RecordedAt: at})
	if err != nil {
		return nil, domainerror.Map(err)
	}
	return trip.Position(entity), nil
}
