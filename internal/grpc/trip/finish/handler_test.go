package finish

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
	pb "github.com/l3ssthanthree/avito_labs/internal/generated/trip/v1"
)

func TestFinishTripResults(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		code codes.Code
	}{
		{nil, codes.OK},
		{&domain.ValidationError{Field: "input", Reason: "invalid"}, codes.InvalidArgument},
		{domain.ErrTripNotFound, codes.NotFound},
		{domain.ErrTripCompleted, codes.FailedPrecondition},
		{domain.ErrDriverBusy, codes.AlreadyExists},
		{errors.New("private SQL failure"), codes.Internal},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			t.Parallel()
			usecase := NewMockfinisher(gomock.NewController(t))
			usecase.EXPECT().Finish(gomock.Any(), gomock.Any()).Return(domain.Trip{}, tc.err)
			response, err := New(usecase).FinishTrip(t.Context(), &pb.FinishTripRequest{TripId: uuid.NewString()})
			if status.Code(err) != tc.code {
				t.Fatalf("wrong code: %v", err)
			}
			if tc.err == nil && response == nil {
				t.Fatal("missing successful response")
			}
		})
	}
}

func TestFinishTripNilRequest(t *testing.T) {
	t.Parallel()
	usecase := NewMockfinisher(gomock.NewController(t))
	if _, err := New(usecase).FinishTrip(t.Context(), nil); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("nil request: %v", err)
	}
}
