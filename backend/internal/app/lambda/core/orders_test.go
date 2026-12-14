package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/app/spot"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/infra/pool"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

type orderSender func(schema.OrderRequest) error

func (fn orderSender) Prepare(_ context.Context, req schema.OrderRequest) (spot.Admission, error) {
	return spot.Admission{Owner: "local", Release: func() {}, Dispatch: func() error { return fn(req) }}, nil
}

type acceptedRecorder struct{ orderstore.Store }

func (acceptedRecorder) ArmOrder(context.Context, string, string) error            { return nil }
func (acceptedRecorder) CreateOrder(context.Context, orderstore.Order) error       { return nil }
func (acceptedRecorder) UpdateOrder(context.Context, orderstore.OrderUpdate) error { return nil }

func newOrderTestLambda(t *testing.T, id string, dryRun bool, sender orderSender, rm *risk.Manager, store orderstore.Store) *BaseLambda {
	t.Helper()
	pools := pool.NewPoolManager()
	if err := pools.RegisterPool("OrderRequest", 2, 1, func() any { return new(schema.OrderRequest) }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := pools.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return NewBaseLambda(id, Config{OriginID: uuid.NewSHA1(uuid.NameSpaceOID, []byte(id)).String(),
		Providers:       []string{"paper"},
		ProviderSymbols: map[string][]string{"paper": {"BTC-USDT"}},
		DryRun:          dryRun,
	}, nil, sender, pools, nil, rm, store)
}

type fillObserver struct {
	testExtensionStrategy
	filled int
}

func (s *fillObserver) OnOrderFilled(context.Context, *schema.Event, schema.ExecReportPayload) {
	s.filled++
}

func TestOrderSubmissionAndCumulativeReports(t *testing.T) {
	ctx := t.Context()
	db := testpostgres.New(t)
	if err := postgres.NewContextStore(db, context.Context.Err).SaveProvider(ctx, providerstore.Snapshot{
		Name: "paper", Adapter: "local", Status: "running",
	}); err != nil {
		t.Fatal(err)
	}
	id := "alpha-beta-with-a-long-instance-name"
	if err := postgres.NewContextStore(db, context.Context.Err).Save(ctx, strategystore.Snapshot{
		OriginID: uuid.NewSHA1(uuid.NameSpaceOID, []byte(id)).String(), ID: id, Strategy: strategystore.Strategy{Identifier: "noop"},
	}); err != nil {
		t.Fatal(err)
	}
	rm := risk.NewManager(risk.Limits{OrderThrottle: 100, OrderBurst: 12, MaxConcurrentOrders: 1})
	rm.ObserveMarketPrice(schema.MarketKey{Provider: "paper", Symbol: "BTC-USDT"}, decimal.NewFromInt(100), schema.Signal{At: time.Now()})
	store := postgres.NewOrderStore(db, context.Context.Err)
	var submitted schema.OrderRequest
	sender := func(req schema.OrderRequest) error {
		submitted = req
		return nil
	}
	lambda := newOrderTestLambda(t, id, false, sender, rm, store)
	peer := newOrderTestLambda(t, "alpha", false, sender, rm, store)
	price := "110"
	if err := peer.SubmitOrder(ctx, schema.Signal{At: time.Now(), Provider: "paper"}, "paper", "BTC-USDT", schema.TradeSideBuy, "3", &price); err == nil || submitted.ClientOrderID != "" {
		t.Fatal("sent a new order without a persisted owner")
	}
	accounts := &ledger.Ledger{Orders: store, Risk: rm}
	observer, outsider := &fillObserver{}, &fillObserver{}
	lambda.strategy, peer.strategy = observer, outsider
	if err := lambda.SubmitOrder(ctx, schema.Signal{At: time.Now(), Provider: "paper"}, "paper", "BTC-USDT", schema.TradeSideBuy, "3", &price); err != nil {
		t.Fatal(err)
	}
	if len(submitted.ClientOrderID) != 32 || strings.Contains(submitted.ClientOrderID, "-") {
		t.Fatalf("client id %q does not fit the venue contract", submitted.ClientOrderID)
	}
	readOrder := func(clientID string) orderstore.OrderRecord {
		t.Helper()
		rows, err := store.ListOrders(ctx, orderstore.OrderQuery{StrategyInstance: id})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.ClientOrderID == clientID {
				return row
			}
		}
		t.Fatalf("order %s is missing", clientID)
		return orderstore.OrderRecord{}
	}
	order := readOrder(submitted.ClientOrderID)
	if err := uuid.Validate(order.ID); err != nil || order.State != "PENDING" || order.Symbol != submitted.Symbol {
		t.Fatalf("wrong pending order: %+v", order)
	}
	exchangeID := "venue-1"
	report := func(eventID string, state schema.ExecReportState, filled, average string) {
		t.Helper()
		payload := schema.ExecReportPayload{
			ClientOrderID: submitted.ClientOrderID, ExchangeOrderID: exchangeID, State: state,
			Side: submitted.Side, OrderType: submitted.OrderType, Quantity: submitted.Quantity,
			FilledQuantity: filled, AvgFillPrice: average, Timestamp: time.Unix(100, 0),
		}
		if eventID == "duplicate" {
			payload.CommissionAmount = "0.05"
			payload.CommissionAsset = "USDT"
		}
		if submitted.Price != nil {
			payload.Price = *submitted.Price
		}
		evt := &schema.Event{EventID: eventID, Provider: submitted.Provider, Symbol: submitted.Symbol, Type: schema.EventTypeExecReport, Payload: payload}
		if err := accounts.Apply(ctx, evt); err != nil {
			t.Fatal(err)
		}
		peer.handleExecReport(ctx, evt)
		lambda.handleExecReport(ctx, evt)
	}
	if err := accounts.Apply(ctx, &schema.Event{Provider: "other", Symbol: submitted.Symbol, Type: schema.EventTypeExecReport, Payload: schema.ExecReportPayload{
		ClientOrderID: submitted.ClientOrderID, State: schema.ExecReportStateFILLED, FilledQuantity: "3", AvgFillPrice: "100",
	}}); err != nil {
		t.Fatal(err)
	}
	if got := readOrder(submitted.ClientOrderID).State; got != "PENDING" {
		t.Fatalf("foreign provider changed order to %s", got)
	}
	report("ack", schema.ExecReportStateACK, "0", "")
	report("partial", schema.ExecReportStatePARTIAL, "1", "100")
	report("repeat", schema.ExecReportStatePARTIAL, "1.00", "100")
	report("old", schema.ExecReportStateACK, "0", "")
	if got := readOrder(submitted.ClientOrderID).State; got != "PARTIAL" {
		t.Fatalf("partial order regressed to %s", got)
	}
	restarted := risk.NewManager(risk.Limits{OrderThrottle: 100, OrderBurst: 12, MaxConcurrentOrders: 1})
	accounts.Risk = restarted
	lambda.riskManager = restarted
	if err := accounts.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	restarted.ObserveMarketPrice(schema.MarketKey{Provider: "paper", Symbol: "BTC-USDT"}, decimal.NewFromInt(100), schema.Signal{At: time.Now()})
	var breach *risk.BreachError
	if err := lambda.SubmitMarketOrder(ctx, schema.Signal{At: time.Now(), Provider: "paper"}, "paper", "BTC-USDT", schema.TradeSideSell, "2"); !errors.As(err, &breach) || breach.Type != risk.BreachTypeConcurrency {
		t.Fatalf("restart lost open reservation: %v", err)
	}
	report("fill", schema.ExecReportStateFILLED, "3", "104")
	report("duplicate", schema.ExecReportStateFILLED, "3", "104")
	report("late", schema.ExecReportStatePARTIAL, "2", "102")
	order = readOrder(submitted.ClientOrderID)
	if order.State != "FILLED" || order.CompletedAt == nil || order.Metadata["tif"] != "GTC" || order.ExternalReference != "venue-1" {
		t.Fatalf("wrong final order: %+v", order)
	}
	fills, err := store.ListExecutions(ctx, orderstore.ExecutionQuery{StrategyInstance: id, OrderID: order.ID})
	if err != nil || len(fills) != 2 {
		t.Fatalf("executions: %+v, %v", fills, err)
	}
	if observer.filled != 1 || outsider.filled != 0 {
		t.Fatalf("unexpected fills: owner=%d outsider=%d", observer.filled, outsider.filled)
	}
	var qty, value, fees decimal.Decimal
	for _, fill := range fills {
		if fill.Fee != nil {
			fees = fees.Add(decimal.RequireFromString(*fill.Fee))
		}
		delta := decimal.RequireFromString(fill.Quantity)
		qty = qty.Add(delta)
		value = value.Add(delta.Mul(decimal.RequireFromString(fill.Price)))
	}
	if !fees.Equal(decimal.RequireFromString("0.05")) {
		t.Fatalf("late fee not reconciled: %s", fees)
	}
	if !qty.Equal(decimal.NewFromInt(3)) || !value.Equal(decimal.NewFromInt(312)) {
		t.Fatalf("wrong total quantity %s or value %s", qty, value)
	}
	if err := lambda.SubmitMarketOrder(ctx, schema.Signal{At: time.Now(), Provider: "paper"}, "paper", "BTC-USDT", schema.TradeSideSell, "2"); err != nil {
		t.Fatal(err)
	}
	if submitted.OrderType != schema.OrderTypeMarket || submitted.Price != nil || submitted.ClientOrderID == order.ClientOrderID {
		t.Fatalf("market request: %+v", submitted)
	}
	exchangeID = "venue-2"
	report("cancel", schema.ExecReportStateCANCELLED, "0.5", "101")
	if got := readOrder(submitted.ClientOrderID); got.State != "CANCELLED" || got.CompletedAt == nil || got.ExternalReference != exchangeID {
		t.Fatalf("cancelled order: %+v", got)
	}
	fills, err = store.ListExecutions(ctx, orderstore.ExecutionQuery{StrategyInstance: id})
	if err != nil || len(fills) != 3 {
		t.Fatalf("cancel with final fill: %+v, %v", fills, err)
	}
}

