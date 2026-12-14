package ledger_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

func TestMain(m *testing.M) { os.Exit(testpostgres.Run(m)) }

const originID = "defe721d-54c5-4581-9c7c-de98bbe087e2"

type lostCommitResponse struct {
	orderstore.Store
	lose bool
}

func (s *lostCommitResponse) WithTransaction(ctx context.Context, fn func(context.Context, orderstore.Tx) error) error {
	if err := s.Store.WithTransaction(ctx, fn); err != nil {
		return err
	}
	if s.lose {
		s.lose = false
		return errors.New("connection lost after commit")
	}
	return nil
}

func TestAccountProjectionSurvivesReplayWithoutSubscribers(t *testing.T) {
	ctx := t.Context()
	db := testpostgres.New(t)
	if err := postgres.NewContextStore(db, context.Context.Err).SaveProvider(ctx, providerstore.Snapshot{Name: "local", Adapter: "paper"}); err != nil {
		t.Fatal(err)
	}
	if err := postgres.NewContextStore(db, context.Context.Err).Save(ctx, strategystore.Snapshot{OriginID: originID, ID: "owner", Strategy: strategystore.Strategy{Identifier: "noop"}}); err != nil {
		t.Fatal(err)
	}
	store := &lostCommitResponse{Store: postgres.NewOrderStore(db, context.Context.Err)}
	accounts := &ledger.Ledger{Orders: store, Risk: risk.NewManager(risk.Limits{MaxConcurrentOrders: 1, OrderThrottle: 100, OrderBurst: 20, MaxNotionalValue: decimal.NewFromInt(100)})}
	at := time.UnixMilli(1700000000100).UTC()
	balance := func(value string, ts time.Time) {
		t.Helper()
		err := accounts.Apply(ctx, &schema.Event{Type: schema.EventTypeBalanceUpdate, Provider: "local", Symbol: "USD", Payload: schema.BalanceUpdatePayload{
			Currency: "USD", Total: value, Available: value, Timestamp: ts,
		}})
		if err != nil {
			t.Fatal(err)
		}
	}
	balance("1", at)
	balance("2", at.Add(500*time.Millisecond))
	balance("1", at)
	rows, err := store.ListBalances(ctx, orderstore.BalanceQuery{Provider: "local", Asset: "USD", Limit: 3})
	if err != nil || len(rows) != 2 || rows[0].SnapshotAt != at.UnixMilli()+500 || !decimal.RequireFromString(rows[0].Available).Equal(decimal.NewFromInt(2)) {
		t.Errorf("replayed balance overwrote newer sample: %+v, %v", rows, err)
	}

	order := orderstore.Order{OriginID: originID,
		ID: uuid.NewString(), ClientOrderID: "test-local", Provider: "local", StrategyInstance: "owner", Symbol: "BTC-USDT",
		Quantity: "1", Type: "Market", Side: "Buy", State: "PENDING", Metadata: map[string]any{"reservationPrice": "90"},
	}
	if err := store.CreateOrder(ctx, order); err != nil {
		t.Fatal(err)
	}
	if err := accounts.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	accounts.Risk.UpdateLimits(risk.Limits{OrderThrottle: 100, OrderBurst: 20, MaxNotionalValue: decimal.NewFromInt(100)})
	price := "20"
	req := &schema.OrderRequest{ClientOrderID: "two", Provider: "local", Symbol: "BTC-USDT", OrderType: schema.OrderTypeLimit, Price: &price, Side: schema.TradeSideBuy, Quantity: "1"}
	var breach *risk.BreachError
	if _, err := accounts.Risk.ReserveOrder(ctx, req); !errors.As(err, &breach) || breach.Type != risk.BreachTypeNotionalLimit {
		t.Errorf("restored market order lost its reserved price: %v", err)
	}
	accounts.Risk.ReleaseOrder("two")
	accounts.Risk.UpdateLimits(risk.Limits{OrderThrottle: 100, OrderBurst: 20, MaxConcurrentOrders: 1, MaxPositionSize: decimal.NewFromInt(1)})
	apply := func(state schema.ExecReportState, qty, avg string) (*schema.Event, error) {
		evt := &schema.Event{Type: schema.EventTypeExecReport, Provider: order.Provider, Symbol: order.Symbol, Payload: schema.ExecReportPayload{
			ClientOrderID: order.ClientOrderID, ExchangeOrderID: "1", Side: schema.TradeSideBuy, OrderType: schema.OrderTypeMarket, Quantity: "1", State: state, FilledQuantity: qty, AvgFillPrice: avg, Timestamp: at,
		}}
		return evt, accounts.Apply(ctx, evt)
	}
	for _, bad := range []struct {
		state    schema.ExecReportState
		qty, avg string
	}{
		{schema.ExecReportStatePARTIAL, "2", "90"}, {schema.ExecReportStateFILLED, "0", "90"}, {schema.ExecReportStateFILLED, "1", ""},
	} {
		if _, err := apply(bad.state, bad.qty, bad.avg); err == nil {
			t.Errorf("accepted corrupt report: %+v", bad)
		}
	}
	store.lose = true
	if _, err := apply(schema.ExecReportStateFILLED, "1", "90"); err == nil {
		t.Fatal("commit error suppressed")
	}
	evt, err := apply(schema.ExecReportStateFILLED, "1", "90")
	if err != nil || evt.ConsumerID != "" {
		t.Fatalf("replay callback or error: %v, %v", evt, err)
	}
	if _, err := accounts.Risk.ReserveOrder(ctx, req); !errors.As(err, &breach) || breach.Type != risk.BreachTypePositionLimit {
		t.Fatalf("missing committed position: %v", err)
	}
	req.Side = schema.TradeSideSell
	if _, err := accounts.Risk.ReserveOrder(ctx, req); err != nil {
		t.Fatalf("stale reservation after replay: %v", err)
	}
	execs, err := store.ListExecutions(ctx, orderstore.ExecutionQuery{OrderID: order.ID})
	if err != nil || len(execs) != 1 || execs[0].TradedAt != at.UnixMilli() {
		t.Fatalf("wrong execution history: %+v, %v", execs, err)
	}
}

