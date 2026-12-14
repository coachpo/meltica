package risk

import (
	"cmp"
	"fmt"
	"maps"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
)

// Restore reconstructs the gateway's positions and open order reservations
// before processing new requests. A partial snapshot must never become active.
func (m *Manager) Restore(exposure orderstore.Exposure) error {
	positions := make(map[string]decimal.Decimal, len(exposure.Positions))
	for symbol, raw := range exposure.Positions {
		quantity, err := decimal.NewFromString(raw)
		if err != nil {
			return fmt.Errorf("position %s: %w", symbol, err)
		}
		positions[symbol] = quantity
	}
	orders := make(map[string]*orderState, len(exposure.Open))
	inflight := make(map[string]int)
	for _, open := range exposure.Open {
		if _, exists := orders[open.ClientOrderID]; exists {
			return fmt.Errorf("duplicate open order %s", open.ClientOrderID)
		}
		quantity, err := decimal.NewFromString(open.Quantity)
		if err != nil || !quantity.IsPositive() {
			return fmt.Errorf("open order %s: invalid quantity", open.ClientOrderID)
		}
		filled, err := decimal.NewFromString(open.Filled)
		if err != nil || filled.IsNegative() || filled.GreaterThan(quantity) {
			return fmt.Errorf("open order %s: invalid filled quantity", open.ClientOrderID)
		}
		price := decimal.Zero
		if open.Price != "" {
			price, err = decimal.NewFromString(open.Price)
			if err != nil || !price.IsPositive() {
				return fmt.Errorf("open order %s: invalid price", open.ClientOrderID)
			}
		}
		var side schema.TradeSide
		switch strings.ToUpper(open.Side) {
		case "BUY":
			side = schema.TradeSideBuy
		case "SELL":
			side = schema.TradeSideSell
		default:
			return fmt.Errorf("open order %s: invalid side", open.ClientOrderID)
		}
		var unverified schema.Signal
		orders[open.ClientOrderID] = &orderState{
			boundaries: maps.Clone(open.Boundaries), conflicts: 0,
			external: cmp.Or(m.PendingReceipt(open.ClientOrderID), open.ExternalReference), confirmed: open.State == "ACK" || open.State == "PARTIAL", signal: unverified, market: strings.EqualFold(open.Type, string(schema.OrderTypeMarket)), instance: open.OriginID, provider: open.Provider,
			symbol: open.Symbol, side: side, quantity: quantity, filled: filled, limitPx: price, generation: 0,
		}
		inflight[open.Symbol]++
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.interrupted {
		// Both the order transaction and the last gate checkpoint can
		// fail in a single outage. Old ACKs are not verified buying power.
		defer m.commitGateLocked(m.checkpoint())
		for _, open := range exposure.Open {
			// A dispatched PENDING may have an ACK waiting in the outbox.
			// A replay is not a new account lookup.
			id := open.ClientOrderID
			needed := m.pending[id]
			if !orders[id].confirmed && (open.AwaitingDispatch || needed.LocalRejection) {
				continue
			}
			needed.NeedsLookup = true
			if orders[id].filled.GreaterThan(needed.Quantity) {
				recordBoundary(&needed, orders[id].filled, open.Average)
			}
			m.pending[id] = needed
		}
		m.interrupted = false
	}
	m.positions = positions
	m.orders = orders
	m.inflight = inflight
	return nil
}