type failingOrderStore struct {
	orderstore.Store
	err error
}

func (s failingOrderStore) CreateOrder(context.Context, orderstore.Order) error { return s.err }

func TestFailedSubmissionReleasesRiskReservation(t *testing.T) {
	rm := risk.NewManager(risk.Limits{MaxConcurrentOrders: 1, OrderThrottle: 100, OrderBurst: 8})
	rm.ObserveMarketPrice(schema.MarketKey{Provider: "paper", Symbol: "BTC-USDT"}, decimal.NewFromInt(100), schema.Signal{At: time.Now()})
	failure := errors.New("database unavailable")
	rejected := errors.New("rejected")
	sends := 0
	send := func(schema.OrderRequest) error { sends++; return rejected }
	first := newOrderTestLambda(t, "one", false, send, rm, failingOrderStore{err: failure})
	second := newOrderTestLambda(t, "two", false, send, rm, acceptedRecorder{})
	dry := newOrderTestLambda(t, "simulation", true, send, rm, failingOrderStore{err: failure})
	ctx := t.Context()
	if err := dry.SubmitMarketOrder(ctx, schema.Signal{At: time.Now(), Provider: "paper"}, "paper", "BTC-USDT", schema.TradeSideBuy, "1"); err != nil || sends != 0 {
		t.Fatalf("dry run reached store or sender: %v, %d", err, sends)
	}
	if err := first.SubmitMarketOrder(ctx, schema.Signal{At: time.Now(), Provider: "paper"}, "paper", "BTC-USDT", schema.TradeSideBuy, "1"); !errors.Is(err, failure) || sends != 0 {
		t.Fatalf("expected failure before sending: %v, %d", err, sends)
	}
	price := "100"
	for i := 1; i <= 2; i++ {
		if err := second.SubmitOrder(ctx, schema.Signal{At: time.Now(), Provider: "paper"}, "paper", "BTC-USDT", schema.TradeSideBuy, "1", &price); !errors.Is(err, rejected) || sends != i {
			t.Fatalf("submission %d: %v, sends=%d", i, err, sends)
		}
	}
}

