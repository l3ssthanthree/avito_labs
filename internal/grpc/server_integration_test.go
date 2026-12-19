//go:build integration

package grpc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/l3ssthanthree/avito_labs/internal/config"
	"github.com/l3ssthanthree/avito_labs/internal/container"
	pb "github.com/l3ssthanthree/avito_labs/internal/generated/trip/v1"
	"github.com/l3ssthanthree/avito_labs/internal/infra/kafka"
	"github.com/l3ssthanthree/avito_labs/internal/infra/retry"
	"github.com/l3ssthanthree/avito_labs/internal/infra/telemetry"
	"github.com/l3ssthanthree/avito_labs/internal/model"
)

type environment struct {
	pool   *pgxpool.Pool
	broker *kgo.Client
	admin  *kadm.Client
	cfg    config.Config
	client pb.TripServiceClient
	health healthpb.HealthClient
	stop   func()
	base   string
}

func startEnvironment(t *testing.T) *environment {
	t.Helper()
	baseline := goleak.IgnoreCurrent()
	t.Cleanup(func() { goleak.VerifyNone(t, baseline) })
	if os.Getenv("BROKER_BROKERS") == "" {
		t.Skip("BROKER_BROKERS required")
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, cfg.Database.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	schema := "lab4_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := pool.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
		defer cancel()
		if _, err := pool.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`); err != nil {
			t.Error(err)
		}
	})
	databaseURL, err := url.Parse(cfg.Database.URL)
	if err != nil {
		t.Fatal(err)
	}
	query := databaseURL.Query()
	query.Set("search_path", schema)
	databaseURL.RawQuery = query.Encode()
	cfg.Database.URL = databaseURL.String()
	isolated, err := pgxpool.New(ctx, cfg.Database.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(isolated.Close)
	provider, err := goose.NewProvider(goose.DialectPostgres, stdlib.OpenDBFromPool(isolated), os.DirFS("../../migrations"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if err := provider.Close(); err != nil {
		t.Fatal(err)
	}
	broker, err := kgo.NewClient(kgo.SeedBrokers(cfg.Broker.Brokers...), kgo.DialTimeout(cfg.Broker.Timeout),
		kgo.RequestTimeoutOverhead(cfg.Broker.Timeout), kgo.ProducerBatchMaxBytes(2<<20))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(broker.Close)
	admin := kadm.NewClient(broker)
	cfg.Broker.EventsTopic, cfg.Broker.CommandsTopic, cfg.Broker.DLQTopic = schema+".events", schema+".commands", schema+".dlq"
	cfg.Broker.Group = schema
	responses, err := admin.CreateTopics(ctx, 3, 1, nil, cfg.Broker.EventsTopic, cfg.Broker.CommandsTopic, cfg.Broker.DLQTopic)
	if err != nil || responses.Error() != nil {
		t.Fatalf("create test topics: %v %v", err, responses.Error())
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
		defer cancel()
		if _, err := admin.DeleteTopics(ctx, cfg.Broker.EventsTopic, cfg.Broker.CommandsTopic, cfg.Broker.DLQTopic); err != nil {
			t.Error(err)
		}
	})
	app, err := container.New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
		defer cancel()
		if err := app.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	var lc net.ListenConfig
	httpListener, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rpcListener, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		_ = httpListener.Close()
		t.Fatal(err)
	}
	app.Start(t.Context())
	go func() { _ = app.Server.Serve(httpListener) }()
	go func() { _ = app.RPC.Serve(rpcListener) }()
	connection, err := grpc.NewClient(rpcListener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	health := healthpb.NewHealthClient(connection)
	check, err := health.Check(ctx, &healthpb.HealthCheckRequest{Service: pb.TripService_ServiceDesc.ServiceName})
	if err != nil || check.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("gRPC health: %v %v", check, err)
	}
	return &environment{
		pool: isolated, broker: broker, admin: admin, cfg: cfg,
		client: pb.NewTripServiceClient(connection), health: health, stop: stop,
		base: "http://" + httpListener.Addr().String(),
	}
}

func httpCall(t *testing.T, ctx context.Context, method, address, body string, want int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, address, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	data, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != want {
		t.Fatalf("HTTP %s: %d %s %v", method, response.StatusCode, data, err)
	}
	return data
}

func eventually(t *testing.T, ctx context.Context, check func() bool) {
	t.Helper()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for !check() {
		select {
		case <-ctx.Done():
			t.Fatal("condition not reached", ctx.Err())
		case <-ticker.C:
		}
	}
}

func readRecord(t *testing.T, ctx context.Context, brokers []string, topic string) *kgo.Record {
	t.Helper()
	reader, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumeTopics(topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for {
		fetches := reader.PollRecords(ctx, 1)
		if err := fetches.Err(); err != nil {
			t.Fatal(err)
		}
		if records := fetches.Records(); len(records) > 0 {
			return records[0]
		}
	}
}

func TestHTTPGRPCKafkaAndStreaming(t *testing.T) {
	env := startEnvironment(t)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	entity, err := env.client.CreateTrip(ctx, &pb.CreateTripRequest{UserId: uuid.NewString(), DriverId: uuid.NewString(), StartPoint: &pb.Coordinates{}, EndPoint: &pb.Coordinates{}, Price: 0})
	if err != nil {
		t.Fatal(err)
	}
	var httpTrip map[string]any
	if err := json.Unmarshal(httpCall(t, ctx, http.MethodGet, env.base+"/api/v1/trips/"+entity.Id, "", 200), &httpTrip); err != nil {
		t.Fatal(err)
	}
	if httpTrip["id"] != entity.Id || httpTrip["driver_id"] != entity.DriverId {
		t.Fatal("transports returned different trips")
	}
	if list, err := env.client.ListPositions(ctx, &pb.ListPositionsRequest{TripId: entity.Id}); err != nil || len(list.GetPositions()) != 0 {
		t.Fatal("empty route broken", err)
	}
	stream1, err := env.client.WatchTripPositions(ctx, &pb.WatchTripPositionsRequest{TripId: entity.Id})
	if err != nil {
		t.Fatal(err)
	}
	stream2, err := env.client.WatchTripPositions(ctx, &pb.WatchTripPositionsRequest{TripId: entity.Id})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream1.Header(); err != nil {
		t.Fatal(err)
	}
	if _, err := stream2.Header(); err != nil {
		t.Fatal(err)
	}
	position, err := env.client.AddPosition(ctx, &pb.AddPositionRequest{TripId: entity.Id, Coordinates: &pb.Coordinates{}, RecordedAt: timestamppb.Now()})
	if err != nil {
		t.Fatal(err)
	}
	for _, stream := range []grpc.ServerStreamingClient[pb.Position]{stream1, stream2} {
		point, err := stream.Recv()
		if err != nil || point.GetId() != position.Id {
			t.Fatal("fanout failed", err)
		}
	}
	if list, err := env.client.ListPositions(ctx, &pb.ListPositionsRequest{TripId: entity.Id}); err != nil || len(list.GetPositions()) != 1 {
		t.Fatal("route lost", err)
	}
	httpCall(t, ctx, http.MethodPost, env.base+"/api/v1/trips/"+entity.Id+"/finish", "", 200)
	for _, stream := range []grpc.ServerStreamingClient[pb.Position]{stream1, stream2} {
		if _, err := stream.Recv(); err != io.EOF {
			t.Fatalf("finished stream hangs: %v", err)
		}
	}
	if _, err := env.client.FinishTrip(ctx, &pb.FinishTripRequest{TripId: entity.Id}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("double finish: %v", err)
	}
	event := readRecord(t, ctx, env.cfg.Broker.Brokers, env.cfg.Broker.EventsTopic)
	if string(event.Key) != entity.Id {
		t.Fatal("wrong event key")
	}
	var fields map[string]any
	if err := json.Unmarshal(event.Value, &fields); err != nil || fields["event_type"] != "trip.completed" {
		t.Fatal("bad completion event", err)
	}
	t.Run("commands", func(t *testing.T) { testCommands(t, ctx, env) })
	if _, err := env.client.GetTrip(ctx, &pb.GetTripRequest{TripId: uuid.NewString()}); status.Code(err) != codes.NotFound {
		t.Fatal("missing trip mapping", err)
	}
	t.Run("health watch closes on shutdown", func(t *testing.T) { testHealthShutdown(t, ctx, env) })
}

func testHealthShutdown(t *testing.T, ctx context.Context, env *environment) {
	t.Helper()
	stream, err := env.health.Watch(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if initial, err := stream.Recv(); err != nil || initial.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("health watch did not start: %v %v", initial, err)
	}
	env.stop()
	update, err := stream.Recv()
	if err == nil && update.GetStatus() == healthpb.HealthCheckResponse_NOT_SERVING {
		_, err = stream.Recv()
	}
	if err != io.EOF {
		t.Fatalf("health watch did not close: %v %v", update, err)
	}
}

func testCommands(t *testing.T, ctx context.Context, env *environment) {
	t.Helper()
	observability, err := telemetry.New(ctx, env.cfg.Telemetry, "warn")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := observability.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	publisher, err := kafka.NewProducer(env.cfg.Broker, retry.Policy{}, observability.Traces, observability.Meters.Meter("test/commands"))
	if err != nil {
		t.Fatal(err)
	}
	defer publisher.Close()
	publishCtx, span := observability.Traces.Tracer("test/commands").Start(ctx, "create trip command")
	defer span.End()
	t.Logf("Kafka publish -> consume -> PostgreSQL trace_id=%s", span.SpanContext().TraceID().String())
	driver := uuid.NewString()
	command := map[string]any{
		"command_id": uuid.NewString(), "user_id": uuid.NewString(), "driver_id": driver,
		"start_point": map[string]int{"latitude": 0, "longitude": 0}, "end_point": map[string]int{"latitude": 0, "longitude": 0}, "price": 0, "issued_at": time.Now().UTC(),
	}
	body, err := json.Marshal(command)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := publisher.Publish(publishCtx, model.Message{Topic: env.cfg.Broker.CommandsTopic, Key: []byte(driver), Value: body}); err != nil {
			t.Fatal(err)
		}
	}
	var tripID string
	eventually(t, ctx, func() bool {
		return env.pool.QueryRow(ctx, `SELECT id FROM trips WHERE driver_id=$1`, driver).Scan(&tripID) == nil
	})
	httpCall(t, ctx, http.MethodPost, env.base+"/api/v1/trips/"+tripID+"/finish", "", 200)
	broken := bytes.Repeat([]byte("{"), (1<<20)+1)
	if err := env.broker.ProduceSync(ctx, &kgo.Record{Topic: env.cfg.Broker.CommandsTopic, Key: []byte(driver), Value: broken}).FirstErr(); err != nil {
		t.Fatal(err)
	}
	command["command_id"] = uuid.NewString()
	body, err = json.Marshal(command)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.broker.ProduceSync(ctx, &kgo.Record{Topic: env.cfg.Broker.CommandsTopic, Key: []byte(driver), Value: body}).FirstErr(); err != nil {
		t.Fatal(err)
	}
	eventually(t, ctx, func() bool {
		var count int
		if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM processed_commands`).Scan(&count); err != nil {
			return false
		}
		return count == 2
	})
	dlq := readRecord(t, ctx, env.cfg.Broker.Brokers, env.cfg.Broker.DLQTopic)
	if !bytes.Equal(dlq.Value, broken) || string(dlq.Key) != driver {
		t.Fatal("DLQ changed message")
	}
	headers := make(map[string]string)
	for _, header := range dlq.Headers {
		headers[header.Key] = string(header.Value)
	}
	for _, name := range []string{"dlq.reason", "dlq.error", "dlq.original_topic", "dlq.original_partition", "dlq.original_offset", "dlq.occurred_at"} {
		if headers[name] == "" {
			t.Fatal("missing DLQ header", name)
		}
	}
	eventually(t, ctx, func() bool {
		groups, err := env.admin.Lag(ctx, env.cfg.Broker.Group)
		if err != nil {
			return false
		}
		group, ok := groups[env.cfg.Broker.Group]
		return ok && group.Error() == nil && group.Lag.Total() == 0
	})
	var trips int
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM trips WHERE driver_id=$1`, driver).Scan(&trips); err != nil || trips != 2 {
		t.Fatalf("duplicate trip: %d %v", trips, err)
	}
	t.Logf("Kafka: valid, duplicate, DLQ and next command checked; group lag 0; %d trips", trips)
}
