package trip

import (
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
	pb "github.com/l3ssthanthree/avito_labs/internal/generated/trip/v1"
)

func ID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, &domain.ValidationError{Field: "trip_id", Reason: "must be a nonzero UUID"}
	}
	return id, nil
}

func Coordinates(in *pb.Coordinates, field string) (domain.Coordinates, error) {
	if in == nil {
		return domain.Coordinates{}, &domain.ValidationError{Field: field, Reason: "is required"}
	}
	return domain.Coordinates{Latitude: in.GetLatitude(), Longitude: in.GetLongitude()}, nil
}

func Time(in *timestamppb.Timestamp) (time.Time, error) {
	if in == nil {
		return time.Time{}, &domain.ValidationError{Field: "recorded_at", Reason: "is required"}
	}
	if err := in.CheckValid(); err != nil {
		return time.Time{}, &domain.ValidationError{Field: "recorded_at", Reason: "must be a valid timestamp"}
	}
	return in.AsTime(), nil
}

func CreateInput(in *pb.CreateTripRequest) (domain.CreateInput, error) {
	if in == nil {
		return domain.CreateInput{}, &domain.ValidationError{Field: "request", Reason: "is required"}
	}
	user, err := uuid.Parse(in.GetUserId())
	if err != nil {
		return domain.CreateInput{}, &domain.ValidationError{Field: "user_id", Reason: "must be a UUID"}
	}
	driver, err := uuid.Parse(in.GetDriverId())
	if err != nil {
		return domain.CreateInput{}, &domain.ValidationError{Field: "driver_id", Reason: "must be a UUID"}
	}
	start, err := Coordinates(in.GetStartPoint(), "start_point")
	if err != nil {
		return domain.CreateInput{}, err
	}
	end, err := Coordinates(in.GetEndPoint(), "end_point")
	if err != nil {
		return domain.CreateInput{}, err
	}
	return domain.CreateInput{UserID: user, DriverID: driver, StartPoint: start, EndPoint: end, Price: in.GetPrice()}, nil
}

func protoTime(in *time.Time) *timestamppb.Timestamp {
	if in == nil {
		return nil
	}
	return timestamppb.New(*in)
}

func ToProto(in domain.Trip) *pb.Trip {
	state := pb.TripStatus_TRIP_STATUS_UNSPECIFIED
	switch in.Status() {
	case domain.StatusActive:
		state = pb.TripStatus_TRIP_STATUS_ACTIVE
	case domain.StatusCompleted:
		state = pb.TripStatus_TRIP_STATUS_COMPLETED
	}
	return &pb.Trip{
		Id: in.ID.String(), UserId: in.UserID.String(), DriverId: in.DriverID.String(),
		StartPoint: &pb.Coordinates{Latitude: in.StartPoint.Latitude, Longitude: in.StartPoint.Longitude},
		EndPoint:   &pb.Coordinates{Latitude: in.EndPoint.Latitude, Longitude: in.EndPoint.Longitude},
		Price:      in.Price, Status: state, StartedAt: timestamppb.New(in.StartedAt),
		FinishedAt: protoTime(in.FinishedAt()), LastPositionAt: protoTime(in.LastPositionAt),
	}
}

func Position(in domain.Position) *pb.Position {
	return &pb.Position{
		Id: in.ID, TripId: in.TripID.String(),
		Coordinates: &pb.Coordinates{Latitude: in.Coordinates.Latitude, Longitude: in.Coordinates.Longitude},
		RecordedAt:  timestamppb.New(in.RecordedAt),
	}
}