func TestUncertainSubmissionWaitsForDefinitiveReport(t *testing.T) {
	rm := risk.NewManager(risk.Limits{MaxConcurrentOrders: 1, OrderThrottle: 100, OrderBurst: 10})
	rm.ObserveMarketPrice(schema.MarketKey{Provider: "paper", Symbol: "BTC-USDT"}, decimal.NewFromInt(100), schema.Signal{At: time.Now()})
	var sent schema.OrderRequest
	sends := 0
	lambda := newOrderTestLambda(t, "owner", false, func(req schema.OrderRequest) error {
		sent = req
		sends++
		return schema.ErrOrderOutcomeUnknown
	}, rm, acceptedRecorder{})
	submit := func() error {
		return lambda.SubmitMarketOrder(t.Context(), schema.Signal{At: time.Now(), Provider: "paper"}, "paper", "BTC-USDT", schema.TradeSideBuy, "1")
	}
	if err := submit(); !errors.Is(err, schema.ErrOrderOutcomeUnknown) {
		t.Fatal(err)
	}
	report := schema.ExecReportPayload{ClientOrderID: sent.ClientOrderID, State: schema.ExecReportStateEXPIRED}
	if rm.HandleExecution("other", sent.Provider, sent.Symbol, report) || rm.HandleExecution(sent.ConsumerID, "other", sent.Symbol, report) {
		t.Fatal("foreign report consumed an open order")
	}
	var breach *risk.BreachError
	if err := submit(); !errors.As(err, &breach) || breach.Type != risk.BreachTypeConcurrency || sends != 1 {
		t.Fatalf("ambiguous response lost reservation: %v, sends=%d", err, sends)
	}
	rm.HandleExecution(sent.ConsumerID, sent.Provider, sent.Symbol, report)
	if err := submit(); !errors.Is(err, schema.ErrOrderOutcomeUnknown) || sends != 2 {
		t.Fatalf("terminal report did not release reservation: %v", err)
	}
}

