// Package spending coordinates local writes that can consume the same
// venue balance. The persistent order gate enforces one gateway per store.
package spending

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/coachpo/meltica/internal/domain/funds"
)

// Accounts shares a transfer journal and per-owner admission lanes between
// explicit transfers and real spot orders. It has no venue write methods.
type Accounts struct {
	funds.Store
	pending func() []string
	verify  func(context.Context) error
	mu      sync.Mutex
	lanes   map[string]*lane
}

type lane struct {
	busy  chan struct{}
	users int
}

// New coordinates the authenticated accounts used by one gateway.
func New(journal funds.Store, pending func() []string, verify func(context.Context) error) *Accounts {
	a := new(Accounts)
	a.Store = journal
	a.pending = pending
	a.verify = verify
	a.lanes = make(map[string]*lane)
	return a
}

// Claim binds persistence to the same writer checked before dispatch.
// A stale gateway must not open a debit under a replacement account.
func (a *Accounts) Claim(ctx context.Context, r funds.Record) (bool, error) {
	if a.verify == nil {
		return false, funds.ErrStorage
	}
	accepted, err := a.ClaimWithWriter(ctx, r, a.verify)
	if err != nil {
		return false, fmt.Errorf("claim debit: %w", err)
	}
	return accepted, nil
}

// Blocked includes unconfirmed fills even when an older exchange ACK
// already changed the durable state from PENDING to ACK.
func (a *Accounts) Blocked(ctx context.Context, owner, wallet, asset string) (bool, error) {
	return a.check(ctx, owner, wallet, asset, "", nil)
}

// Authorize validates the final local binding while accounting for a
// concurrent private report that can arrive during a database read.
func (a *Accounts) Authorize(ctx context.Context, r funds.Record, unchanged func() bool) bool {
	if unchanged == nil || a.verify == nil || a.pending == nil {
		return false
	}
	blocked, err := a.check(ctx, r.Owner, r.From, r.Asset, r.ID, unchanged)
	return err == nil && !blocked
}

func (a *Accounts) check(ctx context.Context, owner, wallet, asset, exceptID string, unchanged func() bool) (bool, error) {
	pending := func() []string {
		if a.pending == nil {
			return nil
		}
		ids := a.pending()
		slices.Sort(ids)
		return ids
	}
	for range 3 {
		ids := pending()
		blocked, err := a.UnsettledDebit(ctx, owner, wallet, asset, exceptID, ids)
		if err != nil {
			return false, funds.ErrStorage
		}
		if blocked {
			return true, nil
		}
		if unchanged != nil {
			// A stale process can retain ordinary pool connections after
			// losing the exclusive session that owns these pending IDs.
			if err := a.verify(ctx); err != nil {
				return false, funds.ErrStorage
			}
			if !unchanged() {
				return true, nil
			}
		}
		if slices.Equal(ids, pending()) {
			return false, nil
		}
	}
	return false, funds.ErrStorage
}

// Acquire must cover the definitive balance read and the write outcome.
// Cancellation while queued never authorizes a delayed submission.
func (a *Accounts) Acquire(ctx context.Context, owner string) (func(), error) {
	if owner == "" || ctx.Err() != nil {
		return nil, funds.ErrUnavailable
	}
	a.mu.Lock()
	slot := a.lanes[owner]
	if slot == nil {
		slot = &lane{busy: make(chan struct{}, 1), users: 0}
		a.lanes[owner] = slot
	}
	slot.users++
	a.mu.Unlock()
	done := func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		slot.users--
		if slot.users == 0 {
			delete(a.lanes, owner)
		}
	}
	select {
	case slot.busy <- struct{}{}:
		if ctx.Err() != nil {
			<-slot.busy
			done()
			return nil, funds.ErrUnavailable
		}
		return func() { <-slot.busy; done() }, nil
	case <-ctx.Done():
		done()
		return nil, funds.ErrUnavailable
	}
}
