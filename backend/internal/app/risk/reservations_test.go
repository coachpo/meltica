package risk

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shopspring/decimal"

	"github.com/coachpo/meltica/internal/domain/schema"
)

func TestReservationsCoverRemainingSameSideExposure(t *testing.T) {
	m := NewManager(Limits{MaxPositionSize: decimal.NewFromInt(5), OrderThrottle: 100, OrderBurst: 10})
	price := "10"
	req := schema.OrderRequest{Provider: "paper", Symbol: "BTC-USDT", OrderType: schema.OrderTypeLimit, Price: &price}
	check := func(id string, side schema.TradeSide, qty string, want BreachType) {
		t.Helper()
		req.ClientOrderID, req.Side, req.Quantity = id, side, qty
		_, err := m.ReserveOrder(t.Context(), &req)
		var b *BreachError
		if want == "" && err != nil || want != "" && (!errors.As(err, &b) || b.Type != want) {
			t.Fatalf("order %s: got %v, expected breach %s", id, err, want)
		}
	}
	check("buy", schema.TradeSideBuy, "4", "")
	check("sell", schema.TradeSideSell, "3", "")
	check("another", schema.TradeSideBuy, "2", BreachTypePositionLimit)
	m.HandleExecution(req.ConsumerID, req.Provider, req.Symbol, schema.ExecReportPayload{ClientOrderID: "buy", State: schema.ExecReportStatePARTIAL, Side: schema.TradeSideBuy, FilledQuantity: "2"})
	check("partial", schema.TradeSideBuy, "2", BreachTypePositionLimit)
	m.HandleExecution(req.ConsumerID, req.Provider, req.Symbol, schema.ExecReportPayload{ClientOrderID: "buy", State: schema.ExecReportStateCANCELLED, Side: schema.TradeSideBuy, FilledQuantity: "2"})
	check("after", schema.TradeSideBuy, "3", "")
	check("after", schema.TradeSideBuy, "3", BreachTypeOrderValidation)
}

func TestInvalidPricesDoNotReserveOrders(t *testing.T) {
	m := NewManager(Limits{MaxConcurrentOrders: 1, OrderThrottle: 100, OrderBurst: 10})
	for _, price := range []string{"0", "-1", "1"} {
		req := schema.OrderRequest{ClientOrderID: price, Provider: "p", Symbol: "BTC-USDT", Side: schema.TradeSideBuy, Quantity: "1", OrderType: schema.OrderTypeLimit, Price: &price}
		_, err := m.ReserveOrder(t.Context(), &req)
		if (err == nil) != (price == "1") {
			t.Fatalf("price=%s: %v", price, err)
		}
	}
}

func TestLimitUpdateConcurrentWithChecks(t *testing.T) {
	limits := Limits{OrderThrottle: 1000, OrderBurst: 500}
	m := NewManager(limits)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		<-start
		for range 200 {
			m.UpdateLimits(limits)
		}
	})
	wg.Go(func() {
		<-start
		price := "1"
		for i := range 200 {
			req := schema.OrderRequest{ClientOrderID: fmt.Sprint(i), Symbol: "BTC-USDT", Side: schema.TradeSideBuy, Quantity: "1", OrderType: schema.OrderTypeLimit, Price: &price}
			if _, err := m.ReserveOrder(t.Context(), &req); err != nil {
				t.Errorf("order after update: %v", err)
				return
			}
		}
	})
	close(start)
	wg.Wait()
}

func TestOpenOrderKeepsReservedNotional(t *testing.T) {
	m := NewManager(Limits{MaxNotionalValue: decimal.NewFromInt(100), OrderThrottle: 100, OrderBurst: 5})
	price := "90"
	req := schema.OrderRequest{ClientOrderID: "one", Provider: "paper", Symbol: "BTC-USDT", OrderType: schema.OrderTypeLimit, Price: &price, Side: schema.TradeSideBuy, Quantity: "1"}
	if _, err := m.ReserveOrder(t.Context(), &req); err != nil {
		t.Fatal(err)
	}
	price = "20"
	req.ClientOrderID = "two"
	var breach *BreachError
	if _, err := m.ReserveOrder(t.Context(), &req); !errors.As(err, &breach) || breach.Type != BreachTypeNotionalLimit {
		t.Fatalf("revaluing an open order reduced the reservation: %v", err)
	}
}

func TestPriceBandCannotSeedItselfFromTheProposedPrice(t *testing.T) {
	m := NewManager(Limits{PriceBandPercent: 1, OrderBurst: 10, OrderThrottle: 50})
	price := "10"
	_, err := m.ReserveOrder(t.Context(), &schema.OrderRequest{Provider: "first", ClientOrderID: "1", Symbol: "BTC-USDT", OrderType: schema.OrderTypeLimit, Side: schema.TradeSideBuy, Quantity: "1", Price: &price})
	if err == nil {
		t.Fatal("limit order became its own price reference")
	}
}

