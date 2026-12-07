package push

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/l3ssthanthree/avito_labs/internal/generated/push/v1"
)

func TestPushContractCodesAndDeadline(t *testing.T) {
	t.Parallel()
	for _, code := range []codes.Code{codes.OK, codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted, codes.InvalidArgument} {
		t.Run(code.String(), func(t *testing.T) {
			t.Parallel()
			client := NewMockpushClient(gomock.NewController(t))
			duration, err := noop.NewMeterProvider().Meter("test").Float64Histogram("rpc.client.duration")
			if err != nil {
				t.Fatal(err)
			}
			gateway := &Gateway{client: client, timeout: time.Second, duration: duration}
			tripID, driverID := uuid.New(), uuid.New()
			client.EXPECT().SendPush(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, req *pb.SendPushRequest, _ ...grpc.CallOption) (*pb.SendPushResponse, error) {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > gateway.timeout {
					t.Fatal("missing outgoing deadline")
				}
				if _, err := uuid.Parse(req.GetRequestId()); err != nil {
					t.Fatal(err)
				}
				if req.GetRecipientId() != driverID.String() || req.GetData()["trip_id"] != tripID.String() || req.GetKind() != pb.PushKind_PUSH_KIND_REQUEST_POSITION {
					t.Fatalf("wrong push: %+v", req)
				}
				return &pb.SendPushResponse{}, status.Error(code, "stub failure")
			})
			err = gateway.RequestPosition(t.Context(), tripID, driverID)
			if status.Code(err) != code {
				t.Fatalf("lost gRPC code: %v", err)
			}
			if code != codes.OK && !strings.Contains(err.Error(), code.String()) {
				t.Fatal("missing diagnostic code")
			}
		})
	}
}
