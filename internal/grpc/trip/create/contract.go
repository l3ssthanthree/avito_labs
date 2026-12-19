//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}

package create

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
)

type creator interface {
	Create(context.Context, domain.CreateInput, *uuid.UUID) (domain.Trip, bool, error)
}