func TestCircuitBreakerOperatesIndependentlyAndExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(Limits{KillSwitchEnabled: false, OrderBurst: 10, OrderThrottle: 50, CircuitBreaker: CircuitBreaker{Enabled: true, Threshold: 1, Cooldown: 30 * time.Second}})
		price := "10"
		order := &schema.OrderRequest{Provider: "paper", ClientOrderID: "1", Symbol: "BTC-USDT", OrderType: schema.OrderTypeLimit, Side: schema.TradeSideBuy, Quantity: "-1", Price: &price}
		if _, err := m.ReserveOrder(t.Context(), order); err == nil {
			t.Fatal("invalid quantity accepted")
		}
		if halted, _ := m.KillSwitchStatus(); !halted {
			t.Error("breaker configured but disabled")
		}
		order.Quantity = "1"
		if _, err := m.ReserveOrder(t.Context(), order); !errors.Is(err, ErrCircuitBreakerOpen) {
			t.Fatalf("expected open breaker, got %v", err)
		}
		cfg, state := m.Snapshot()
		if !state.Halted || !state.CircuitBreakerOpen || state.BreachCount != 1 || state.CooldownUntil == nil || cfg.KillSwitchEnabled {
			t.Fatal("incorrect effective risk status")
		}
		time.Sleep(30 * time.Second)
		if halted, _ := m.KillSwitchStatus(); halted {
			t.Error("expired cooldown still reported active")
		}
		if _, err := m.ReserveOrder(t.Context(), order); err != nil {
			t.Fatal(err)
		}
	})
}

func TestReferencePriceIsScopedToVenueEvenIfSymbolMatches(t *testing.T) {
	m := NewManager(Limits{PriceBandPercent: 1, OrderBurst: 10, OrderThrottle: 50})
	first := schema.MarketKey{Provider: "first", Symbol: "ETH-USDT"}
	second := schema.MarketKey{Provider: "second", Symbol: "ETH-USDT"}
	m.ObserveMarketPrice(first, decimal.NewFromInt(100), schema.Signal{At: time.Now()})
	order := &schema.OrderRequest{Provider: "second", ClientOrderID: "1", Symbol: first.Symbol, OrderType: schema.OrderTypeMarket, Side: schema.TradeSideBuy, Quantity: "1"}
	if _, err := m.ReserveOrder(t.Context(), order); err == nil {
		t.Fatal("used another venue's market price")
	}
	m.ObserveMarketPrice(second, decimal.NewFromInt(200), schema.Signal{At: time.Now()})
	price := "100"
	order.OrderType = schema.OrderTypeLimit
	order.Price = &price
	if _, err := m.ReserveOrder(t.Context(), order); err == nil {
		t.Fatal("price outside local band accepted")
	}
	order.Provider = "first"
	if _, err := m.ReserveOrder(t.Context(), order); err != nil {
		t.Fatal(err)
	}
}

func TestPermanentHaltCannotBeClearedByBreakerTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(Limits{KillSwitchEnabled: true, MaxRiskBreaches: 3, OrderBurst: 10, OrderThrottle: 50, CircuitBreaker: CircuitBreaker{Enabled: true, Threshold: 4, Cooldown: 90 * time.Second}})
		for range 3 {
			if _, err := m.ReserveOrder(t.Context(), &schema.OrderRequest{Provider: "local", ClientOrderID: "a", Symbol: "BTC-USDT", Side: schema.TradeSideBuy, OrderType: schema.OrderTypeMarket, Quantity: "-1"}); err == nil {
				t.Fatal("invalid order accepted")
			}
		}
		_, state := m.Snapshot()
		if !state.Halted || state.CircuitBreakerOpen || state.CooldownUntil != nil {
			t.Errorf("permanent halt confused with temporary breaker: %+v", state)
		}
		time.Sleep(2 * time.Minute)
		if halted, _ := m.KillSwitchStatus(); !halted {
			t.Fatal("kill switch cleared without reset")
		}
		if _, err := m.ResumeOrders(state.Revision); err != nil {
			t.Fatal(err)
		}
		if halted, _ := m.KillSwitchStatus(); halted {
			t.Fatal("explicit reset ignored")
		}
	})
}

func TestCooldownExpiryDoesNotDependOnPolling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, poll := range []bool{false, true} {
			m := NewManager(Limits{OrderThrottle: 50, OrderBurst: 20, KillSwitchEnabled: true, MaxRiskBreaches: 3, CircuitBreaker: CircuitBreaker{Enabled: true, Threshold: 2, Cooldown: time.Second}})
			px := "100"
			req := schema.OrderRequest{Provider: "local", Symbol: "X-Y", ClientOrderID: "open", Quantity: "1", Side: schema.TradeSideBuy, OrderType: schema.OrderTypeLimit, Price: &px}
			if _, err := m.ReserveOrder(t.Context(), &req); err != nil {
				t.Fatal(err)
			}
			req.ClientOrderID = "bad"
			req.Quantity = "-1"
			for range 2 {
				if _, err := m.ReserveOrder(t.Context(), &req); err == nil {
					t.Fatal("invalid order")
				}
			}
			time.Sleep(time.Second)
			if poll {
				m.Snapshot()
			}
			m.HandleExecution("", "local", "X-Y", schema.ExecReportPayload{ClientOrderID: "open", State: schema.ExecReportStateREJECTED})
			_, s := m.Snapshot()
			if s.Halted || s.BreachCount != 1 {
				t.Errorf("poll=%v changed outcome: %+v", poll, s)
			}
		}
	})
}

func TestHaltInvalidatesOrdersWaitingForEarlierRateAllowance(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(Limits{OrderThrottle: 1, OrderBurst: 1})
		px := "1"
		req := schema.OrderRequest{Provider: "p", Symbol: "X-Y", ClientOrderID: "one", Side: schema.TradeSideBuy, OrderType: schema.OrderTypeLimit, Price: &px, Quantity: "1"}
		if _, err := m.ReserveOrder(t.Context(), &req); err != nil {
			t.Fatal(err)
		}
		req.ClientOrderID = "two"
		done := make(chan error, 1)
		go func() { _, err := m.ReserveOrder(t.Context(), &req); done <- err }()
		synctest.Wait()
		stop, err := m.HaltOrders()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.ResumeOrders(stop.Revision); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, ErrReservationChanged) {
			t.Fatal("resumed an old signal", err)
		}
	})
}
