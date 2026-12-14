package core

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/schema"
)

// MarketState is a coherent snapshot for one provider and symbol.
type MarketState struct {
	bidText, askText              string
	book                          schema.Signal
	LastPrice, BidPrice, AskPrice float64
	Spread, SpreadPct             float64
	UpdatedAt                     time.Time
}

// GetMarketState never borrows a quote from a different instrument or venue.
func (l *BaseLambda) GetMarketState(key schema.MarketKey) MarketState {
	l.marketMu.RLock()
	state := l.markets[key]
	l.marketMu.RUnlock()
	return state
}

// QuoteSource reads a running connection's public instrument terms without
// exposing the account, an order sender or the full catalog to the script.
type QuoteSource interface {
	PriceIncrement(symbol string) string
	Current(schema.Signal) bool
}

// QuotePrices binds both sides to the same event market. A more recent
// trade does not establish that the independently subscribed book is fresh.
func (l *BaseLambda) QuotePrices(key schema.MarketKey, reference string, adjustments ...string) (market.PricePair, error) {
	var empty market.PricePair
	if _, ok := l.providerSymbols[key.Provider][key.Symbol]; !ok || l.config.QuoteSource == nil {
		return empty, fmt.Errorf("quotes require a scoped market")
	}
	venue := l.config.QuoteSource(key.Provider)
	if venue == nil {
		return empty, fmt.Errorf("quote source unavailable")
	}
	var grid market.QuoteGrid
	grid.Tick = venue.PriceIncrement(key.Symbol)
	if reference == "mid" {
		state := l.GetMarketState(key)
		if !venue.Current(state.book) {
			return empty, fmt.Errorf("order book is not current")
		}
		if l.riskManager != nil {
			if err := l.riskManager.CheckQuoteTime(state.book.At); err != nil {
				return empty, fmt.Errorf("quote: %w", err)
			}
		}
		grid.Bid, grid.Ask = state.bidText, state.askText
	}
	prices, err := grid.Prices(reference, adjustments...)
	if err != nil {
		return empty, fmt.Errorf("quote: %w", err)
	}
	return prices, nil
}

func parsePrice(value string) float64 {
	v, err := strconv.ParseFloat(value, 64)
	if err != nil || v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

// Preserve the last trade across book updates but never retain a vanished
// side of the book. The ledger, not the VM, owns shared risk references.
func (l *BaseLambda) quote(evt *schema.Event, last, bid, ask string, replaceBook bool) {
	key := schema.MarketKey{Provider: evt.Provider, Symbol: evt.Symbol}
	l.marketMu.Lock()
	state := l.markets[key]
	if price := parsePrice(last); price > 0 {
		state.LastPrice = price
	}
	if replaceBook {
		state.bidText, state.askText, state.book = bid, ask, evt.Signal()
		state.BidPrice = parsePrice(bid)
		state.AskPrice = parsePrice(ask)
		state.Spread = 0
		state.SpreadPct = 0
		if state.BidPrice > 0 && state.AskPrice > 0 {
			state.Spread = state.AskPrice - state.BidPrice
			state.SpreadPct = state.Spread / state.BidPrice * 100
		}
	}
	state.UpdatedAt = time.Now()
	l.markets[key] = state
	l.marketMu.Unlock()
}

func (l *BaseLambda) handleTrade(ctx context.Context, evt *schema.Event) {
	payload, ok := evt.Payload.(schema.TradePayload)
	if !ok {
		return
	}
	price := parsePrice(payload.Price)
	if price == 0 {
		return
	}
	l.quote(evt, payload.Price, "", "", false)
	l.strategy.OnTrade(ctx, evt, payload, price)
}

func (l *BaseLambda) handleTicker(ctx context.Context, evt *schema.Event) {
	payload, ok := evt.Payload.(schema.TickerPayload)
	if !ok {
		return
	}
	l.quote(evt, payload.LastPrice, payload.BidPrice, payload.AskPrice, true)
	l.strategy.OnTicker(ctx, evt, payload)
}

func (l *BaseLambda) handleBookSnapshot(ctx context.Context, evt *schema.Event) {
	payload, ok := evt.Payload.(schema.BookSnapshotPayload)
	if !ok {
		return
	}
	var bid, ask string
	if len(payload.Bids) > 0 {
		bid = payload.Bids[0].Price
	}
	if len(payload.Asks) > 0 {
		ask = payload.Asks[0].Price
	}
	l.quote(evt, "", bid, ask, true)
	l.strategy.OnBookSnapshot(ctx, evt, payload)
}
