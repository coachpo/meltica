// Package ledger applies account events before best-effort strategy fan-out.
package ledger

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/outboxstore"
	"github.com/coachpo/meltica/internal/domain/schema"
)

// Ledger shares the same controls and order store as the submitting strategies.
type Ledger struct {
	placements sync.Map // orderstore.Key → *placement
	projection sync.Mutex
	Orders     orderstore.Store
	Risk       *risk.Manager
}

// Restore must run before either outbox replay or provider startup.
func (l *Ledger) Restore(ctx context.Context) error {
	exposure, err := l.Orders.LoadExposure(ctx)
	if err != nil {
		return fmt.Errorf("load exposure: %w", err)
	}
	// Terminal rows are no longer in Open. A successful exposure read
	// already included their fills. Never count them again on recovery.
	if pending := l.Risk.PendingIDs(); len(pending) > 0 {
		rows, err := l.Orders.OpenOrders(ctx, pending)
		if err != nil {
			return fmt.Errorf("recover pending projections: %w", err)
		}
		for _, prior := range rows {
			if schema.ExecReportState(prior.State).Terminal() {
				if !l.Risk.TerminalCoversPending(prior.ClientOrderID, prior.Filled, prior.Average) {
					return fmt.Errorf("stored terminal below pending fill quantity")
				}
				l.Risk.ReleaseOrder(prior.ClientOrderID)
			}
		}
	}
	if err := l.Risk.Restore(exposure); err != nil {
		return fmt.Errorf("restore exposure: %w", err)
	}
	return nil
}

// Apply marks market references exactly once per handoff and commits account state even if the submitting strategy has stopped.
// An error leaves the event in the outbox for retry. Only a new transition
// is routed to its owner; duplicate reports do not trigger strategy callbacks.
func (l *Ledger) Apply(ctx context.Context, evt *schema.Event) error {
	switch payload := evt.Payload.(type) {
	case schema.TradePayload:
		l.markPrice(evt, payload.Timestamp, payload.Price, "", "")
	case schema.TickerPayload:
		l.markPrice(evt, payload.Timestamp, payload.LastPrice, payload.BidPrice, payload.AskPrice)
	case schema.BookSnapshotPayload:
		if len(payload.Bids) > 0 && len(payload.Asks) > 0 {
			l.markPrice(evt, payload.LastUpdate, "", payload.Bids[0].Price, payload.Asks[0].Price)
		} else {
			l.markPrice(evt, payload.LastUpdate, "", "", "")
		}
	case schema.BalanceUpdatePayload:
		at := eventTime(payload.Timestamp, evt.EmitTS)
		if err := l.Orders.UpsertBalance(ctx, orderstore.BalanceSnapshot{
			Provider: evt.Provider, Asset: strings.ToUpper(strings.TrimSpace(payload.Currency)),
			Total: payload.Total, Available: payload.Available, SnapshotAt: at.UnixMilli(),
			Metadata: map[string]any{"symbol": evt.Symbol},
		}); err != nil {
			return fmt.Errorf("persist balance: %w", err)
		}
	case schema.ExecReportPayload:
		evt.ConsumerID = ""
		if payload.ClientOrderID == "" {
			return nil
		}
		_, err := l.applyReport(ctx, evt, payload, nil)
		return err
	}
	return nil
}

func (l *Ledger) markPrice(evt *schema.Event, at time.Time, last, bid, ask string) {
	if evt.Replayed {
		return
	}
	market := schema.MarketKey{Provider: evt.Provider, Symbol: evt.Symbol}
	signal := evt.Signal()
	if !at.IsZero() {
		signal.At = at
	}
	if signal.At.UnixMilli() <= 0 {
		l.Risk.Invalidate(market, signal)
		return
	}
	price, err := decimal.NewFromString(last)
	if err != nil || !price.IsPositive() {
		b, be := decimal.NewFromString(bid)
		a, ae := decimal.NewFromString(ask)
		if be != nil || ae != nil || !b.IsPositive() || !a.GreaterThan(b) {
			l.Risk.Invalidate(market, signal)
			return
		}
		price = b.Add(a).Mul(decimal.New(5, -1))
	}
	l.Risk.ObserveMarketPrice(market, price, signal)
}