type gateHookStore struct {
	orderstore.Store
	onCreate               func()
	pending                string
	rejected, disconnected bool
}

func (s *gateHookStore) ArmOrder(context.Context, string, string) error { return nil }
func (s *gateHookStore) CreateOrder(_ context.Context, r orderstore.Order) error {
	s.pending = r.ID
	s.onCreate()
	return nil
}
func (s *gateHookStore) UpdateOrder(ctx context.Context, r orderstore.OrderUpdate) error {
	s.rejected = r.State == "REJECTED" && r.ID == s.pending && ctx.Err() == nil
	if s.disconnected {
		return errors.New("db write failed")
	}
	return nil
}
func TestStopBetweenReservationAndDispatchNeverReachesAdapter(t *testing.T) {
	for _, mode := range []string{"halt", "pause-resume", "cancel", "lost-write"} {
		ctx, cancel := context.WithCancel(t.Context())
		m := risk.NewManager(risk.Limits{MaxConcurrentOrders: 1, OrderBurst: 5, OrderThrottle: 100})
		store := &gateHookStore{disconnected: mode == "lost-write"}
		store.onCreate = func() {
			if mode == "cancel" {
				cancel()
				return
			}
			h, err := m.HaltOrders()
			if err != nil {
				t.Fatal(err)
			}
			if mode == "pause-resume" || mode == "lost-write" {
				if _, err := m.ResumeOrders(h.Revision); err != nil {
					t.Fatal(err)
				}
			}
		}
		sends := 0
		l := newOrderTestLambda(t, "one", false, func(schema.OrderRequest) error { sends++; return nil }, m, store)
		price := "5"
		err := l.SubmitOrder(ctx, schema.Signal{At: time.Now(), Provider: "paper"}, "paper", "BTC-USDT", schema.TradeSideBuy, "1", &price)
		cancel()
		if err == nil || sends != 0 || !store.rejected {
			t.Fatal("downstream leak", mode, err, sends, store.rejected)
		}
		if mode == "halt" {
			_, h := m.Snapshot()
			_, _ = m.ResumeOrders(h.Revision)
		}
		store.onCreate = func() {}
		err = l.SubmitOrder(t.Context(), schema.Signal{At: time.Now(), Provider: "paper"}, "paper", "BTC-USDT", schema.TradeSideBuy, "1", &price)
		if mode == "lost-write" {
			if err == nil || sends != 0 {
				t.Fatal("lost unknown commitment")
			}
		} else if err != nil || sends != 1 {
			t.Fatal(mode, err, sends)
		}
	}
}

func TestQueuedReportCannotTriggerRecreatedInstance(t *testing.T) {
	old, newOwner := uuid.NewString(), uuid.NewString()
	cfg := Config{OriginID: newOwner, Providers: []string{"paper"}, ProviderSymbols: map[string][]string{"paper": {"BTC-USDT"}}}
	observer := new(fillObserver)
	instance := NewBaseLambda("desk", cfg, nil, nil, nil, observer, nil, nil)
	evt := schema.Event{Type: schema.EventTypeExecReport, Provider: "paper", Symbol: "BTC-USDT", ConsumerID: old, Payload: schema.ExecReportPayload{State: schema.ExecReportStateFILLED}}
	instance.handleExecReport(t.Context(), &evt)
	if observer.filled != 0 {
		t.Fatal("old queued fill delivered to new owner")
	}
	evt.ConsumerID = newOwner
	instance.handleExecReport(t.Context(), &evt)
	if observer.filled != 1 {
		t.Fatal("legitimate replacement fill not delivered")
	}
}
