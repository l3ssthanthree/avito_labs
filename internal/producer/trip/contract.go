//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}

package trip

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
	"github.com/l3ssthanthree/avito_labs/internal/model"
)

type finisher interface {
	Finish(context.Context, uuid.UUID) (domain.Trip, error)
}
type publisher interface {
	Publish(context.Context, model.Message) error
}