func eventTime(at, emitted time.Time) time.Time {
	if !at.IsZero() {
		return at
	}
	if !emitted.IsZero() {
		return emitted
	}
	return time.Now()
}

// Lookup binds a private read to the order and conflicts it can resolve.
type Lookup struct {
	ledger *Ledger
	key    orderstore.Key
	fence  uint64
}

// BeginLookup must precede the signed network read. Do not hold the
// projection lock while the exchange is answering.
func (l *Ledger) BeginLookup(key orderstore.Key) Lookup {
	return Lookup{ledger: l, key: key, fence: l.Risk.LookupFence(key.ClientOrderID)}
}

// Confirm projects an authenticated lookup without a strategy callback.
// A new conflict while the lookup was in flight requires another read.
func (lookup Lookup) Confirm(ctx context.Context, report schema.ExecReportPayload) (schema.ExecReportState, error) {
	if report.ClientOrderID != lookup.key.ClientOrderID {
		return "", fmt.Errorf("order ID changed during lookup")
	}
	evt := new(schema.Event)
	evt.Provider, evt.Symbol = lookup.key.Provider, lookup.key.Symbol
	return lookup.ledger.applyReport(ctx, evt, report, &lookup)
}

// ErrAwaitingIdentity leaves an otherwise valid receipt in the outbox.
// The original client ID must be verified before projecting or discarding it.
var ErrAwaitingIdentity = errors.New("unbound report requires an authenticated lookup")

// A report that could not even be bound to a local row may fence an
// order but cannot authenticate itself on replay. A signed read using
// the original client ID can disprove a provisional external ID.
func (l *Ledger) verifyCandidate(ctx context.Context, tx orderstore.Tx, order orderstore.Progress, report schema.ExecReportPayload, lookup *Lookup) error {
	id := report.ClientOrderID
	candidate := l.Risk.CandidateID(id)
	if candidate == "" || order.ExternalReference != "" {
		return nil
	}
	claimed, err := tx.VenueIDAlreadyBound(ctx, order.ID, candidate)
	if err != nil {
		return fmt.Errorf("lookup candidate ownership: %w", err)
	}
	if claimed {
		l.Risk.ResolveCandidate(id, candidate, "")
		if candidate == report.ExchangeOrderID {
			return errors.Join(outboxstore.ErrQuarantine, orderstore.ErrVenueIdentity)
		}
		return nil
	}
	if lookup == nil {
		return ErrAwaitingIdentity
	}
	if candidate == report.ExchangeOrderID {
		return nil
	}
	claimed, err = tx.VenueIDAlreadyBound(ctx, order.ID, report.ExchangeOrderID)
	if err != nil {
		return fmt.Errorf("lookup authenticated order ownership: %w", err)
	}
	if claimed {
		return errors.Join(outboxstore.ErrQuarantine, orderstore.ErrVenueIdentity)
	}
	l.Risk.ResolveCandidate(id, candidate, report.ExchangeOrderID)
	return nil
}

