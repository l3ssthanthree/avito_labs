package kafka

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"github.com/l3ssthanthree/avito_labs/internal/config"
	"github.com/l3ssthanthree/avito_labs/internal/model"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func fetch(partitions int) kgo.Fetches {
	result := make([]kgo.FetchPartition, 0, partitions)
	for partition := range partitions {
		item := kgo.FetchPartition{Partition: int32(partition)}
		for offset := range 2 {
			item.Records = append(item.Records, &kgo.Record{Topic: "commands", Partition: int32(partition), Offset: int64(offset)})
		}
		result = append(result, item)
	}
	return kgo.Fetches{{Topics: []kgo.FetchTopic{{Topic: "commands", Partitions: result}}}}
}

func testConsumer(t *testing.T, workers int) (*Consumer, *MockconsumerClient, *Mockhandler) {
	t.Helper()
	ctrl := gomock.NewController(t)
	client, handler := NewMockconsumerClient(ctrl), NewMockhandler(ctrl)
	return &Consumer{client: client, handler: handler, cfg: config.BrokerConfig{Workers: workers, BatchSize: 100, Timeout: time.Second, BatchTimeout: 5 * time.Second}, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, client, handler
}

func TestPartitionOrderParallelismAndCommitAfterHandle(t *testing.T) {
	t.Parallel()
	consumer, client, handler := testConsumer(t, 2)
	release, started, done := make(chan struct{}), make(chan struct{}, 2), make(chan struct{})
	var active, peak atomic.Int32
	var mu sync.Mutex
	next := make(map[int32]int64)
	handler.EXPECT().Handle(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, message model.Message) error {
		count := active.Add(1)
		for old := peak.Load(); count > old && !peak.CompareAndSwap(old, count); old = peak.Load() {
		}
		if message.Offset == 0 {
			started <- struct{}{}
			<-release
		}
		mu.Lock()
		if next[message.Partition] != message.Offset {
			t.Errorf("partition out of order: %+v", message)
		}
		next[message.Partition]++
		mu.Unlock()
		active.Add(-1)
		return nil
	}).Times(6)
	client.EXPECT().CommitRecords(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, records ...*kgo.Record) error {
		mu.Lock()
		defer mu.Unlock()
		if next[records[0].Partition] <= records[0].Offset {
			t.Error("commit before processing")
		}
		return nil
	}).Times(6)
	go func() { consumer.process(t.Context(), fetch(3)); close(done) }()
	for range 2 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("independent partitions blocked")
		}
	}
	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("consumer stalled")
	}
	if peak.Load() != 2 {
		t.Fatalf("parallelism bound violated: %d", peak.Load())
	}
}

func TestFailureNeverCommitsPastFailedRecord(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"handler", "commit"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			consumer, client, handler := testConsumer(t, 2)
			handler.EXPECT().Handle(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, message model.Message) error {
				if message.Partition == 0 && message.Offset > 0 {
					t.Error("processed past uncommitted record")
				}
				if kind == "handler" && message.Partition == 0 {
					return errors.New("DLQ unavailable")
				}
				return nil
			}).Times(3)
			commits := 3
			if kind == "handler" {
				commits = 2
			}
			client.EXPECT().CommitRecords(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, records ...*kgo.Record) error {
				if records[0].Partition == 0 {
					return errors.New("commit unavailable")
				}
				return nil
			}).Times(commits)
			client.EXPECT().SetOffsets(gomock.Any()).Do(func(offsets map[string]map[int32]kgo.EpochOffset) {
				if len(offsets["commands"]) != 1 || offsets["commands"][0].Offset != 0 {
					t.Fatalf("wrong rewind: %+v", offsets)
				}
			})
			consumer.process(t.Context(), fetch(2))
		})
	}
}

func TestShutdownDrainsCurrentRecord(t *testing.T) {
	t.Parallel()
	consumer, client, handler := testConsumer(t, 1)
	started, release, stopped, done := make(chan context.Context, 1), make(chan struct{}), make(chan struct{}), make(chan error, 1)
	client.EXPECT().PollRecords(gomock.Any(), 100).Return(fetch(1))
	handler.EXPECT().Handle(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ model.Message) error { started <- ctx; <-release; return nil })
	client.EXPECT().CommitRecords(gomock.Any(), gomock.Any()).Return(nil)
	client.EXPECT().SetOffsets(gomock.Any()).Do(func(offsets map[string]map[int32]kgo.EpochOffset) {
		if offsets["commands"][0].Offset != 1 {
			t.Error("shutdown did not leave next record unprocessed")
		}
	})
	client.EXPECT().AllowRebalance()
	client.EXPECT().CloseAllowingRebalance()
	consumer.Start(t.Context())
	workCtx := <-started
	stopPoll := consumer.stopPoll
	consumer.stopPoll = func() { stopPoll(); close(stopped) }
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	go func() { done <- consumer.Stop(ctx) }()
	<-stopped
	if workCtx.Err() != nil {
		t.Fatal("current command canceled before graceful drain")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestShutdownDeadlineCancelsCurrentRecord(t *testing.T) {
	t.Parallel()
	consumer, client, handler := testConsumer(t, 1)
	started := make(chan struct{})
	client.EXPECT().PollRecords(gomock.Any(), 100).Return(fetch(1))
	handler.EXPECT().Handle(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ model.Message) error { close(started); <-ctx.Done(); return ctx.Err() })
	client.EXPECT().SetOffsets(gomock.Any())
	client.EXPECT().AllowRebalance()
	client.EXPECT().CloseAllowingRebalance()
	consumer.Start(t.Context())
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := consumer.Stop(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("shutdown budget ignored: %v", err)
	}
	select {
	case <-consumer.done:
	case <-time.After(time.Second):
		t.Fatal("command ignored forced cancellation")
	}
	if err := consumer.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
}
