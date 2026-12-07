package grpc

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	pb "github.com/l3ssthanthree/avito_labs/internal/generated/trip/v1"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/middleware"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip/addposition"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip/create"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip/finish"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip/get"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip/listpositions"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip/watch"
)

type Endpoints struct {
	Create *create.Handler
	Get    *get.Handler
	Finish *finish.Handler
	Add    *addposition.Handler
	List   *listpositions.Handler
	Watch  *watch.Handler
}

type server struct {
	pb.UnimplementedTripServiceServer
	endpoints Endpoints
}

func (s *server) CreateTrip(ctx context.Context, in *pb.CreateTripRequest) (*pb.Trip, error) {
	return s.endpoints.Create.CreateTrip(ctx, in)
}

func (s *server) GetTrip(ctx context.Context, in *pb.GetTripRequest) (*pb.Trip, error) {
	return s.endpoints.Get.GetTrip(ctx, in)
}

func (s *server) FinishTrip(ctx context.Context, in *pb.FinishTripRequest) (*pb.Trip, error) {
	return s.endpoints.Finish.FinishTrip(ctx, in)
}

func (s *server) AddPosition(ctx context.Context, in *pb.AddPositionRequest) (*pb.Position, error) {
	return s.endpoints.Add.AddPosition(ctx, in)
}

func (s *server) ListPositions(ctx context.Context, in *pb.ListPositionsRequest) (*pb.ListPositionsResponse, error) {
	return s.endpoints.List.ListPositions(ctx, in)
}

func (s *server) WatchTripPositions(in *pb.WatchTripPositionsRequest, stream grpc.ServerStreamingServer[pb.Position]) error {
	return s.endpoints.Watch.WatchTripPositions(in, stream)
}

func New(endpoints Endpoints, logger *slog.Logger, traces trace.TracerProvider, meter metric.Meter) (*grpc.Server, *Health, error) {
	interceptors, err := middleware.New(logger, meter)
	if err != nil {
		return nil, nil, err
	}
	rpc := grpc.NewServer(grpc.ChainUnaryInterceptor(interceptors.Unary), grpc.ChainStreamInterceptor(interceptors.Stream),
		grpc.StatsHandler(otelgrpc.NewServerHandler(otelgrpc.WithTracerProvider(traces), otelgrpc.WithPropagators(propagation.TraceContext{}))))
	pb.RegisterTripServiceServer(rpc, &server{endpoints: endpoints})
	checks := newHealth()
	healthpb.RegisterHealthServer(rpc, checks)
	checks.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	checks.SetServingStatus(pb.TripService_ServiceDesc.ServiceName, healthpb.HealthCheckResponse_SERVING)
	reflection.Register(rpc)
	return rpc, checks, nil
}
