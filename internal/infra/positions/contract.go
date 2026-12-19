//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}

package positions

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
)

type saver interface {
	Save(context.Context, uuid.UUID, domain.PositionInput) (domain.Position, error)
}
type finisher interface {
	Finish(context.Context, uuid.UUID) (domain.Trip, error)
}
