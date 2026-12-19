package container

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"

	"github.com/l3ssthanthree/avito_labs/internal/config"
	"github.com/l3ssthanthree/avito_labs/internal/consumer/tripcommands"
	"github.com/l3ssthanthree/avito_labs/internal/gateway/push"
	rpc "github.com/l3ssthanthree/avito_labs/internal/grpc"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip/addposition"
	createrpc "github.com/l3ssthanthree/avito_labs/internal/grpc/trip/create"
	finishrpc "github.com/l3ssthanthree/avito_labs/internal/grpc/trip/finish"
	getrpc "github.com/l3ssthanthree/avito_labs/internal/grpc/trip/get"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip/listpositions"
	"github.com/l3ssthanthree/avito_labs/internal/grpc/trip/watch"
	transport "github.com/l3ssthanthree/avito_labs/internal/http"
	httphealth "github.com/l3ssthanthree/avito_labs/internal/http/health"
	"github.com/l3ssthanthree/avito_labs/internal/http/middleware"
	positionlisthttp "github.com/l3ssthanthree/avito_labs/internal/http/position/list"
	positionsavehttp "github.com/l3ssthanthree/avito_labs/internal/http/position/save"
	"github.com/l3ssthanthree/avito_labs/internal/http/ready"
	"github.com/l3ssthanthree/avito_labs/internal/http/response"
	createhttp "github.com/l3ssthanthree/avito_labs/internal/http/trip/create"
	finishhttp "github.com/l3ssthanthree/avito_labs/internal/http/trip/finish"
	gethttp "github.com/l3ssthanthree/avito_labs/internal/http/trip/get"
	"github.com/l3ssthanthree/avito_labs/internal/infra/cache"
	"github.com/l3ssthanthree/avito_labs/internal/infra/kafka"
	notifications "github.com/l3ssthanthree/avito_labs/internal/infra/positions"
	"github.com/l3ssthanthree/avito_labs/internal/infra/postgres"
	"github.com/l3ssthanthree/avito_labs/internal/infra/postgres/transaction"
	"github.com/l3ssthanthree/avito_labs/internal/infra/retry"
	"github.com/l3ssthanthree/avito_labs/internal/infra/telemetry"
	producer "github.com/l3ssthanthree/avito_labs/internal/producer/trip"
	repository "github.com/l3ssthanthree/avito_labs/internal/repository/trip"
	positionlist "github.com/l3ssthanthree/avito_labs/internal/usecase/position/list"
	positionsave "github.com/l3ssthanthree/avito_labs/internal/usecase/position/save"
	"github.com/l3ssthanthree/avito_labs/internal/usecase/trip/create"
	"github.com/l3ssthanthree/avito_labs/internal/usecase/trip/finish"
	"github.com/l3ssthanthree/avito_labs/internal/usecase/trip/get"
	"github.com/l3ssthanthree/avito_labs/internal/worker/positions"
)

type Container struct {
	Server        *http.Server
	RPC           *grpc.Server
	Logger        *slog.Logger
	checks        *rpc.Health
	database      *pgxpool.Pool
	observability *telemetry.Telemetry
	positions     *positions.Pool
	notifications *notifications.Notifications
	push          *push.Gateway
	producer      *kafka.Producer
	consumer      *kafka.Consumer
	cache         *cache.Cache
	stopCache     context.CancelFunc
	cacheDone     chan struct{}
	started       bool
}

