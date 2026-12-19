package cache

import (
	"container/list"
	"context"
	"fmt"
	"hash/maphash"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/l3ssthanthree/avito_labs/internal/config"
	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
)

type Cache struct {
	repo                reader
	seed                maphash.Seed
	shards              []shard
	ttl                 time.Duration
	requests, evictions metric.Int64Counter
}

type shard struct {
	mu       sync.Mutex
	capacity int
	items    map[uuid.UUID]*list.Element
	lru      list.List
	loading  map[uuid.UUID]*flight
}

type entry struct {
	trip    domain.Trip
	expires time.Time
}

type flight struct {
	done chan struct{}
	trip domain.Trip
	err  error
}

func New(repo reader, cfg config.CacheConfig, meter metric.Meter) (*Cache, error) {
	c := &Cache{repo: repo, seed: maphash.MakeSeed(), shards: make([]shard, cfg.Shards), ttl: cfg.TTL}
	for i := range c.shards {
		s := &c.shards[i]
		s.capacity = cfg.MaxEntries / cfg.Shards
		if i < cfg.MaxEntries%cfg.Shards {
			s.capacity++
		}
		s.items = make(map[uuid.UUID]*list.Element)
		s.loading = make(map[uuid.UUID]*flight)
	}
	var err error
	c.requests, err = meter.Int64Counter("tripgo.cache.requests")
	if err != nil {
		return nil, fmt.Errorf("create cache requests: %w", err)
	}
	c.evictions, err = meter.Int64Counter("tripgo.cache.evictions")
	if err != nil {
		return nil, fmt.Errorf("create cache evictions: %w", err)
	}
	_, err = meter.Int64ObservableGauge("tripgo.cache.size", metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
		o.Observe(c.size())
		return nil
	}))
	if err != nil {
		return nil, fmt.Errorf("create cache size: %w", err)
	}
	return c, nil
}

func (c *Cache) size() int64 {
	var total int64
	for i := range c.shards {
		s := &c.shards[i]
		s.mu.Lock()
		total += int64(len(s.items))
		s.mu.Unlock()
	}
	return total
}

func (c *Cache) shard(id uuid.UUID) *shard {
	return &c.shards[maphash.Bytes(c.seed, id[:])%uint64(len(c.shards))]
}

func clone(trip domain.Trip) domain.Trip {
	if trip.LastPositionAt != nil {
		at := *trip.LastPositionAt
		trip.LastPositionAt = &at
	}
	return trip
}

func (c *Cache) Get(ctx context.Context, id uuid.UUID) (domain.Trip, error) {
	if err := ctx.Err(); err != nil {
		return domain.Trip{}, err
	}
	s := c.shard(id)
	s.mu.Lock()
	if el := s.items[id]; el != nil {
		item := el.Value.(entry)
		if time.Now().Before(item.expires) {
			s.lru.MoveToFront(el)
			s.mu.Unlock()
			c.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "hit")))
			return clone(item.trip), nil
		}
		c.evict(ctx, s, el, "ttl")
	}
	c.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "miss")))
	if f := s.loading[id]; f != nil {
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return domain.Trip{}, ctx.Err()
		case <-f.done:
			return clone(f.trip), f.err
		}
	}
	f := &flight{done: make(chan struct{})}
	s.loading[id] = f
	s.mu.Unlock()
	return c.load(ctx, s, id, f)
}

func (c *Cache) load(ctx context.Context, s *shard, id uuid.UUID, f *flight) (domain.Trip, error) {
	f.trip, f.err = c.repo.Get(ctx, id)
	s.mu.Lock()
	defer s.mu.Unlock()
	defer close(f.done)
	// An invalidation can detach this flight while the query is in progress.
	if s.loading[id] == f {
		delete(s.loading, id)
		if f.err == nil {
			if len(s.items) == s.capacity {
				c.evict(ctx, s, s.lru.Back(), "size")
			}
			s.items[id] = s.lru.PushFront(entry{trip: clone(f.trip), expires: time.Now().Add(c.ttl)})
		}
	}
	return clone(f.trip), f.err
}

func (c *Cache) invalidate(id uuid.UUID) {
	s := c.shard(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.loading, id)
	if el := s.items[id]; el != nil {
		s.lru.Remove(el)
		delete(s.items, id)
	}
}

func (c *Cache) evict(ctx context.Context, s *shard, el *list.Element, reason string) {
	delete(s.items, el.Value.(entry).trip.ID)
	s.lru.Remove(el)
	c.evictions.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

func (c *Cache) Run(ctx context.Context) {
	ticker := time.NewTicker(c.ttl)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			for i := range c.shards {
				s := &c.shards[i]
				s.mu.Lock()
				for _, el := range s.items {
					if !now.Before(el.Value.(entry).expires) {
						c.evict(ctx, s, el, "ttl")
					}
				}
				s.mu.Unlock()
			}
		}
	}
}
