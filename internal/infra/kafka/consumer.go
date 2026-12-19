package kafka

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/metric"

	"github.com/l3ssthanthree/avito_labs/internal/config"
	"github.com/l3ssthanthree/avito_labs/internal/model"
)

type Consumer struct {
	client      consumerClient
	handler     handler
	cfg         config.BrokerConfig
	logger      *slog.Logger
	stopPoll    context.CancelFunc
	pollContext context.Context
	stopWork    context.CancelFunc
	done        chan struct{}
	lag         metric.Registration
}

func NewConsumer(cfg config.BrokerConfig, handler handler, logger *slog.Logger, meter metric.Meter) (*Consumer, error) {
	client, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.ConsumerGroup(cfg.Group),
		kgo.ConsumeTopics(cfg.CommandsTopic), kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll(),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()), kgo.DialTimeout(cfg.Timeout),
		kgo.RequestTimeoutOverhead(cfg.Timeout), kgo.FetchMaxBytes(1<<20), kgo.FetchMaxPartitionBytes(1<<20),
		kgo.FetchMaxWait(cfg.Timeout), kgo.RebalanceTimeout(cfg.BatchTimeout+cfg.Timeout))
	if err != nil {
		return nil, fmt.Errorf("create Kafka consumer: %w", err)
	}
	consumer := &Consumer{client: client, handler: handler, cfg: cfg, logger: logger}
	gauge, err := meter.Int64ObservableGauge("tripgo.consumer.lag", metric.WithUnit("{message}"))
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("create consumer lag gauge: %w", err)
	}
	admin := kadm.NewClient(client)
	consumer.lag, err = meter.RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
		defer cancel()
		groups, err := admin.Lag(ctx, cfg.Group)
		if err != nil {
			logger.WarnContext(ctx, "observe Kafka consumer lag", "error", err)
			return nil
		}
		group, ok := groups[cfg.Group]
		if !ok || group.Error() != nil {
			return nil
		}
		observer.ObserveInt64(gauge, group.Lag.Total())
		return nil
	}, gauge)
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("register consumer lag callback: %w", err)
	}
	return consumer, nil
}

func (c *Consumer) Start(ctx context.Context) {
	pollCtx, stopPoll := context.WithCancel(ctx)
	workCtx, stopWork := context.WithCancel(context.WithoutCancel(ctx))
	c.stopPoll, c.stopWork, c.done = stopPoll, stopWork, make(chan struct{})
	c.pollContext = pollCtx
	go func() {
		defer close(c.done)
		defer stopPoll()
		defer stopWork()
		for pollCtx.Err() == nil {
			fetches := c.client.PollRecords(pollCtx, c.cfg.BatchSize)
			for _, failure := range fetches.Errors() {
				if pollCtx.Err() == nil {
					c.logger.WarnContext(workCtx, "fetch Kafka commands", "error", failure.Err)
				}
			}
			c.process(workCtx, fetches)
			c.client.AllowRebalance()
		}
	}()
}

func (c *Consumer) process(ctx context.Context, fetches kgo.Fetches) {
	ctx, cancel := context.WithTimeout(ctx, c.cfg.BatchTimeout)
	defer cancel()
	var partitions []kgo.FetchTopicPartition
	fetches.EachPartition(func(partition kgo.FetchTopicPartition) {
		if len(partition.Records) > 0 {
			partitions = append(partitions, partition)
		}
	})
	jobs := make(chan kgo.FetchTopicPartition)
	failed := make(chan *kgo.Record, len(partitions))
	var workers sync.WaitGroup
	for range min(c.cfg.Workers, len(partitions)) {
		workers.Go(func() {
			for partition := range jobs {
				for _, record := range partition.Records {
					if ctx.Err() != nil || (c.pollContext != nil && c.pollContext.Err() != nil) {
						failed <- record
						break
					}
					if err := c.processRecord(ctx, record); err != nil {
						if ctx.Err() == nil {
							c.logger.ErrorContext(ctx, "command offset not committed", "partition", record.Partition, "offset", record.Offset, "error", err)
						}
						failed <- record
						break
					}
				}
			}
		})
	}
	for _, partition := range partitions {
		jobs <- partition
	}
	close(jobs)
	workers.Wait()
	close(failed)
	offsets := make(map[string]map[int32]kgo.EpochOffset)
	for record := range failed {
		if offsets[record.Topic] == nil {
			offsets[record.Topic] = make(map[int32]kgo.EpochOffset)
		}
		offsets[record.Topic][record.Partition] = kgo.EpochOffset{Epoch: record.LeaderEpoch, Offset: record.Offset}
	}
	if len(offsets) > 0 {
		c.client.SetOffsets(offsets)
	}
}

func (c *Consumer) processRecord(ctx context.Context, record *kgo.Record) error {
	message := model.Message{Topic: record.Topic, Partition: record.Partition, Offset: record.Offset, Key: record.Key, Value: record.Value}
	for _, header := range record.Headers {
		message.Headers = append(message.Headers, model.Header{Key: header.Key, Value: header.Value})
	}
	if err := c.handler.Handle(ctx, message); err != nil {
		return err
	}
	commitCtx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	if err := c.client.CommitRecords(commitCtx, record); err != nil {
		return fmt.Errorf("commit command offset: %w", err)
	}
	return nil
}

func (c *Consumer) Stop(ctx context.Context) error {
	if c.done != nil {
		c.stopPoll()
		select {
		case <-c.done:
		case <-ctx.Done():
			c.stopWork()
			return fmt.Errorf("stop Kafka consumer: %w", ctx.Err())
		}
	}
	closed := make(chan struct{})
	go func() {
		if c.lag != nil {
			_ = c.lag.Unregister()
		}
		c.client.CloseAllowingRebalance()
		close(closed)
	}()
	select {
	case <-closed:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("close Kafka consumer: %w", ctx.Err())
	}
}
