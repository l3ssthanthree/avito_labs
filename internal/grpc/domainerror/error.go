package domainerror

import (
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
)

type mappedError struct {
	source   error
	response *status.Status
}

func (e *mappedError) Error() string              { return e.source.Error() }
func (e *mappedError) Unwrap() error              { return e.source }
func (e *mappedError) GRPCStatus() *status.Status { return e.response }

func Map(err error) error {
	if err == nil {
		return nil
	}
	code, message := codes.Internal, "internal server error"
	var validation *domain.ValidationError
	switch {
	case errors.As(err, &validation):
		code, message = codes.InvalidArgument, validation.Error()
	case errors.Is(err, domain.ErrTripNotFound):
		code, message = codes.NotFound, domain.ErrTripNotFound.Error()
	case errors.Is(err, domain.ErrTripCompleted):
		code, message = codes.FailedPrecondition, domain.ErrTripCompleted.Error()
	case errors.Is(err, domain.ErrDriverBusy):
		code, message = codes.AlreadyExists, domain.ErrDriverBusy.Error()
	case errors.Is(err, domain.ErrIdempotencyConflict):
		code, message = codes.AlreadyExists, domain.ErrIdempotencyConflict.Error()
	}
	return &mappedError{source: err, response: status.New(code, message)}
}
