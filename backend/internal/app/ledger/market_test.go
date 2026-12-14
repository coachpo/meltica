package ledger_test

import (
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/domain/schema"
)

func TestMarketValuationDoesNotRegressDuringReplay(t *testing.T) {
	ctx := t.Context()
	rm := risk.NewManager(risk.Limits{OrderThrottle: 30, OrderBurst: 10})
	accounts := ledger.Ledger{Risk: rm}
	newer := time.Now()
	earlier := newer.Add(-time.Second)
	for _, evt := range []schema.Event{
		{Type: schema.EventTypeBookSnapshot, Provider: "paper", Symbol: "BTC-USDT", Payload: schema.BookSnapshotPayload{Bids: []schema.PriceLevel{{Price: "99"}}, Asks: []schema.PriceLevel{{Price: "101"}}, LastUpdate: newer}},
		{Type: schema.EventTypeTrade, Provider: "paper", Symbol: "BTC-USDT", Payload: schema.TradePayload{Price: "20", Timestamp: earlier}},
		{Type: schema.EventTypeTicker, Provider: "paper", Symbol: "BTC-USDT", Payload: schema.TickerPayload{LastPrice: "30", Timestamp: earlier}},
	} {
		if err := accounts.Apply(ctx, &evt); err != nil {
			t.Fatal(err)
		}
	}
	price, err := rm.ReserveOrder(ctx, &schema.OrderRequest{Provider: "paper", ClientOrderID: "local", Symbol: "BTC-USDT", Side: schema.TradeSideBuy, Quantity: "1", OrderType: schema.OrderTypeMarket})
	if err != nil || price.String() != "100" {
		t.Fatalf("expected latest market valuation 100 without subscribers, got %s: %v", price, err)
	}
}

func TestInvalidBookRemovesOnlyItsOwnReference(t *testing.T) {
	m := risk.NewManager(risk.Limits{OrderThrottle: 50, OrderBurst: 20})
	l := ledger.Ledger{Risk: m}
	k := schema.MarketKey{Provider: "p", Symbol: "X-Y"}
	now := time.Now()
	book := func(bid, ask string) {
		tick := schema.BookSnapshotPayload{Bids: []schema.PriceLevel{{Price: bid}}, LastUpdate: now}
		if ask != "" {
			tick.Asks = []schema.PriceLevel{{Price: ask}}
		}
		if err := l.Apply(t.Context(), &schema.Event{Provider: k.Provider, Symbol: k.Symbol, Type: schema.EventTypeBookSnapshot, Stream: 1, Payload: tick}); err != nil {
			t.Fatal(err)
		}
	}
	for _, ask := range []string{"", "98", "bad"} {
		book("99", "101")
		if m.Reference(k).Stream != 1 {
			t.Fatal("valid snapshot not observed")
		}
		book("99", ask)
		if m.Reference(k).Stream != 0 {
			t.Fatal("kept invalid midpoint", ask)
		}
	}
	if err := l.Apply(t.Context(), &schema.Event{Provider: k.Provider, Symbol: k.Symbol, Type: schema.EventTypeTrade, Stream: 2, Payload: schema.TradePayload{Price: "101", Timestamp: now}}); err != nil {
		t.Fatal(err)
	}
	book("99", "")
	if m.Reference(k).Stream != 2 {
		t.Fatal("deleted independent trade mark")
	}
}
