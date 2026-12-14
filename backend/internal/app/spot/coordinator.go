// Package spot coordinates pre-trade checks against one verified account.
package spot

import (
	"context"
	"fmt"

	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/spending"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/spot"
)

// Resolve returns only currently running spot providers.
type Resolve func(string) spot.Venue

// Coordinator shares the durable ledger and account lanes with manual
// transfers. It never uses the operator balance history as buying power.
type Coordinator struct {
	Ledger   *ledger.Ledger
	Accounts *spending.Accounts
	Resolve  Resolve
}

// Admission is held through persistence and the definitive send outcome.
// Release MUST run on every path, including a failed pending insertion.
type Admission struct {
	Wallet, Asset string
	Owner         string
	Dispatch      func() error
	Release       func()
}

func (c *Coordinator) current(req schema.OrderRequest, session uint64, mark schema.Signal) error {
	target := c.Resolve(req.Provider)
	if target == nil || session == 0 || target.ExecutionSession() != session {
		return spot.ErrPrivate
	}
	if mark.Provider != req.Provider || mark.Symbol != req.Symbol || !target.Current(mark) {
		return spot.ErrMarket
	}
	source := target
	if req.Signal.Provider != req.Provider {
		source = c.Resolve(req.Signal.Provider)
	} else if req.Signal.Private != session {
		return spot.ErrPrivate
	}
	if source == nil || !source.Current(req.Signal) {
		return spot.ErrSignal
	}
	return nil
}

// Prepare serializes local debits by venue UID, not API key. After confirming
// older orders it reads actual spendable funds. Exchange holds are already
// deducted there, so ACKed orders must not be subtracted a second time.
func (c *Coordinator) Prepare(ctx context.Context, req schema.OrderRequest) (Admission, error) {
	var out Admission
	if c == nil || c.Ledger == nil || c.Accounts == nil || c.Resolve == nil {
		return out, spot.ErrAccount
	}
	venue := c.Resolve(req.Provider)
	if venue == nil {
		return out, spot.ErrPrivate
	}
	session := venue.ExecutionSession()
	key := schema.MarketKey{Provider: req.Provider, Symbol: req.Symbol}
	if err := c.current(req, session, c.Ledger.Risk.Reference(key)); err != nil {
		return out, err
	}
	account, err := venue.Identify(ctx)
	if err != nil || account.Owner == "" || account.Wallet == "" {
		return out, spot.ErrAccount
	}
	release, err := c.Accounts.Acquire(ctx, account.Owner)
	if err != nil {
		return out, spot.ErrAccount
	}
	defer func() {
		if out.Release == nil {
			release()
		}
	}()
	if err := c.current(req, session, c.Ledger.Risk.Reference(key)); err != nil {
		return out, err
	}
	status, err := c.reconcile(ctx, req.Provider, venue, account.Owner)
	if err != nil {
		return out, err
	}
	if status.Unresolved != 0 {
		return out, spot.ErrUnresolved
	}
	if err := c.Ledger.Risk.BeforeDispatch(ctx, req.ClientOrderID); err != nil {
		return out, fmt.Errorf("order after reconciliation: %w", err)
	}
	info, err := venue.Assess(ctx, account, req)
	if err != nil {
		return out, fmt.Errorf("spot preflight: %w", err)
	}
	if info.Asset == "" || info.BalanceAt.IsZero() || !info.Required.IsPositive() || info.Available.IsNegative() {
		return out, spot.ErrBalance
	}
	if info.Available.LessThan(info.Required) {
		return out, fmt.Errorf("%w: %s", spot.ErrFunds, info.Asset)
	}
	if req.OrderType == schema.OrderTypeMarket && (!info.Valuation.IsPositive() || info.QuoteAt.IsZero()) {
		return out, spot.ErrQuote
	}
	busy, err := c.Accounts.Blocked(ctx, account.Owner, account.Wallet, info.Asset)
	if err != nil {
		return out, spot.ErrBalance
	}
	if busy {
		return out, spot.ErrDebit
	}
	confirm := func() error {
		for attempt := 0; attempt < 2; attempt++ {
			decision, err := c.Ledger.Risk.CheckSpot(ctx, req.ClientOrderID, info.Valuation, info.BalanceAt, info.QuoteAt)
			if err != nil {
				return fmt.Errorf("final authorization: %w", err)
			}
			if decision.IncreasedTo == "" {
				return c.current(req, session, decision.Reference)
			}
			// No blocking I/O after the final check. If the mark rises
			// again during the write, this order cannot use the old stamp.
			if attempt != 0 {
				return fmt.Errorf("market valuation changed during confirmation")
			}
			if err := c.Ledger.Orders.RaiseReservation(ctx, req.ClientOrderID, account.Owner, decision.IncreasedTo); err != nil {
				return fmt.Errorf("increased reservation not confirmed")
			}
		}
		return spot.ErrMarket
	}
	out.Owner, out.Release = account.Owner, release
	out.Wallet, out.Asset = account.Wallet, info.Asset
	out.Dispatch = func() error {
		order := orderstore.Key{Provider: req.Provider, Symbol: req.Symbol, ClientOrderID: req.ClientOrderID}
		return c.Ledger.Place(ctx, order, account.Owner, func(bind func(string) error) error {
			if err := venue.Dispatch(ctx, req, confirm, bind); err != nil {
				return fmt.Errorf("submit order to provider %q: %w", req.Provider, err)
			}
			return nil
		})
	}
	return out, nil
}
