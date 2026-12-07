//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}

package watch

import (
	"context"

	"github.com/google/uuid"
	"google.golang.org/grpc/metadata"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
	pb "github.com/l3ssthanthree/avito_labs/internal/generated/trip/v1"
)

type getter interface {
	Get(context.Context, uuid.UUID) (domain.Trip, error)
}
type subscriptions interface {
	Subscribe(uuid.UUID) (<-chan domain.Position, <-chan error, func())
}

type positionStream interface {
	Context() context.Context
	Send(*pb.Position) error
	SetHeader(metadata.MD) error
	SendHeader(metadata.MD) error
	SetTrailer(metadata.MD)
	SendMsg(any) error
	RecvMsg(any) error
}