func (l *Ledger) applyReport(ctx context.Context, evt *schema.Event, report schema.ExecReportPayload, lookup *Lookup) (schema.ExecReportState, error) {
	key := orderstore.Key{Provider: evt.Provider, Symbol: evt.Symbol, ClientOrderID: report.ClientOrderID}
	if inFlight, ok := l.placements.Load(key); ok {
		release, err := inFlight.(*placement).await(ctx, report)
		if err != nil {
			return "", err
		}
		if release != nil {
			defer release()
		}
	}
	// Fence the interval after the row unlocks but before the in-memory
	// projection is confirmed or marked pending. REST and WS can race.
	l.projection.Lock()
	defer l.projection.Unlock()
	if lookup != nil && lookup.fence != l.Risk.LookupFence(key.ClientOrderID) {
		return "", fmt.Errorf("order evidence changed during lookup")
	}
	var owner string
	var applied, validated, retired, previouslyDisproved bool
	var recorded *schema.ExecReportPayload
	err := l.Orders.WithTransaction(ctx, func(ctx context.Context, tx orderstore.Tx) error {
		order, found, err := tx.LockOrder(ctx, key)
		if err != nil {
			return fmt.Errorf("find report order: %w", err)
		}
		if !found {
			return nil
		}
		// A re-delivered provisional ID already disproved by a signed read
		// is not fresh contradictory evidence. Keep it quarantined without
		// reopening the gate barrier on the verified order.
		if evt.Replayed && order.ExternalReference != "" && report.ExchangeOrderID != "" && report.ExchangeOrderID != order.ExternalReference && order.Metadata["disprovedCandidate"] == report.ExchangeOrderID {
			previouslyDisproved = true
			return fmt.Errorf("%w: provisional ID already disproved", outboxstore.ErrQuarantine)
		}
		pendingID := l.Risk.PendingReceipt(report.ClientOrderID)
		if !order.Accepts(report) || pendingID != "" && pendingID != report.ExchangeOrderID {
			return fmt.Errorf("%w: execution report does not match stored order terms or cumulative state", outboxstore.ErrQuarantine)
		}
		if err := l.verifyCandidate(ctx, tx, order, report, lookup); err != nil {
			return err
		}
		// The outbox can commit before the first projection or its
		// checkpoint. An unbound replay is only a candidate, even if
		// the restored journal has not seen this venue ID before.
		if evt.Replayed && order.ExternalReference == "" && pendingID == "" {
			return ErrAwaitingIdentity
		}
		pending := l.Risk.PendingEvidence(report.ClientOrderID)
		proofs, err := fillBoundaries(order, report, pending.Boundaries)
		if err != nil {
			return err
		}
		validated = true
		owner, retired = order.OriginID, order.Retired
		previous := schema.ExecReportState(order.State)
		// If COMMIT succeeded but its response was lost, replay must repair
		// the reservation from the locked row without replaying callbacks.
		stored := new(schema.ExecReportPayload)
		stored.ExchangeOrderID = order.ExternalReference
		stored.ClientOrderID = key.ClientOrderID
		stored.State = previous
		stored.FilledQuantity, _ = order.Metadata["filledQuantity"].(string)
		stored.AvgFillPrice, _ = order.Metadata["avgFillPrice"].(string)
		recorded = stored
		if prevQty, hasFill := funds.Amount(stored.FilledQuantity); hasFill && prevQty.IsPositive() && stored.AvgFillPrice != "" && funds.SameAmount(report.FilledQuantity, stored.FilledQuantity) && !funds.SameAmount(report.AvgFillPrice, stored.AvgFillPrice) {
			return fmt.Errorf("%w: changed average at the same cumulative quantity", outboxstore.ErrQuarantine)
		}
		if !previous.Terminal() && report.State.Terminal() {
			if report.FilledQuantity == "" {
				report.FilledQuantity, report.AvgFillPrice = stored.FilledQuantity, stored.AvgFillPrice
				if !l.Risk.TerminalCoversPending(report.ClientOrderID, report.FilledQuantity, report.AvgFillPrice) {
					// An earlier durable partial may still fill the missing fields.
					return fmt.Errorf("terminal report omits unconfirmed fills")
				}
			} else if !l.Risk.TerminalCoversPending(report.ClientOrderID, report.FilledQuantity, report.AvgFillPrice) {
				return fmt.Errorf("%w: terminal contradicts unconfirmed fills", outboxstore.ErrQuarantine)
			}
		}
		if previous.Terminal() || report.State == schema.ExecReportStateACK && (previous == schema.ExecReportStateACK || previous == schema.ExecReportStatePARTIAL) {
			return completeFee(ctx, tx, order, key, report)
		}
		at := eventTime(report.Timestamp, evt.EmitTS)
		fill, stale, err := incrementalFill(order, key, report, at)
		if err != nil {
			return err
		}
		if stale {
			return completeFee(ctx, tx, order, key, report)
		}
		meta := map[string]any{"exchangeOrderId": report.ExchangeOrderID, "remainingQty": report.RemainingQty}
		if pending.Disproved != "" {
			meta["disprovedCandidate"] = pending.Disproved
		}
		if len(proofs) > 0 {
			meta["fillBoundaries"] = proofs
		}
		if report.FilledQuantity != "" {
			meta["filledQuantity"] = report.FilledQuantity
		}
		if report.AvgFillPrice != "" {
			meta["avgFillPrice"] = report.AvgFillPrice
		}
		if report.RejectReason != nil {
			meta["rejectReason"] = *report.RejectReason
		}
		if report.CommissionAmount != "" {
			meta["commissionAmount"] = report.CommissionAmount
			meta["commissionAsset"] = report.CommissionAsset
		}
		timestamp := at.UnixMilli()
		update := orderstore.OrderUpdate{
			OnlyPending: false,
			ID:          order.ID, State: string(report.State), ExternalReference: report.ExchangeOrderID,
			AcknowledgedAt: &timestamp, CompletedAt: nil, Metadata: meta,
		}
		if report.State.Terminal() {
			update.CompletedAt = &timestamp
		}
		if err := tx.UpdateOrder(ctx, update); err != nil {
			return fmt.Errorf("order update: %w", err)
		}
		if len(report.Matches) > 0 {
			if err := recordMatches(ctx, tx, order, key, report, fill != nil); err != nil {
				return err
			}
		} else if fill != nil {
			if err := recordCumulative(ctx, tx, order, key, report, *fill, proofs, pending.TradeEnds); err != nil {
				return fmt.Errorf("record execution: %w", err)
			}
		}
		recorded = &report
		applied = true
		return nil
	})
	if err != nil {
		if errors.Is(err, orderstore.ErrVenueIdentity) && !errors.Is(err, outboxstore.ErrQuarantine) {
			l.Risk.ResolveCandidate(key.ClientOrderID, report.ExchangeOrderID, "")
			err = errors.Join(outboxstore.ErrQuarantine, err)
		}
		if errors.Is(err, outboxstore.ErrQuarantine) {
			if !previouslyDisproved {
				l.Risk.RequireLookup(key)
			}
		} else {
			l.Risk.ProjectionPending(key, report, validated)
		}
		return "", fmt.Errorf("apply execution report: %w", err)
	}
	if recorded != nil {
		apply := l.Risk.HandleExecution
		if lookup != nil {
			apply = l.Risk.ConfirmLookup
		}
		apply(owner, key.Provider, key.Symbol, *recorded)
	}
	if applied && !retired {
		evt.ConsumerID = owner
	}
	if recorded != nil {
		return recorded.State, nil
	}
	return "", nil
}

