package cache

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"github.com/l3ssthanthree/avito_labs/internal/config"
	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
)

func testCache(t *testing.T, repo reader) *Cache {
	t.Helper()
	c, err := New(repo, config.CacheConfig{TTL: time.Second, MaxEntries: 2, Shards: 1}, noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func get(t *testing.T, c *Cache, id uuid.UUID) domain.Trip {
	t.Helper()
	trip, err := c.Get(t.Context(), id)
	if err != nil || trip.ID != id {
		t.Fatalf("get %s: %v %v", id, trip, err)
	}
	return trip
}

func TestHitLRUAndTTL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := NewMockreader(gomock.NewController(t))
		c := testCache(t, repo)
		a, b, d := uuid.New(), uuid.New(), uuid.New()
		at := time.Now()
		repo.EXPECT().Get(gomock.Any(), a).Return(domain.Trip{ID: a, LastPositionAt: &at}, nil)
		repo.EXPECT().Get(gomock.Any(), b).Return(domain.Trip{ID: b}, nil).Times(3)
		repo.EXPECT().Get(gomock.Any(), d).Return(domain.Trip{ID: d}, nil)
		first := get(t, c, a)
		*first.LastPositionAt = time.Time{}
		get(t, c, b)
		if !get(t, c, a).LastPositionAt.Equal(time.Now()) {
			t.Fatal("cached pointer escaped")
		}
		get(t, c, d)
		get(t, c, a)
		get(t, c, b)
		if c.size() != 2 {
			t.Fatal("capacity not enforced")
		}
		<-time.After(c.ttl)
		get(t, c, b)
	})
}

func TestCleanupStops(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	synctest.Test(t, func(t *testing.T) {
		repo := NewMockreader(gomock.NewController(t))
		c := testCache(t, repo)
		id := uuid.New()
		repo.EXPECT().Get(gomock.Any(), id).Return(domain.Trip{ID: id}, nil)
		get(t, c, id)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go c.Run(ctx)
		synctest.Wait()
		<-time.After(c.ttl)
		synctest.Wait()
		if c.size() != 0 {
			t.Fatal("expired entry still present")
		}
	})
}

func TestConcurrentMiss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := NewMockreader(gomock.NewController(t))
		c := testCache(t, repo)
		id := uuid.New()
		release := make(chan struct{})
		repo.EXPECT().Get(gomock.Any(), id).DoAndReturn(func(context.Context, uuid.UUID) (domain.Trip, error) {
			<-release
			return domain.Trip{ID: id}, nil
		}).Times(1)
		var group sync.WaitGroup
		for range 100 {
			group.Go(func() {
				if trip, err := c.Get(t.Context(), id); err != nil || trip.ID != id {
					t.Errorf("get: %v %v", trip, err)
				}
			})
		}
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		group.Go(func() {
			if _, err := c.Get(ctx, id); !errors.Is(err, context.Canceled) {
				t.Errorf("waiter did not cancel: %v", err)
			}
		})
		synctest.Wait()
		cancel()
		synctest.Wait()
		close(release)
		group.Wait()
	})
}

func TestLateReadCannotUndoInvalidation(t *testing.T) {
	repo := NewMockreader(gomock.NewController(t))
	c := testCache(t, repo)
	id := uuid.New()
	started, release := make(chan struct{}), make(chan struct{})
	repo.EXPECT().Get(gomock.Any(), id).DoAndReturn(func(context.Context, uuid.UUID) (domain.Trip, error) {
		close(started)
		<-release
		return domain.Restore(id, domain.CreateInput{}, time.Now(), domain.StatusActive, nil), nil
	})
	now := time.Now()
	completed := domain.Restore(id, domain.CreateInput{}, now, domain.StatusCompleted, &now)
	repo.EXPECT().Get(gomock.Any(), id).Return(completed, nil)
	done := make(chan error, 1)
	go func() { _, err := c.Get(t.Context(), id); done <- err }()
	<-started
	c.invalidate(id)
	fresh := get(t, c, id)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if fresh.Status() != domain.StatusCompleted || get(t, c, id).Status() != domain.StatusCompleted {
		t.Fatal("stale trip restored")
	}
}

func TestWritesInvalidateAfterCommit(t *testing.T) {
	ctrl := gomock.NewController(t)
	repo, create, finish, save := NewMockreader(ctrl), NewMockcreator(ctrl), NewMockfinisher(ctrl), NewMocksaver(ctrl)
	c := testCache(t, repo)
	writes := NewWrites(c, create, finish, save)
	ctx, id := t.Context(), uuid.New()
	trip := domain.Trip{ID: id}
	repo.EXPECT().Get(gomock.Any(), id).Return(trip, nil).Times(5)
	get(t, c, id)
	finish.EXPECT().Finish(ctx, id).Return(domain.Trip{}, domain.ErrTripNotFound)
	if _, err := writes.Finish(ctx, id); !errors.Is(err, domain.ErrTripNotFound) || c.size() != 1 {
		t.Fatal("failed write evicted cache")
	}
	create.EXPECT().CreateCommand(ctx, gomock.Any(), gomock.Any()).Return(trip, false, nil)
	if _, _, err := writes.CreateCommand(ctx, domain.CreateInput{}, uuid.New()); err != nil || c.size() != 0 {
		t.Fatal("command invalidation", err)
	}
	get(t, c, id)
	create.EXPECT().Create(ctx, gomock.Any(), nil).Return(trip, false, nil)
	if _, _, err := writes.Create(ctx, domain.CreateInput{}, nil); err != nil || c.size() != 0 {
		t.Fatal("create invalidation", err)
	}
	get(t, c, id)
	save.EXPECT().Save(ctx, id, gomock.Any()).Return(domain.Position{}, nil)
	if _, err := writes.Save(ctx, id, domain.PositionInput{}); err != nil || c.size() != 0 {
		t.Fatal("position invalidation", err)
	}
	get(t, c, id)
	finish.EXPECT().Finish(ctx, id).Return(trip, nil)
	if _, err := writes.Finish(ctx, id); err != nil || c.size() != 0 {
		t.Fatal("finish invalidation", err)
	}
	get(t, c, id)
}