func New(ctx context.Context, cfg config.Config) (_ *Container, err error) {
	c := &Container{}
	c.observability, err = telemetry.New(ctx, cfg.Telemetry, cfg.LogLevel)
	if err != nil {
		return nil, err
	}
	c.Logger = c.observability.Logger
	defer func() {
		if err != nil {
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
			defer cancel()
			err = errors.Join(err, c.Close(closeCtx))
		}
	}()
	tracer, err := telemetry.NewPostgresTracer(c.observability.Traces, c.observability.Meters.Meter("tripgo/postgres"))
	if err != nil {
		return nil, err
	}
	c.database, err = postgres.Open(ctx, cfg.Database, tracer)
	if err != nil {
		return nil, err
	}
	policy, err := retry.New(cfg.Retry, c.Logger, c.observability.Meters.Meter("tripgo/retry"))
	if err != nil {
		return nil, err
	}
	c.push, err = push.New(cfg.Positions.PushAddr, cfg.Positions.PushTimeout, cfg.Push, policy, c.observability.Traces, c.observability.Meters.Meter("tripgo/push"))
	if err != nil {
		return nil, err
	}
	c.producer, err = kafka.NewProducer(cfg.Broker, policy, c.observability.Traces, c.observability.Meters.Meter("tripgo/kafka"))
	if err != nil {
		return nil, err
	}
	manager := transaction.New(c.database)
	repo := repository.New(manager)
	c.positions, err = positions.New(repo, c.push, cfg.Positions, cfg.Database.QueryTimeout, positions.RealClock{}, c.Logger, c.observability.Traces, c.observability.Meters.Meter("tripgo/positions"))
	if err != nil {
		return nil, err
	}
	if err := c.wire(cfg, manager, repo); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Container) wire(cfg config.Config, manager *transaction.Manager, repo *repository.Repository) error {
	queryTimeout := cfg.Database.QueryTimeout
	createTrip := create.New(repo, manager, queryTimeout, cfg.IdempotencyKeyTTL)
	finishTrip := finish.New(repo, manager, queryTimeout)
	meter := c.observability.Meters.Meter("tripgo/trips")
	var err error
	c.cache, err = cache.New(repo, cfg.Cache, meter)
	if err != nil {
		return err
	}
	getTrip := get.New(c.cache, queryTimeout)
	saver := positionsave.New(repo, manager, c.positions, queryTimeout, time.Now)
	writes := cache.NewWrites(c.cache, createTrip, finishTrip, saver)
	events, err := telemetry.NewTripEvents(writes, writes, c.Logger, meter)
	if err != nil {
		return err
	}
	positionEvents, err := telemetry.NewPositionEvents(writes, meter)
	if err != nil {
		return err
	}
	c.notifications = notifications.New(positionEvents, events, cfg.GRPC.WatchBuffer)
	completion, err := producer.New(c.notifications, c.producer, cfg.Broker.EventsTopic, c.Logger, meter)
	if err != nil {
		return err
	}
	commands, err := telemetry.NewCommandEvents(writes, c.Logger, meter)
	if err != nil {
		return err
	}
	consumerHandler, err := tripcommands.New(commands, c.producer, cfg.Broker.DLQTopic, c.Logger, c.observability.Traces, meter)
	if err != nil {
		return err
	}
	c.consumer, err = kafka.NewConsumer(cfg.Broker, consumerHandler, c.Logger, meter)
	if err != nil {
		return err
	}
	reader := positionlist.New(repo, queryTimeout)
	c.RPC, c.checks, err = rpc.New(rpc.Endpoints{
		Create: createrpc.New(events), Get: getrpc.New(getTrip), Finish: finishrpc.New(completion),
		Add: addposition.New(c.notifications), List: listpositions.New(reader),
		Watch: watch.New(getTrip, c.notifications, cfg.GRPC.WatchDrainTimeout),
	}, c.Logger, c.observability.Traces, c.observability.Meters.Meter("tripgo/grpc"))
	if err != nil {
		return err
	}
	writer := response.New(c.Logger)
	router, err := transport.NewRouter(transport.Endpoints{
		Save: positionsavehttp.New(c.notifications, writer), List: positionlisthttp.New(reader, writer),
		Create: createhttp.New(events, writer), Get: gethttp.New(getTrip, writer), Finish: finishhttp.New(completion, writer),
		Liveness: httphealth.New(writer), Readiness: ready.New(c.database, queryTimeout, writer),
	}, writer)
	if err != nil {
		return err
	}
	handler, err := middleware.New(router, c.Logger, c.observability.Traces, c.observability.Meters.Meter("tripgo/http"), writer.Panic)
	if err != nil {
		return err
	}
	c.Server = &http.Server{
		Addr: cfg.HTTP.Addr, Handler: handler, ReadTimeout: cfg.HTTP.ReadTimeout,
		ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout, WriteTimeout: cfg.HTTP.WriteTimeout, IdleTimeout: cfg.HTTP.IdleTimeout,
	}
	return telemetry.ObserveActiveTrips(meter, func(ctx context.Context) (int64, error) {
		ctx, cancel := context.WithTimeout(ctx, queryTimeout)
		defer cancel()
		return repo.CountActive(ctx)
	})
}

func (c *Container) Start(ctx context.Context) {
	cacheCtx, cancel := context.WithCancel(ctx)
	c.stopCache = cancel
	c.cacheDone = make(chan struct{})
	go func() {
		defer close(c.cacheDone)
		defer cancel()
		c.Logger.InfoContext(cacheCtx, "cache cleanup started")
		c.cache.Run(cacheCtx)
		c.Logger.InfoContext(cacheCtx, "cache cleanup stopped")
	}()
	c.positions.Start(ctx)
	c.Logger.InfoContext(ctx, "position workers started")
	c.consumer.Start(ctx)
	c.Logger.InfoContext(ctx, "Kafka consumer started")
	c.started = true
}

func (c *Container) Shutdown(ctx context.Context) error {
	c.checks.Shutdown()
	c.notifications.Close()
	done := make(chan struct{})
	go func() { c.RPC.GracefulStop(); close(done) }()
	err := c.Server.Shutdown(ctx)
	select {
	case <-done:
	case <-ctx.Done():
		c.RPC.Stop()
		err = errors.Join(err, ctx.Err())
		<-done
	}
	if err != nil {
		_ = c.Server.Close()
	}
	return errors.Join(err, c.Close(ctx))
}

func (c *Container) Close(ctx context.Context) error {
	if c.notifications != nil {
		c.notifications.Close()
	}
	if c.stopCache != nil {
		c.stopCache()
		select {
		case <-c.cacheDone:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if c.consumer != nil {
		if err := c.consumer.Stop(ctx); err != nil {
			return err
		}
		if c.started {
			c.Logger.InfoContext(ctx, "Kafka consumer stopped")
		}
	}
	if c.positions != nil {
		if err := c.positions.Stop(ctx); err != nil {
			return err
		}
		if c.started {
			c.Logger.InfoContext(ctx, "position workers stopped")
		}
	}
	closed := make(chan error, 1)
	go func() {
		if c.push != nil {
			c.push.Close()
		}
		if c.producer != nil {
			c.producer.Close()
		}
		var err error
		if c.observability != nil {
			err = c.observability.Close(ctx)
		}
		if c.database != nil {
			c.database.Close()
		}
		closed <- err
	}()
	select {
	case err := <-closed:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
