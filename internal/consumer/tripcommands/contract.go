//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}

package tripcommands

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
	"github.com/l3ssthanthree/avito_labs/internal/model"
)

type creator interface {
	CreateCommand(context.Context, domain.CreateInput, uuid.UUID) (domain.Trip, bool, error)
}
type publisher interface {
	Publish(context.Context, model.Message) error
}
