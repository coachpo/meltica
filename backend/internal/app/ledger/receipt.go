package ledger

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
)

type placement struct {
	mu             sync.Mutex
	bound, drained chan struct{}
	waiting        sync.WaitGroup
	deferred       []schema.ExecReportPayload
}

// Register before waiting, so normal early WS reports can project
// before the adapter publishes any FULL response. Only events that miss
// their delivery deadline need a durable recovery barrier.
func (p *placement) await(ctx context.Context, r schema.ExecReportPayload) (func(), error) {
	p.mu.Lock()
	select {
	case <-p.bound:
		p.mu.Unlock()
		select {
		case <-p.drained:
		case <-ctx.Done():
			// Normal projection handles a cancelled transaction after binding.
		}
		return nil, nil
	default:
	}
	p.waiting.Add(1)
	p.mu.Unlock()
	select {
	case <-p.bound:
	case <-ctx.Done():
		p.mu.Lock()
		defer p.mu.Unlock()
		select {
		case <-p.bound:
		default:
			p.deferred = append(p.deferred, r)
			p.waiting.Done()
			return nil, fmt.Errorf("waiting for order receipt: %w", ctx.Err())
		}
	}
	return p.waiting.Done, nil
}

// Place holds only this order's reports until the REST response binds its
// venue ID or the transport fails. It never holds the global projection
// lock across a network call. The adapter may publish a FULL report after
// bind returns, so release the waiter before touching its event queue.
func (l *Ledger) Place(ctx context.Context, key orderstore.Key, owner string, submit func(bind func(string) error) error) error {
	gate := new(placement)
	gate.bound, gate.drained = make(chan struct{}), make(chan struct{})
	l.placements.Store(key, gate)
	finish := sync.OnceFunc(func() {
		gate.mu.Lock()
		for _, report := range gate.deferred {
			l.Risk.ProjectionPending(key, report, false)
		}
		close(gate.bound)
		gate.mu.Unlock()
		gate.waiting.Wait()
		close(gate.drained)
		l.placements.Delete(key)
	})
	defer finish()
	received := false
	bind := func(external string) error {
		defer finish()
		received = true
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		err := l.Orders.BindReceipt(save, key, owner, external)
		if errors.Is(err, orderstore.ErrVenueIdentity) {
			l.Risk.RequireLookup(key)
			return fmt.Errorf("%w: %w", schema.ErrOrderOutcomeUnknown, err)
		}
		l.Risk.RememberReceipt(key.ClientOrderID, external, err == nil)
		if err != nil {
			return fmt.Errorf("%w: persist venue order identity: %w", schema.ErrOrderOutcomeUnknown, err)
		}
		return nil
	}
	if err := submit(bind); err != nil {
		return fmt.Errorf("place spot order: %w", err)
	}
	if !received {
		return fmt.Errorf("%w: missing placement receipt", schema.ErrOrderOutcomeUnknown)
	}
	return nil
}
