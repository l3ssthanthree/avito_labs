//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}

package push

import (
	"context"

	"google.golang.org/grpc"

	pb "github.com/l3ssthanthree/avito_labs/internal/generated/push/v1"
)

type pushClient interface {
	SendPush(context.Context, *pb.SendPushRequest, ...grpc.CallOption) (*pb.SendPushResponse, error)
}
