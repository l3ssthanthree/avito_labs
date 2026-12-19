//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}

package cache

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
)

type (
	reader interface {
		Get(context.Context, uuid.UUID) (domain.Trip, error)
	}
	creator interface {
		Create(context.Context, domain.CreateInput, *uuid.UUID) (domain.Trip, bool, error)
		CreateCommand(context.Context, domain.CreateInput, uuid.UUID) (domain.Trip, bool, error)
	}
	finisher interface {
		Finish(context.Context, uuid.UUID) (domain.Trip, error)
	}
	saver interface {
		Save(context.Context, uuid.UUID, domain.PositionInput) (domain.Position, error)
	}
)
