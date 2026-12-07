//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}

package kafka

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/l3ssthanthree/avito_labs/internal/model"
)

type handler interface {
	Handle(context.Context, model.Message) error
}

type producerClient interface {
	TryProduce(context.Context, *kgo.Record, func(*kgo.Record, error))
	Close()
}
type consumerClient interface {
	PollRecords(context.Context, int) kgo.Fetches
	CommitRecords(context.Context, ...*kgo.Record) error
	SetOffsets(map[string]map[int32]kgo.EpochOffset)
	AllowRebalance()
	CloseAllowingRebalance()
}
