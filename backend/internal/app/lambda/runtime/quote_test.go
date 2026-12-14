package runtime

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/config"
)

type quoteVenue struct {
	recordingVenue
	tick         map[string]string
	disconnected atomic.Bool
}

func (v *quoteVenue) PriceIncrement(symbol string) string { return v.tick[symbol] }
func (v *quoteVenue) Current(signal schema.Signal) bool {
	return signal.Stream == 1 && !(v.disconnected.Load() && signal.Feed == schema.EventTypeTicker)
}

type quoteCatalog map[string]*quoteVenue

func (c quoteCatalog) Provider(name string) (provider.Instance, bool) { p, ok := c[name]; return p, ok }

func TestQuoteInputsUseTheOriginalBookAndScopedMetadata(t *testing.T) {
	m, _, logs, venue := newCallbackManager(t)
	a := &quoteVenue{recordingVenue: venue, tick: map[string]string{"BTC-USDT": "0.1", "ETH-USDT": "0.05"}}
	b := &quoteVenue{recordingVenue: venue, tick: map[string]string{"BTC-USDT": "0.01"}}
	m.providers = quoteCatalog{"paper": a, "other": b}
	stageCallback(t, m, `module.exports={
      metadata:{name:"tick-probe",displayName:"Tick probe",tag:"fixture",events:["Trade","Ticker"]},
      create({runtime,helpers:{log}}){return {
        wantsCrossProviderEvents:true,
        onTicker(){log("book loaded")},
        onTrade(_,e,p){
          try{
            const pair=runtime.quotePrices(p.price==="1"?"mid":p.price,"10bps");
            log(e.provider,e.symbol,pair.base,pair.buy,pair.sell)
          }catch(err){log("unavailable")}
        }
      }}
    }`)
	spec := config.LambdaSpec{ID: "tick-view", Strategy: config.LambdaStrategySpec{Identifier: "tick-probe"}, ProviderSymbols: map[string]config.ProviderSymbols{"paper": {Symbols: []string{"BTC-USDT", "ETH-USDT", "LTC-USDT"}}, "other": {Symbols: []string{"BTC-USDT"}}}}
	if _, err := m.Create(spec); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(t.Context(), spec.ID); err != nil {
		t.Fatal(err)
	}
	quoteAt := time.Now()
	check := func(alias, symbol string, kind schema.EventType, payload any, want string) {
		t.Helper()
		e, err := m.pools.BorrowEventInst(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		e.Type, e.Stream, e.Private, e.Provider, e.Symbol, e.Payload, e.IngestTS = kind, 1, 2, alias, symbol, payload, time.Now()
		if kind == schema.EventTypeTicker {
			e.IngestTS = quoteAt
		}
		if err := m.bus.Publish(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		if got := logs.next(t); got != want {
			t.Fatalf("%s/%s: %q, want %q", alias, symbol, got, want)
		}
	}
	check("paper", "BTC-USDT", schema.EventTypeTrade, schema.TradePayload{Price: "1"}, "unavailable")
	check("paper", "BTC-USDT", schema.EventTypeTicker, schema.TickerPayload{BidPrice: "99.9999999999999998", AskPrice: "100.0000000000000004", LastPrice: "100"}, "book loaded")
	check("paper", "BTC-USDT", schema.EventTypeTrade, schema.TradePayload{Price: "1"}, "paper BTC-USDT 100.0000000000000001 99.9 100.2")
	check("other", "BTC-USDT", schema.EventTypeTrade, schema.TradePayload{Price: "1"}, "unavailable")
	check("other", "BTC-USDT", schema.EventTypeTrade, schema.TradePayload{Price: "100.067"}, "other BTC-USDT 100.067 99.96 100.17")
	check("paper", "ETH-USDT", schema.EventTypeTrade, schema.TradePayload{Price: "100.067"}, "paper ETH-USDT 100.067 99.95 100.2")
	check("paper", "LTC-USDT", schema.EventTypeTrade, schema.TradePayload{Price: "100"}, "unavailable")
	limits := m.riskManager.Limits()
	limits.PreTrade.MaxPriceAge = time.Minute
	m.riskManager.UpdateLimits(limits)
	quoteAt = time.Now().Add(-2 * time.Minute)
	check("paper", "BTC-USDT", schema.EventTypeTicker, schema.TickerPayload{BidPrice: "99", AskPrice: "101", LastPrice: "100"}, "book loaded")
	check("paper", "BTC-USDT", schema.EventTypeTrade, schema.TradePayload{Price: "1"}, "unavailable")
	quoteAt = time.Now()
	check("paper", "BTC-USDT", schema.EventTypeTicker, schema.TickerPayload{BidPrice: "99", AskPrice: "101", LastPrice: "100"}, "book loaded")
	check("paper", "BTC-USDT", schema.EventTypeTrade, schema.TradePayload{Price: "1"}, "paper BTC-USDT 100 99.9 100.1")
	a.disconnected.Store(true)
	check("paper", "BTC-USDT", schema.EventTypeTrade, schema.TradePayload{Price: "1"}, "unavailable")
	if err := m.Stop(spec.ID); err != nil {
		t.Fatal(err)
	}
	if len(venue.orders) != 0 {
		t.Fatal("computing a quote sent an order")
	}
}

func TestAlignedOrderReachesOnlyTheScopedTestVenue(t *testing.T) {
	m, _, logs, venue := newCallbackManager(t)
	source := &quoteVenue{recordingVenue: venue, tick: map[string]string{"BTC-USDT": "0.1"}}
	m.providers = quoteCatalog{"paper": source}
	stageCallback(t, m, `module.exports={
   metadata:{name:"direction-probe",displayName:"Direction probe",tag:"sample",events:["Trade"]},
   create({runtime,helpers}){return {onTrade(_,event,trade){
      const quote=runtime.quotePrices(trade.price,"50bps")
      runtime.submitOrder(event.provider,"sell","0.1",quote.sell,event.symbol)
      helpers.log("routed",quote.sell)
   }}}
 }`)
	spec := config.LambdaSpec{ID: "tick-live-mock", Strategy: config.LambdaStrategySpec{Identifier: "direction-probe", Config: map[string]any{"dry_run": false}}, ProviderSymbols: map[string]config.ProviderSymbols{"paper": {Symbols: []string{"BTC-USDT"}}}}
	if _, err := m.Create(spec); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(t.Context(), spec.ID); err != nil {
		t.Fatal(err)
	}
	emitMarket(t, m, schema.EventTypeTrade, "BTC-USDT", schema.TradePayload{Price: "100"})
	if got := logs.next(t); got != "routed 100.5" {
		t.Fatal(got)
	}
	if err := m.Stop(spec.ID); err != nil {
		t.Fatal(err)
	}
	if len(venue.orders) != 1 {
		t.Fatal("unexpected dispatch count", len(venue.orders))
	}
	got := <-venue.orders
	if got.Price == nil || *got.Price != "100.5" || got.Quantity != "0.1" || got.Side != schema.TradeSideSell || got.Provider != "paper" || got.Symbol != "BTC-USDT" {
		t.Fatal("order did not preserve the exact proposal", got)
	}
}