// A REST acknowledgement can carry the fill before its fee arrives on the
// account stream. Only fill a missing fee on the same recorded execution.
func completeFee(ctx context.Context, tx orderstore.Tx, order orderstore.Progress, key orderstore.Key, report schema.ExecReportPayload) error {
	if len(report.Matches) > 0 {
		return recordMatches(ctx, tx, order, key, report, false)
	}
	if report.CommissionAmount == "" || report.CommissionAsset == "" {
		return nil
	}
	filled, err := decimal.NewFromString(report.FilledQuantity)
	if err != nil {
		return fmt.Errorf("commission fill quantity: %w", err)
	}
	if !filled.IsPositive() {
		return nil
	}
	if err := tx.CompleteExecutionFee(ctx, order.ID, filled.String(), report.CommissionAmount, report.CommissionAsset, report.LastQuantity); err != nil {
		return fmt.Errorf("complete fee: %w", err)
	}
	return nil
}

// A venue can send the same cumulative fill over REST and WebSocket, with
// different local event IDs. Only the increase in cumulative value is new.
func incrementalFill(order orderstore.Progress, key orderstore.Key, report schema.ExecReportPayload, at time.Time) (*orderstore.Execution, bool, error) {
	if report.FilledQuantity == "" && report.State != schema.ExecReportStateFILLED && report.State != schema.ExecReportStatePARTIAL {
		return nil, false, nil
	}
	current, err := decimal.NewFromString(report.FilledQuantity)
	if err != nil || current.IsNegative() {
		return nil, false, fmt.Errorf("invalid cumulative fill quantity %q", report.FilledQuantity)
	}
	quantity, err := decimal.NewFromString(order.Quantity)
	if err != nil || current.GreaterThan(quantity) {
		return nil, false, fmt.Errorf("cumulative fill %q exceeds order quantity %q", report.FilledQuantity, order.Quantity)
	}
	if (report.State == schema.ExecReportStateFILLED || report.State == schema.ExecReportStatePARTIAL) && current.IsZero() {
		return nil, false, fmt.Errorf("fill must have positive cumulative quantity")
	}
	previous := decimal.Zero
	if raw, ok := order.Metadata["filledQuantity"].(string); ok {
		previous, err = decimal.NewFromString(raw)
		if err != nil {
			return nil, false, fmt.Errorf("previous fill: %w", err)
		}
	}
	delta := current.Sub(previous)
	if delta.IsNegative() || delta.IsZero() && report.State == schema.ExecReportStatePARTIAL {
		return nil, true, nil
	}
	if delta.IsZero() {
		return nil, false, nil
	}
	price, err := decimal.NewFromString(report.AvgFillPrice)
	if err != nil || !price.IsPositive() {
		return nil, false, fmt.Errorf("invalid cumulative fill price %q", report.AvgFillPrice)
	}
	if previous.IsPositive() {
		raw, _ := order.Metadata["avgFillPrice"].(string)
		lastPrice, err := decimal.NewFromString(raw)
		if err != nil {
			return nil, false, fmt.Errorf("previous average price: %w", err)
		}
		price = current.Mul(price).Sub(previous.Mul(lastPrice)).DivRound(delta, 36)
		if !price.IsPositive() {
			return nil, false, fmt.Errorf("%w: non-positive incremental fill price", outboxstore.ErrQuarantine)
		}
	}
	fill := &orderstore.Execution{
		OrderID: order.ID, Provider: key.Provider, ExecutionID: current.String(), Quantity: delta.String(),
		Price: price.String(), Fee: nil, FeeAsset: nil, Liquidity: "", TradedAt: at.UnixMilli(),
		Metadata: map[string]any{"remainingQty": report.RemainingQty, "state": report.State, "eventSymbol": key.Symbol},
	}
	if report.CommissionAmount != "" && report.CommissionAsset != "" && (report.LastQuantity == "" || funds.SameAmount(report.LastQuantity, delta.String())) {
		fill.Fee, fill.FeeAsset = &report.CommissionAmount, &report.CommissionAsset
	}
	return fill, false, nil
}