func TestUncertainPartialBeforeTerminalRetainsItsPosition(t *testing.T) {
	ctx := t.Context()
	db := testpostgres.New(t)
	if err := postgres.NewContextStore(db, context.Context.Err).SaveProvider(ctx, providerstore.Snapshot{Name: "p", Adapter: "local"}); err != nil {
		t.Fatal(err)
	}
	if err := postgres.NewContextStore(db, context.Context.Err).Save(ctx, strategystore.Snapshot{OriginID: originID, ID: "owner", Strategy: strategystore.Strategy{Identifier: "noop"}}); err != nil {
		t.Fatal(err)
	}
	writer := &lostCommitResponse{Store: postgres.NewOrderStore(db, context.Context.Err)}
	r := risk.NewManager(risk.Limits{MaxPositionSize: decimal.NewFromInt(3), OrderThrottle: 50, OrderBurst: 20})
	accounts := &ledger.Ledger{Risk: r, Orders: writer}
	order := orderstore.Order{OriginID: originID, ID: uuid.NewString(), Provider: "p", StrategyInstance: "owner", ClientOrderID: "one", Symbol: "X-Y", Side: "Buy", Quantity: "3", Type: "Limit", State: "PENDING", Metadata: map[string]any{"reservationPrice": "10"}}
	if err := writer.CreateOrder(ctx, order); err != nil {
		t.Fatal(err)
	}
	if err := accounts.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	apply := func(state schema.ExecReportState, qty, px string) error {
		return accounts.Apply(ctx, &schema.Event{Provider: "p", Symbol: "X-Y", Type: schema.EventTypeExecReport, Payload: schema.ExecReportPayload{ClientOrderID: "one", ExchangeOrderID: "42", Side: schema.TradeSideBuy, OrderType: schema.OrderTypeLimit, Quantity: "3", Timestamp: time.Now(), State: state, FilledQuantity: qty, AvgFillPrice: px}})
	}
	writer.lose = true
	if err := apply(schema.ExecReportStatePARTIAL, "1", "10"); err == nil {
		t.Fatal("commit reply not lost")
	}
	price := "10"
	req := schema.OrderRequest{Provider: "p", Symbol: "X-Y", Side: schema.TradeSideSell, OrderType: schema.OrderTypeLimit, Price: &price, Quantity: "1", ClientOrderID: "new"}
	if _, err := r.ReserveOrder(ctx, &req); !errors.Is(err, risk.ErrProjectionPending) {
		t.Fatal("uncertain projection did not block", err)
	}
	if err := apply(schema.ExecReportStateCANCELLED, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := apply(schema.ExecReportStatePARTIAL, "1", "10"); err != nil {
		t.Fatal(err)
	}
	req.Side, req.Quantity = schema.TradeSideBuy, "3"
	var breach *risk.BreachError
	if _, err := r.ReserveOrder(ctx, &req); !errors.As(err, &breach) || breach.Type != risk.BreachTypePositionLimit {
		t.Fatal("lost partial position", err)
	}
	req.Quantity = "2"
	if _, err := r.ReserveOrder(ctx, &req); err != nil {
		t.Fatal("counted fill twice", err)
	}
}

type rollbackReport struct {
	orderstore.Store
	fail bool
}

func (s *rollbackReport) WithTransaction(ctx context.Context, fn func(context.Context, orderstore.Tx) error) error {
	if s.fail {
		return errors.New("rolled back")
	}
	return s.Store.WithTransaction(ctx, fn)
}

func TestConflictingPrivateReportsPreserveIdentityAndProjectionBarrier(t *testing.T) {
	ctx := t.Context()
	db := testpostgres.New(t)
	if err := postgres.NewContextStore(db, context.Context.Err).SaveProvider(ctx, providerstore.Snapshot{Name: "venue", Adapter: "local"}); err != nil {
		t.Fatal(err)
	}
	if err := postgres.NewContextStore(db, context.Context.Err).Save(ctx, strategystore.Snapshot{OriginID: originID, ID: "owner", Strategy: strategystore.Strategy{Identifier: "noop"}}); err != nil {
		t.Fatal(err)
	}
	store := &rollbackReport{Store: postgres.NewOrderStore(db, context.Context.Err)}
	r := risk.NewManager(risk.Limits{OrderThrottle: 50, OrderBurst: 20, KillSwitchEnabled: true, MaxRiskBreaches: 1})
	accounts := &ledger.Ledger{Risk: r, Orders: store}
	original := orderstore.Order{OriginID: originID, ID: uuid.NewString(), Provider: "venue", StrategyInstance: "owner", ClientOrderID: "one", Symbol: "X-Y", Side: "Buy", Quantity: "3", Type: "Limit", State: "PENDING", Metadata: map[string]any{"reservationPrice": "10"}}
	if err := store.CreateOrder(ctx, original); err != nil {
		t.Fatal(err)
	}
	if err := accounts.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	apply := func(r schema.ExecReportPayload) error {
		return accounts.Apply(ctx, &schema.Event{Provider: "venue", Symbol: "X-Y", Type: schema.EventTypeExecReport, Payload: r})
	}
	ack := schema.ExecReportPayload{ClientOrderID: "one", ExchangeOrderID: "42", Side: schema.TradeSideBuy, OrderType: schema.OrderTypeLimit, Quantity: "3", Timestamp: time.Now(), State: schema.ExecReportStateACK, FilledQuantity: "0"}
	if err := apply(ack); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []func(*schema.ExecReportPayload){
		func(r *schema.ExecReportPayload) { r.ExchangeOrderID = "43" },
		func(r *schema.ExecReportPayload) { r.Side = schema.TradeSideSell },
		func(r *schema.ExecReportPayload) { r.OrderType = schema.OrderTypeMarket },
		func(r *schema.ExecReportPayload) { r.Quantity = "4" },
		func(r *schema.ExecReportPayload) { r.FilledQuantity = "1" },
		func(r *schema.ExecReportPayload) { r.State = schema.ExecReportStateACK },
	} {
		report := ack
		report.State, report.FilledQuantity, report.AvgFillPrice = schema.ExecReportStateFILLED, "3", "10"
		bad(&report)
		if err := apply(report); err == nil {
			t.Fatalf("invalid report completed an order: %+v", report)
		}
	}
	open, err := store.OpenOrders(ctx, nil)
	if err != nil || len(open) != 1 || open[0].ExternalReference != "42" || open[0].Filled != "0" {
		t.Fatal("corrupt identity or fill", open, err)
	}
	if err := apply(ack); err != nil {
		t.Fatal(err)
	}
	if _, state := r.Snapshot(); state.Cause != "projecting" {
		t.Fatalf("an untrusted duplicate cleared a conflict: %+v", state)
	}
	if state, err := accounts.BeginLookup(open[0].Key).Confirm(ctx, ack); err != nil || state != schema.ExecReportStateACK {
		t.Fatal("could not validate original ID", state, err)
	}
	if _, state := r.Snapshot(); state.Cause != "active" || state.Reservations != 1 {
		t.Fatalf("wrong terminal poisoned an authenticated ACK: %+v", state)
	}
	rejected := ack
	rejected.State = schema.ExecReportStateREJECTED
	store.fail = true
	if err := apply(rejected); err == nil {
		t.Fatal("suppressed transaction failure")
	}
	store.fail = false
	if err := apply(ack); err != nil {
		t.Fatal(err)
	}
	if _, state := r.Snapshot(); state.Cause != "projecting" {
		t.Fatal("old acknowledgement cleared unconfirmed terminal", state)
	}
	if err := apply(rejected); err != nil {
		t.Fatal(err)
	}
	if _, state := r.Snapshot(); state.Cause != "automatic" || state.BreachCount != 1 {
		t.Fatal(state)
	}
}

func TestFullResponseAndWebSocketChargeEachMatchOnce(t *testing.T) {
	db := testpostgres.New(t)
	ctx := t.Context()
	if err := postgres.NewContextStore(db, context.Context.Err).SaveProvider(ctx, providerstore.Snapshot{Name: "venue", Adapter: "local"}); err != nil {
		t.Fatal(err)
	}
	if err := postgres.NewContextStore(db, context.Context.Err).Save(ctx, strategystore.Snapshot{OriginID: originID, ID: "owner", Strategy: strategystore.Strategy{Identifier: "noop"}}); err != nil {
		t.Fatal(err)
	}
	orders := postgres.NewOrderStore(db, context.Context.Err)
	l := ledger.Ledger{Orders: orders, Risk: risk.NewManager(risk.Limits{OrderThrottle: 50, OrderBurst: 20})}
	for _, flow := range []string{"full", "ws-first", "ws-last-first", "ws-many-first", "aggregate-only"} {
		order := orderstore.Order{OriginID: originID, ID: uuid.NewString(), Provider: "venue", StrategyInstance: "owner", ClientOrderID: flow, Symbol: "X-Y", Side: "Buy", Quantity: "3", Type: "Market", State: "PENDING", Metadata: map[string]any{"reservationPrice": "10"}}
		if err := orders.CreateOrder(ctx, order); err != nil {
			t.Fatal(err)
		}
		if err := l.Restore(ctx); err != nil {
			t.Fatal(err)
		}
		full := schema.ExecReportPayload{ClientOrderID: flow, ExchangeOrderID: flow, Side: schema.TradeSideBuy, OrderType: schema.OrderTypeMarket, Quantity: "3", FilledQuantity: "3", AvgFillPrice: "12", State: schema.ExecReportStateFILLED, Timestamp: time.Now(), Matches: []schema.MatchedFill{
			{TradeID: "1", Quantity: "1", Price: "10", Fee: "0.001", FeeAsset: "BTC"}, {TradeID: "2", Quantity: "2", Price: "13", Fee: "0.02", FeeAsset: "USDT"},
		}}
		if flow == "aggregate-only" {
			full.Matches = nil
		}
		first, second := full, full
		first.Matches, second.Matches = nil, nil
		first.LastQuantity, first.FilledQuantity, first.AvgFillPrice, first.State = "1", "1", "10", schema.ExecReportStatePARTIAL
		second.LastQuantity = "2"
		first.CommissionAmount, first.CommissionAsset = "0.001", "BTC"
		second.CommissionAmount, second.CommissionAsset = "0.02", "USDT"
		emit := func(r schema.ExecReportPayload) {
			t.Helper()
			if err := l.Apply(ctx, &schema.Event{Type: schema.EventTypeExecReport, Provider: order.Provider, Symbol: order.Symbol, Payload: r}); err != nil {
				t.Fatal(flow, err)
			}
		}
		if flow == "ws-first" {
			early := first
			early.CommissionAmount = ""
			early.CommissionAsset = ""
			emit(early)
		}
		if flow == "ws-many-first" {
			early := second
			early.State, early.FilledQuantity, early.AvgFillPrice, early.LastQuantity = schema.ExecReportStatePARTIAL, "2", "11.5", "1"
			emit(early)
			full.Matches = []schema.MatchedFill{
				full.Matches[0], {TradeID: "2", Quantity: "1", Price: "13", Fee: "0.007", FeeAsset: "USDT"}, {TradeID: "3", Quantity: "1", Price: "13", Fee: "0.013", FeeAsset: "USDT"},
			}
		}
		if flow == "ws-last-first" {
			emit(second)
			bad := full
			bad.AvgFillPrice = "13"
			bad.Matches = []schema.MatchedFill{full.Matches[0], {TradeID: "2", Quantity: "2", Price: "14.5", Fee: "0.02", FeeAsset: "USDT"}}
			evt := &schema.Event{Type: schema.EventTypeExecReport, Provider: order.Provider, Symbol: order.Symbol, Payload: bad}
			if err := l.Apply(ctx, evt); err == nil || evt.ConsumerID != "" {
				t.Fatal("contradictory value replaced the aggregate")
			}
			before, err := orders.ListExecutions(ctx, orderstore.ExecutionQuery{OrderID: order.ID})
			if err != nil || len(before) != 1 || before[0].Quantity != "3" || before[0].Price != "12" || before[0].Fee != nil {
				t.Fatal("aggregate corrupted", before, err)
			}
		}
		emit(full)
		emit(first)
		emit(second)
		emit(full)
		rows, err := orders.ListExecutions(ctx, orderstore.ExecutionQuery{OrderID: order.ID})
		if err != nil {
			t.Fatal(err)
		}
		if flow == "aggregate-only" {
			if len(rows) != 1 || rows[0].Fee != nil {
				t.Fatal("assigned the fee of one match to a larger aggregate", rows)
			}
			continue
		}
		if flow == "ws-many-first" {
			if len(rows) != 3 {
				t.Fatal("lost early or final fill", rows)
			}
			for _, e := range rows {
				if e.Quantity != "1" || e.Fee == nil || *e.Fee != map[string]string{"1": "0.001", "2": "0.007", "3": "0.013"}[e.ExecutionID] {
					t.Fatal("wrong fees after splitting partial", e)
				}
			}
			continue
		}
		if len(rows) != 2 {
			t.Fatal("fill boundaries lost", rows)
		}
		for _, e := range rows {
			if e.Fee == nil || e.FeeAsset == nil {
				t.Fatal("missing commission", flow, e)
			}
			switch e.ExecutionID {
			case "1":
				if e.Quantity != "1" || e.Price != "10" || *e.Fee != "0.001" || *e.FeeAsset != "BTC" {
					t.Fatal(e)
				}
			case "3":
				if e.Quantity != "2" || e.Price != "13" || *e.Fee != "0.02" || *e.FeeAsset != "USDT" {
					t.Fatal(e)
				}
			default:
				t.Fatal(e)
			}
		}
	}
}
