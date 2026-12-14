package eventbus

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/coachpo/meltica/internal/domain/schema"
)

// Subscription owns a bounded FIFO. The queue stays private so that a
// consumer cannot pop between a publisher's full check and eviction.
type Subscription struct {
	mu     sync.Mutex
	ctx    context.Context
	stop   func() bool
	closed bool
	queue  chan *schema.Event
	ready  chan struct{}
}

func newSubscription(ctx context.Context, capacity int) *Subscription {
	sub := new(Subscription)
	sub.ctx = ctx
	sub.queue = make(chan *schema.Event, capacity)
	sub.ready = make(chan struct{}, capacity)
	return sub
}

// Next transfers a single event lease to the caller. The caller must
// return it. Closing the subscription returns io.EOF and drains the queue.
func (s *Subscription) Next(ctx context.Context) (*schema.Event, error) {
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("receive event: %w", ctx.Err())
	case <-s.ready:
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.ctx.Err() != nil {
			return nil, io.EOF
		}
		return <-s.queue, nil
	}
}

// Pending is a momentary observation, not a reservation to read.
func (s *Subscription) Pending() int { return len(s.queue) }

// Under the subscription lock each queued message has one ready token,
// either buffered or held by a reader waiting for this same lock. Replacing
// the oldest message keeps that token; no extra event is held off-queue.
func (s *Subscription) pushLocked(event *schema.Event) *schema.Event {
	if len(s.queue) == cap(s.queue) {
		evicted := <-s.queue
		s.queue <- event
		return evicted
	}
	s.queue <- event
	s.ready <- struct{}{}
	return nil
}