// FinishLocalRejection conditionally completes a failed compensating
// transaction. Unknown network outcomes never receive this journal mark.
func (l *Ledger) FinishLocalRejection(ctx context.Context, key orderstore.Key) error {
	l.projection.Lock()
	defer l.projection.Unlock()
	var compensated bool
	err := l.Orders.WithTransaction(ctx, func(ctx context.Context, tx orderstore.Tx) error {
		o, exists, err := tx.LockOrder(ctx, key)
		if err != nil {
			return fmt.Errorf("lock pending order: %w", err)
		}
		if !exists || o.State != "PENDING" || o.ExternalReference != "" || o.Metadata["awaitingDispatch"] != true && !l.Risk.IsLocalRejection(key.ClientOrderID) {
			return fmt.Errorf("pending order changed")
		}
		at := time.Now().UnixMilli()
		update := orderstore.OrderUpdate{ID: o.ID, State: "REJECTED", OnlyPending: true, ExternalReference: "", AcknowledgedAt: nil, CompletedAt: &at, Metadata: map[string]any{"localRejection": true}}
		if err := tx.UpdateOrder(ctx, update); err != nil {
			return fmt.Errorf("compensate order: %w", err)
		}
		compensated = true
		return nil
	})
	if err != nil {
		// If COMMIT succeeded, this terminal row is no longer in the open list.
		// Keep it in the lookup set until the durable state can be verified.
		if compensated {
			l.Risk.LocalRejectionPending(key.ClientOrderID)
		}
		return fmt.Errorf("recover rejection: %w", err)
	}
	l.Risk.ReleaseOrder(key.ClientOrderID)
	return nil
}
