package runtime

import (
	"context"
	"log"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/app/spending"
	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/outboxstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/spot"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/pool"
	"github.com/shopspring/decimal"
)

// No real adapter is constructed: this boundary records the symbol and
// direction chosen by the actual JS VM, strategy runtime and pre-trade checks.
type recordingVenue struct {
	provider.Instance
	orders chan schema.OrderRequest
}

func (recordingVenue) ExecutionSession() uint64                     { return 2 }
func (recordingVenue) Current(s schema.Signal) bool                 { return s.Stream == 1 }
func (recordingVenue) AccountOwner(context.Context) (string, error) { return "client", nil }
func (recordingVenue) Identify(context.Context) (spot.Account, error) {
	return spot.Account{Owner: "client", Wallet: "spot"}, nil
}
func (recordingVenue) LookupSpot(context.Context, orderstore.Reservation) (schema.ExecReportPayload, error) {
	panic("no open orders")
}
func (recordingVenue) Assess(context.Context, spot.Account, schema.OrderRequest) (spot.Assessment, error) {
	return spot.Assessment{Asset: "USDT", Required: decimal.NewFromInt(20), Available: decimal.NewFromInt(100), Valuation: decimal.NewFromInt(20), BalanceAt: time.Now(), QuoteAt: time.Now()}, nil
}
func (v recordingVenue) Dispatch(_ context.Context, req schema.OrderRequest, confirm func() error, bind func(string) error) error {
	if err := confirm(); err != nil {
		return err
	}
	v.orders <- req
	return bind("fixture-receipt")
}

type callbackLogs chan string

func (ch callbackLogs) Write(line []byte) (int, error) {
	ch <- strings.TrimSpace(string(line))
	return len(line), nil
}

func (ch callbackLogs) next(t *testing.T) string {
	t.Helper()
	select {
	case line := <-ch:
		return line
	case <-time.After(2 * time.Second):
		t.Fatal("no callback response")
	}
	return ""
}

type callbackOutbox struct{ outboxstore.Store }

func (callbackOutbox) Enqueue(_ context.Context, events ...outboxstore.Event) ([]int64, error) {
	ids := make([]int64, len(events))
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	return ids, nil
}

func (callbackOutbox) MarkDelivered(context.Context, ...int64) error { return nil }

type callbackAccounts struct{ orderstore.Store }

func (callbackAccounts) OpenOrders(context.Context, []string) ([]orderstore.Reservation, error) {
	return nil, nil
}
func (callbackAccounts) BindReceipt(context.Context, orderstore.Key, string, string) error {
	return nil
}
func (callbackAccounts) ArmOrder(context.Context, string, string) error            { return nil }
func (callbackAccounts) CreateOrder(context.Context, orderstore.Order) error       { return nil }
func (callbackAccounts) UpdateOrder(context.Context, orderstore.OrderUpdate) error { return nil }

type callbackDebits struct{ funds.Store }

func (callbackDebits) UnsettledDebit(context.Context, string, string, string, string, []string) (bool, error) {
	return false, nil
}

func (callbackAccounts) UpsertBalance(context.Context, orderstore.BalanceSnapshot) error { return nil }

type subscriptions struct {
	eventbus.Bus
	active []schema.EventType
}

func (s *subscriptions) Subscribe(ctx context.Context, typ schema.EventType) (eventbus.SubscriptionID, *eventbus.Subscription, error) {
	s.active = append(s.active, typ)
	return s.Bus.Subscribe(ctx, typ)
}

