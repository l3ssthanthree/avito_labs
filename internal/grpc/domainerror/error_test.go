package domainerror

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
)

func TestMappingAndNoDetailsLeak(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		code codes.Code
	}{
		{nil, codes.OK},
		{&domain.ValidationError{Field: "price", Reason: "invalid"}, codes.InvalidArgument},
		{domain.ErrTripNotFound, codes.NotFound},
		{domain.ErrTripCompleted, codes.FailedPrecondition},
		{domain.ErrDriverBusy, codes.AlreadyExists},
		{domain.ErrIdempotencyConflict, codes.AlreadyExists},
		{context.Canceled, codes.Internal},
		{context.DeadlineExceeded, codes.Internal},
		{errors.New("SELECT secret FROM private_table"), codes.Internal},
	} {
		err := tc.err
		if err != nil {
			err = fmt.Errorf("wrapped: %w", err)
		}
		mapped := Map(err)
		if status.Code(mapped) != tc.code {
			t.Fatalf("%v mapped to %v", tc.err, mapped)
		}
		if tc.code == codes.Internal && strings.Contains(status.Convert(mapped).Message(), "SELECT") {
			t.Fatal("SQL leaked to client")
		}
		if err != nil && !errors.Is(mapped, tc.err) {
			t.Fatal("error cause lost")
		}
	}
}
