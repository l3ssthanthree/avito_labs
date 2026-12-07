package trip

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
	pb "github.com/l3ssthanthree/avito_labs/internal/generated/trip/v1"
)

func TestConversionBoundaryValues(t *testing.T) {
	t.Parallel()
	if _, err := CreateInput(nil); err == nil {
		t.Fatal("nil request accepted")
	}
	request := &pb.CreateTripRequest{UserId: uuid.NewString(), DriverId: uuid.NewString(), StartPoint: &pb.Coordinates{}, EndPoint: &pb.Coordinates{Latitude: -90, Longitude: 180}}
	input, err := CreateInput(request)
	if err != nil || input.Validate() != nil {
		t.Fatalf("zero coordinates or price rejected: %v", err)
	}
	for _, field := range []string{"user", "driver", "start", "end"} {
		bad := &pb.CreateTripRequest{UserId: request.UserId, DriverId: request.DriverId, StartPoint: request.StartPoint, EndPoint: request.EndPoint}
		switch field {
		case "user":
			bad.UserId = "x"
		case "driver":
			bad.DriverId = "x"
		case "start":
			bad.StartPoint = nil
		case "end":
			bad.EndPoint = nil
		}
		if _, err := CreateInput(bad); err == nil {
			t.Fatalf("%s accepted", field)
		}
	}
	if _, err := Time(nil); err == nil {
		t.Fatal("missing time accepted")
	}
	for _, stamp := range []*timestamppb.Timestamp{{Seconds: -62135596801}, {Seconds: 253402300800}, {Nanos: -1}, {Nanos: 1000000000}} {
		if _, err := Time(stamp); err == nil {
			t.Fatal("invalid timestamp accepted")
		}
	}
	for _, at := range []time.Time{{}, time.Unix(0, 0).UTC(), time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)} {
		converted, err := Time(timestamppb.New(at))
		if err != nil || !converted.Equal(at) {
			t.Fatalf("valid time changed: %v %v", at, err)
		}
	}
	input.StartPoint.Latitude = math.NaN()
	if input.Validate() == nil {
		t.Fatal("NaN reached domain unchecked")
	}
	input.StartPoint.Latitude = 0
	entity, err := domain.New(uuid.New(), input, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	view := ToProto(entity)
	if view.Status != pb.TripStatus_TRIP_STATUS_ACTIVE || view.FinishedAt != nil || view.LastPositionAt != nil || view.StartedAt.CheckValid() != nil {
		t.Fatal("nil or zero time conversion failed")
	}
	now := time.Now().UTC()
	if err := entity.Finish(now); err != nil {
		t.Fatal(err)
	}
	entity.LastPositionAt = &now
	view = ToProto(entity)
	if view.Status != pb.TripStatus_TRIP_STATUS_COMPLETED || !view.FinishedAt.AsTime().Equal(now) || !view.LastPositionAt.AsTime().Equal(now) {
		t.Fatal("completed conversion failed")
	}
	point := Position(domain.Position{ID: 1, TripID: entity.ID, PositionInput: domain.PositionInput{RecordedAt: time.Time{}}})
	if point.Id != 1 || point.RecordedAt.CheckValid() != nil {
		t.Fatal("position conversion failed")
	}
	for _, raw := range []string{"", "x", uuid.Nil.String()} {
		if _, err := ID(raw); err == nil {
			t.Fatal("invalid trip ID accepted")
		}
	}
}
