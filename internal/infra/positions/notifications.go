package positions

import (
	"context"
	"errors"
	"sync"

	"github.com/google/uuid"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
)

var errSlowSubscriber = errors.New("position subscriber buffer full")

type subscription struct {
	positions chan domain.Position
	end       chan error
}

type Notifications struct {
	saver       saver
	finisher    finisher
	buffer      int
	mu          sync.Mutex
	closed      bool
	subscribers map[uuid.UUID]map[*subscription]struct{}
	operations  [64]chan struct{}
}

func New(saver saver, finisher finisher, buffer int) *Notifications {
	n := &Notifications{saver: saver, finisher: finisher, buffer: buffer, subscribers: make(map[uuid.UUID]map[*subscription]struct{})}
	for i := range n.operations {
		n.operations[i] = make(chan struct{}, 1)
	}
	return n
}

func (n *Notifications) lock(ctx context.Context, id uuid.UUID) (func(), error) {
	lock := n.operations[int(id[0])%len(n.operations)]
	select {
	case lock <- struct{}{}:
		return func() { <-lock }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (n *Notifications) Subscribe(id uuid.UUID) (<-chan domain.Position, <-chan error, func()) {
	sub := &subscription{positions: make(chan domain.Position, n.buffer), end: make(chan error, 1)}
	n.mu.Lock()
	if n.closed {
		sub.end <- context.Canceled
	} else {
		if n.subscribers[id] == nil {
			n.subscribers[id] = make(map[*subscription]struct{})
		}
		n.subscribers[id][sub] = struct{}{}
	}
	n.mu.Unlock()
	return sub.positions, sub.end, func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		delete(n.subscribers[id], sub)
		if len(n.subscribers[id]) == 0 {
			delete(n.subscribers, id)
		}
	}
}

func (n *Notifications) Save(ctx context.Context, id uuid.UUID, input domain.PositionInput) (domain.Position, error) {
	unlock, err := n.lock(ctx, id)
	if err != nil {
		return domain.Position{}, err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return domain.Position{}, err
	}
	position, err := n.saver.Save(ctx, id, input)
	if err != nil {
		return domain.Position{}, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for sub := range n.subscribers[id] {
		select {
		case sub.positions <- position:
		default:
			sub.end <- errSlowSubscriber
			delete(n.subscribers[id], sub)
		}
	}
	if len(n.subscribers[id]) == 0 {
		delete(n.subscribers, id)
	}
	return position, nil
}

func (n *Notifications) Finish(ctx context.Context, id uuid.UUID) (domain.Trip, error) {
	unlock, err := n.lock(ctx, id)
	if err != nil {
		return domain.Trip{}, err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return domain.Trip{}, err
	}
	entity, err := n.finisher.Finish(ctx, id)
	if err != nil {
		return domain.Trip{}, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for sub := range n.subscribers[id] {
		close(sub.positions)
		sub.end <- nil
	}
	delete(n.subscribers, id)
	return entity, nil
}

func (n *Notifications) Close() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.closed = true
	for _, subscribers := range n.subscribers {
		for sub := range subscribers {
			sub.end <- context.Canceled
		}
	}
	clear(n.subscribers)
}