func newCallbackManager(t *testing.T) (*Manager, *subscriptions, callbackLogs, recordingVenue) {
	t.Helper()
	pm := pool.NewPoolManager()
	if err := pm.RegisterPool("Event", 12, 4, func() any { return new(schema.Event) }); err != nil {
		t.Fatal(err)
	}
	if err := pm.RegisterPool("OrderRequest", 2, 4, func() any { return new(schema.OrderRequest) }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := pm.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	venue := recordingVenue{orders: make(chan schema.OrderRequest, 32)}
	bus := &subscriptions{Bus: eventbus.NewMemoryBus(eventbus.MemoryConfig{Pools: pm, BufferSize: 16, FanoutWorkers: 1})}

	logs := make(callbackLogs, 32)
	m := newTestManager(t)
	m.pools = pm
	m.providers = testProviderCatalog{Instance: venue}
	accounts := &ledger.Ledger{Risk: m.riskManager, Orders: callbackAccounts{}}
	WithLedger(accounts, spending.New(callbackDebits{}, m.riskManager.PendingIDs, m.riskManager.VerifyWriter))(m)
	m.bus = eventbus.NewDurableBus(bus, callbackOutbox{}, eventbus.WithReplayDisabled(), eventbus.WithDurablePoolManager(pm), eventbus.WithProjection(accounts.Apply))
	m.logger = log.New(logs, "", 0)
	t.Cleanup(m.bus.Close)
	t.Cleanup(m.Wait)
	return m, bus, logs, venue
}

func emitMarket(t *testing.T, m *Manager, typ schema.EventType, symbol string, payload any) {
	t.Helper()
	evt, err := m.pools.BorrowEventInst(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	evt.Stream, evt.Private, evt.IngestTS = 1, 2, time.Now()
	evt.Type = typ
	evt.Provider = "paper"
	evt.Symbol = symbol
	evt.Payload = payload
	if err := m.bus.Publish(t.Context(), evt); err != nil {
		t.Fatal(err)
	}
}

func TestJSEventMarketAndOrderShareScopedInstrument(t *testing.T) {
	ctx := t.Context()
	m, bus, logs, venue := newCallbackManager(t)
	module := `module.exports={
	  metadata:{name:"route_probe",tag:"1.0",displayName:"Route probe",config:[],events:["Ticker","Trade"]},
	  create({runtime,helpers:{log}}){return {
	    onTicker(){log("ticker",runtime.getBidPrice())},
	    onTrade(ctx,event){
	      log("trade",event.symbol,runtime.getBidPrice(),runtime.getLastPrice(),runtime.isTradingActive(),runtime.isDryRun());
	      runtime.submitMarketOrder(event.provider,"buy","1");
	      try{runtime.submitOrder(event.provider,"sell","1","20","OUTSIDE-USDT");log("outside accepted")}
	      catch(err){log("outside rejected")}
	    }
	  }}
	};`
	if _, err := m.UpsertStrategy(ctx, []byte(module), js.Upload{}); err != nil {
		t.Fatal(err)
	}
	if err := m.RefreshJavaScriptStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	spec := config.LambdaSpec{ID: "scope", Strategy: config.LambdaStrategySpec{Identifier: "route_probe", Config: map[string]any{"dry_run": false}}, ProviderSymbols: map[string]config.ProviderSymbols{"paper": {Symbols: []string{"BTC-USDT", "ETH-USDT"}}}}
	if _, err := m.Create(spec); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, spec.ID); err != nil {
		t.Fatal(err)
	}
	if len(bus.active) != 2 {
		t.Errorf("subscribed to events not requested by the strategy: %v", bus.active)
	}
	emitMarket(t, m, schema.EventTypeTicker, "BTC-USDT", schema.TickerPayload{BidPrice: "99", AskPrice: "101", LastPrice: "100"})
	if got := logs.next(t); got != "ticker 99" {
		t.Fatalf("ticker callback: %s", got)
	}
	emitMarket(t, m, schema.EventTypeTrade, "ETH-USDT", schema.TradePayload{Price: "20"})
	if got := logs.next(t); got != "trade ETH-USDT 0 20 true false" {
		t.Errorf("wrong market: %s", got)
	}
	if got := logs.next(t); got != "outside rejected" {
		t.Errorf("outside scope: %s", got)
	}
	if err := m.Stop(spec.ID); err != nil {
		t.Fatal(err)
	}
	if len(venue.orders) != 1 {
		t.Fatalf("orders sent to mock venue = %d", len(venue.orders))
	}
	if order := <-venue.orders; order.Signal.Stream != 1 || order.Signal.Private != 2 || order.Signal.At.IsZero() || order.Symbol != "ETH-USDT" || order.Provider != "paper" || order.Side != schema.TradeSideBuy || order.Price != nil {
		t.Fatalf("wrong instrument: %+v", order)
	}
}

func stageCallback(t *testing.T, m *Manager, code string) {
	t.Helper()
	if _, err := m.UpsertStrategy(t.Context(), []byte(code), js.Upload{}); err != nil {
		t.Fatal(err)
	}
	if err := m.RefreshJavaScriptStrategies(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultDryRunStopsBothDirectionsAtTheBridge(t *testing.T) {
	m, _, logs, venue := newCallbackManager(t)
	ctx := t.Context()
	stageCallback(t, m, `module.exports={
  metadata:{name:"two-signals",displayName:"Dry run boundary",tag:"test",events:["Trade"]},
  create({runtime,helpers}){return {onTrade(_,event){
   helpers.log("preview",runtime.isDryRun(),event.symbol)
   runtime.submitMarketOrder(event.provider,"buy","1",event.symbol)
   helpers.log("returned",event.symbol,"Buy","market")
   runtime.submitOrder(event.provider,"sell","1","101",event.symbol)
   helpers.log("returned",event.symbol,"Sell","101")
  }}}
 }`)
	spec := config.LambdaSpec{ID: "signals", Strategy: config.LambdaStrategySpec{Identifier: "two-signals"}, ProviderSymbols: map[string]config.ProviderSymbols{"paper": {Symbols: []string{"ETH-USDT"}}}}
	if _, err := m.Create(spec); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, spec.ID); err != nil {
		t.Fatal(err)
	}
	emitMarket(t, m, schema.EventTypeTrade, "ETH-USDT", schema.TradePayload{Price: "100"})
	for _, want := range []string{"preview true ETH-USDT", "returned ETH-USDT Buy market", "returned ETH-USDT Sell 101"} {
		if got := logs.next(t); !strings.Contains(got, want) {
			t.Fatalf("signals: %q, want %q", got, want)
		}
	}
	if err := m.Stop(spec.ID); err != nil {
		t.Fatal(err)
	}
	if _, gate := m.RiskSnapshot(); gate.Reservations != 0 || len(venue.orders) != 0 {
		t.Fatal("dry run reached the ledger or order submitter")
	}
}

func TestMultiProviderSubscriptionAndBalanceScope(t *testing.T) {
	m, _, logs, _ := newCallbackManager(t)
	ctx := t.Context()
	table := dispatcher.NewTable()
	m.registrar = dispatcher.NewRegistrar(table, nil)
	module := `module.exports={
	  metadata:{name:"multi",tag:"1",displayName:"Multi",config:[],events:["Trade","BalanceUpdate"]},
	  create({helpers:{log}}){return {
	    wantsCrossProviderEvents(){return true},
	    onBalanceUpdate(_,event){log(event.provider,event.symbol)}
	  }}
	};`
	if _, err := m.UpsertStrategy(ctx, []byte(module), js.Upload{}); err != nil {
		t.Fatal(err)
	}
	if err := m.RefreshJavaScriptStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	spec := config.LambdaSpec{ID: "multi", Strategy: config.LambdaStrategySpec{Identifier: "multi"}, ProviderSymbols: map[string]config.ProviderSymbols{"paper": {Symbols: []string{"BTC-USDT", "SOL-USDT"}}, "other": {Symbols: []string{"ETH-USDC"}}}}
	if _, err := m.Create(spec); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, spec.ID); err != nil {
		t.Fatal(err)
	}
	if !m.Instances()[0].DryRun {
		t.Fatal("missing dry_run changed execution mode")
	}
	other, found := table.Lookup("other", schema.RouteTypeTrade)
	if !found || !slices.Equal(other.Instruments(), []string{"ETH-USDC"}) {
		t.Fatalf("cross-provider subscription: %+v", other)
	}
	balance, found := table.Lookup("paper", schema.RouteTypeAccountBalance)
	if !found || len(balance.Filters) != 1 || !slices.Equal(balance.Filters[0].Value.([]string), []string{"BTC", "SOL", "USDT"}) {
		t.Fatalf("unexpected currency scope: %+v", balance)
	}
	for _, asset := range []string{"ETH", "USDC", "SOL"} {
		emitMarket(t, m, schema.EventTypeBalanceUpdate, asset, schema.BalanceUpdatePayload{Currency: asset})
	}
	if got := logs.next(t); got != "paper SOL" {
		t.Fatalf("cross-provider balance in strategy: %s", got)
	}
	if err := m.Stop(spec.ID); err != nil {
		t.Fatal(err)
	}
	if len(table.Routes()) != 0 {
		t.Fatal("routes not reclaimed")
	}
}

func TestOpenOrderCountIncludesUnknownOrdersAcrossVMRestart(t *testing.T) {
	ctx := t.Context()
	m, _, logs, venue := newCallbackManager(t)
	stageCallback(t, m, `module.exports={
  metadata:{name:"ledger-check",displayName:"Open order probe",tag:"test",events:["Ticker"]},
  create({runtime,helpers}){return {onTicker(_,event){
   const buy=runtime.openOrderCount("buy"),sell=runtime.openOrderCount("sell")
   const submitted=[]
   for(const [direction,n] of [["buy",buy],["sell",sell]]){
    if(n===0){
     runtime.submitOrder(event.provider,direction,"1","100",event.symbol)
     submitted.push(direction)
    }
   }
   helpers.log("counts",buy,sell,"sent",submitted.join(","))
  }}}
 }`)
	spec := config.LambdaSpec{ID: "maker", Strategy: config.LambdaStrategySpec{Identifier: "ledger-check", Config: map[string]any{"dry_run": false}}, ProviderSymbols: map[string]config.ProviderSymbols{"paper": {Symbols: []string{"BTC-USDT"}}}}
	if _, err := m.Create(spec); err != nil {
		t.Fatal(err)
	}
	owner, _ := m.Instance(spec.ID)
	if err := m.riskManager.Restore(orderstore.Exposure{Open: []orderstore.Reservation{
		{Key: orderstore.Key{ClientOrderID: "unknown", Provider: "paper", Symbol: "BTC-USDT"}, OriginID: owner.OriginID, StrategyInstance: "maker", Side: "Buy", Quantity: "1", Filled: "0", Price: "100", State: "PENDING"},
		{Key: orderstore.Key{ClientOrderID: "another", Provider: "paper", Symbol: "BTC-USDT"}, StrategyInstance: "other", Side: "Sell", Quantity: "1", Filled: "0", Price: "100", State: "ACK"},
		{Key: orderstore.Key{ClientOrderID: "different", Provider: "peer", Symbol: "BTC-USDT"}, OriginID: owner.OriginID, StrategyInstance: "maker", Side: "Sell", Quantity: "1", Filled: "0", Price: "100", State: "ACK"},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []schema.TradeSide{schema.TradeSideSell, schema.TradeSideBuy} {
		// Observe this VM only; cancellation can interrupt its predecessor after the last log.
		logs = make(callbackLogs, 32)
		m.logger = log.New(logs, "", 0)
		if err := m.Start(ctx, spec.ID); err != nil {
			t.Fatal(err)
		}
		emitMarket(t, m, schema.EventTypeTicker, "BTC-USDT", schema.TickerPayload{BidPrice: "99", AskPrice: "101", LastPrice: "100"})
		want := "counts 1 0 sent sell"
		if expected == schema.TradeSideBuy {
			want = "counts 0 1 sent buy"
		}
		if got := logs.next(t); got != want {
			t.Fatalf("expected only %s; got %s", expected, got)
		}
		if err := m.Stop(spec.ID); err != nil {
			t.Fatal(err)
		}
		if len(venue.orders) != 1 {
			t.Fatal("extra quote across restart", len(venue.orders))
		}
		order := <-venue.orders
		if order.Side != expected {
			t.Fatal(order)
		}
		if expected == schema.TradeSideSell {
			if !m.riskManager.HandleExecution(owner.OriginID, "paper", "BTC-USDT", schema.ExecReportPayload{ClientOrderID: "unknown", State: schema.ExecReportStateEXPIRED}) {
				t.Fatal("failed to account for terminal report")
			}
		}
	}
}

func TestInvalidDurationCannotBeSaved(t *testing.T) {
	m := newTestManager(t)
	for name, key := range map[string]string{"gap-check": "pause", "interval-check": "interval"} {
		module := strings.NewReplacer("tagdemo", name, "config: []", `config: [{name:"`+key+`",type:"duration",required:true}]`).Replace(managerTagModule)
		stageCallback(t, m, module)
		cfg := config.LambdaSpec{ID: name, Strategy: config.LambdaStrategySpec{Identifier: name, Config: map[string]any{key: "1m???30s"}}, ProviderSymbols: map[string]config.ProviderSymbols{"paper": {Symbols: []string{"BTC-USDT"}}}}
		if _, err := m.Create(cfg); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatal("invalid duration saved", name, err)
		}
		cfg.Strategy.Config[key] = "1m30s"
		if _, err := m.Create(cfg); err != nil {
			t.Fatal(name, err)
		}
		cfg.Strategy.Config[key] = "-1s"
		if err := m.Update(t.Context(), cfg); err == nil {
			t.Fatal("invalid duration overwrote saved value")
		}
		loaded, _ := m.Instance(cfg.ID)
		if loaded.Strategy.Config[key] != "1m30s" {
			t.Fatal("stored input changed", loaded)
		}
	}
}
