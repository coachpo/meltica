package risk

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coachpo/meltica/internal/domain/schema"
	json "github.com/goccy/go-json"
	"github.com/shopspring/decimal"
)

func TestPreTradeFullReplacementAndUnits(t *testing.T) {
	cfg := schema.RiskConfig{MaxPositionSize: "250", MaxNotionalValue: "50000", NotionalCurrency: "USDT", OrderThrottle: 5, OrderBurst: 3}
	limits, err := ParseLimits(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if p := limits.Config().PreTrade; p.Orders == nil || p.MaxSignalAge != "" || p.MaxPriceAge != "" || p.MaxBalanceAge != "" || p.MaxThrottleWait != "" {
		t.Fatal(p)
	}
	p := schema.PreTradeConfig{MaxSignalAge: "1s", MaxPriceAge: "4s", MaxThrottleWait: "500ms", MaxBalanceAge: "2s", Orders: []schema.OrderLimitConfig{{Provider: "first", Symbol: "BTC-USDT", MaxQuantity: "0.001", MaxNotional: "100.01"}, {Provider: "First", Symbol: "BTC-USDT", MaxNotional: "101"}}}
	cfg.PreTrade = p
	limits, err = ParseLimits(cfg)
	if err != nil || !reflect.DeepEqual(limits.Config().PreTrade, p) {
		t.Fatal(limits, err)
	}
	m := NewManager(limits)
	limits.PreTrade.Orders[0].Market.Provider = "other"
	out := m.Limits()
	out.PreTrade.Orders[0].MaxQuantity = decimal.NewFromInt(99)
	saved, _ := m.Snapshot()
	if !reflect.DeepEqual(saved.PreTrade, p) {
		t.Fatal("mutated limits through caller", saved)
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	var restored schema.RiskConfig
	if err := json.Unmarshal(raw, &restored); err != nil || !reflect.DeepEqual(restored, saved) {
		t.Fatal(restored, err)
	}
	for _, field := range []string{"preTrade", "maxSignalAge", "maxPriceAge", "maxBalanceAge", "maxThrottleWait", "orders", "maxNotional", "maxQuantity", "provider", "symbol"} {
		invalid := strings.Replace(string(raw), `"`+field+`":`, `"extra":`, 1)
		if err := json.Unmarshal([]byte(invalid), &restored); err == nil {
			t.Fatal("missing", field)
		}
	}
	for _, bad := range []schema.PreTradeConfig{
		{Orders: []schema.OrderLimitConfig{{Provider: "desk/main", Symbol: "X-Y", MaxQuantity: "1"}}},
		{MaxSignalAge: "-1s"}, {MaxBalanceAge: "0s"}, {MaxPriceAge: "1 minute"}, {MaxThrottleWait: "500"},
		{Orders: []schema.OrderLimitConfig{{Provider: "p", Symbol: "X-Y"}}},
		{Orders: []schema.OrderLimitConfig{{Provider: "p", Symbol: "", MaxNotional: "1"}}},
		{Orders: []schema.OrderLimitConfig{{Provider: "p", Symbol: "X-Y", MaxNotional: "0"}}},
		{Orders: []schema.OrderLimitConfig{{Provider: "p", Symbol: "X-Y", MaxQuantity: "false"}}},
		{Orders: []schema.OrderLimitConfig{{Provider: "p", Symbol: "X-Y", MaxNotional: "1"}, {Provider: " p", Symbol: "x-y", MaxQuantity: "2"}}},
	} {
		cfg.PreTrade = bad
		if _, err := ParseLimits(cfg); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestSingleOrderExposureAndDecimalBoundaries(t *testing.T) {
	k := schema.MarketKey{Provider: "first", Symbol: "X-USD"}
	m := NewManager(Limits{OrderThrottle: 100, OrderBurst: 20, PreTrade: PreTrade{Orders: []OrderLimit{{Market: k, MaxQuantity: decimal.NewFromInt(2), MaxNotional: decimal.NewFromInt(20)}}}})
	check := func(id, provider, qty, px, reason string, side schema.TradeSide) {
		t.Helper()
		req := schema.OrderRequest{Provider: provider, Symbol: k.Symbol, ClientOrderID: id, Side: side, Quantity: qty, OrderType: schema.OrderTypeLimit, Price: &px}
		_, err := m.ReserveOrder(t.Context(), &req)
		if reason == "" && err != nil || reason != "" && (err == nil || !strings.Contains(err.Error(), reason)) {
			t.Fatal(id, err)
		}
	}
	check("net", "first", "2", "10", "", schema.TradeSideBuy)
	m.HandleExecution("", "first", "X-USD", schema.ExecReportPayload{ClientOrderID: "net", State: schema.ExecReportStateFILLED, FilledQuantity: "2"})
	check("too-large", "first", "2.00000000000000001", "1", "quantity", schema.TradeSideSell)
	check("too-expensive", "first", "1", "20.000000000000000001", "notional", schema.TradeSideSell)
	check("allowed", "first", "2", "10", "", schema.TradeSideSell)
	check("not-cross-provider", "First", "3", "10", "", schema.TradeSideSell)
	if _, s := m.Snapshot(); s.BreachCount != 2 {
		t.Fatal(s)
	}
}

func TestDispatchRereadsPriceAndEnforcesConfiguredAges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, name := range []string{"signal", "reference price", "account balance", "order notional", "outside allowable band", "unchanged"} {
			p := PreTrade{}
			switch name {
			case "signal":
				p.MaxSignalAge = time.Second
			case "reference price":
				p.MaxPriceAge = time.Second
			case "account balance":
				p.MaxBalanceAge = time.Second
			}
			k := schema.MarketKey{Provider: "a", Symbol: "X-USD"}
			p.Orders = []OrderLimit{{Market: k, MaxNotional: decimal.NewFromInt(101)}}
			m := NewManager(Limits{OrderThrottle: 10, OrderBurst: 3, PreTrade: p, PriceBandPercent: 1})
			started := time.Now()
			sig := schema.Signal{Provider: "a", At: started, Stream: 15, Private: 27}
			m.ObserveMarketPrice(k, decimal.NewFromInt(100), sig)
			req := schema.OrderRequest{Provider: k.Provider, Symbol: k.Symbol, ClientOrderID: "m", Signal: sig, Side: schema.TradeSideBuy, OrderType: schema.OrderTypeMarket, Quantity: "1"}
			if name == "outside allowable band" {
				px := "101"
				req.Price = &px
				req.OrderType = schema.OrderTypeLimit
			}
			if _, err := m.ReserveOrder(t.Context(), &req); err != nil {
				t.Fatal(name, err)
			}
			time.Sleep(time.Second)
			check := func() (SpotDecision, error) {
				return m.CheckSpot(t.Context(), req.ClientOrderID, decimal.NewFromInt(101), started, time.Now())
			}
			if got, err := check(); err != nil || got.Reference != sig {
				t.Fatal("at threshold", name, got, err)
			}
			time.Sleep(time.Nanosecond)
			if name == "order notional" {
				m.ObserveMarketPrice(k, decimal.NewFromInt(102), schema.Signal{At: time.Now()})
			}
			if name == "outside allowable band" {
				m.ObserveMarketPrice(k, decimal.NewFromInt(99), schema.Signal{At: time.Now()})
			}
			_, err := check()
			if name == "unchanged" && err != nil || name != "unchanged" && (err == nil || !strings.Contains(err.Error(), name)) {
				t.Fatal(name, err)
			}
		}
	})
}

func TestSpotKeepsHigherMarketValuationForOtherAccounts(t *testing.T) {
	m := NewManager(Limits{MaxNotionalValue: decimal.NewFromInt(100), OrderThrottle: 50, OrderBurst: 5})
	k := schema.MarketKey{Provider: "first", Symbol: "X-Y"}
	now := time.Now()
	m.ObserveMarketPrice(k, decimal.NewFromInt(40), schema.Signal{Provider: k.Provider, Symbol: k.Symbol, At: now})
	req := schema.OrderRequest{Provider: k.Provider, Symbol: k.Symbol, Side: schema.TradeSideBuy, ClientOrderID: "pending", Quantity: "1", OrderType: schema.OrderTypeMarket}
	if _, err := m.ReserveOrder(t.Context(), &req); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CheckSpot(t.Context(), "pending", decimal.NewFromInt(60), now, now); err != nil {
		t.Fatal(err)
	}
	px := "45"
	req.Provider, req.ClientOrderID, req.OrderType, req.Price = "second", "other", schema.OrderTypeLimit, &px
	if _, err := m.ReserveOrder(t.Context(), &req); err == nil {
		t.Fatal("market valuation lost after authorization")
	}
	px = "40"
	if _, err := m.ReserveOrder(t.Context(), &req); err != nil {
		t.Fatal("at cap", err)
	}
}

func TestThrottleDeadlineAndStaleSignalAfterWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, timeout := range []bool{false, true} {
			p := PreTrade{MaxSignalAge: 500 * time.Millisecond}
			if timeout {
				p.MaxThrottleWait = 100 * time.Millisecond
			}
			m := NewManager(Limits{OrderThrottle: 1, OrderBurst: 1, PreTrade: p})
			price := "5"
			req := schema.OrderRequest{Provider: "first", Symbol: "X-USD", ClientOrderID: "one", Side: schema.TradeSideBuy, Quantity: "1", OrderType: schema.OrderTypeLimit, Price: &price, Signal: schema.Signal{At: time.Now()}}
			if _, err := m.ReserveOrder(t.Context(), &req); err != nil {
				t.Fatal(err)
			}
			req.ClientOrderID = "two"
			_, err := m.ReserveOrder(t.Context(), &req)
			var breach *BreachError
			if !errors.As(err, &breach) || timeout && breach.Type != BreachTypeRateLimit || !timeout && breach.Reason != "signal expired" {
				t.Fatal(timeout, err)
			}
			if _, state := m.Snapshot(); state.BreachCount != 0 {
				t.Fatal("queue expiry changed the prior breach policy", state)
			}
			// A signal that expires after the wait has consumed its token.
			time.Sleep(time.Second)
			req.Signal.At = time.Now()
			if _, err := m.ReserveOrder(t.Context(), &req); err != nil {
				t.Fatal("fresh signal not admitted", err)
			}
		}
	})
}

func TestGateRevisionCoversPolicyDuringHalt(t *testing.T) {
	limits := Limits{OrderThrottle: 1, OrderBurst: 1}
	m := NewManager(limits)
	stop, err := m.HaltOrders()
	if err != nil {
		t.Fatal(err)
	}
	m.UpdateLimits(limits)
	if _, s := m.Snapshot(); s.Revision != stop.Revision {
		t.Fatal("identical policy invalidated review")
	}
	limits.MaxConcurrentOrders = 10
	m.UpdateLimits(limits)
	if _, err := m.ResumeOrders(stop.Revision); !errors.Is(err, ErrGateChanged) {
		t.Fatal("resumed a changed policy", err)
	}
	_, s := m.Snapshot()
	if !s.Halted || s.Cause != "manual" || s.BreachCount != stop.BreachCount {
		t.Fatal(s)
	}
}
