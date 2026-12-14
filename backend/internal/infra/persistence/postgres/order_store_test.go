package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
	"github.com/google/uuid"
)

func TestOrderStoreNilPool(t *testing.T) {
	store := NewOrderStore(nil, context.Context.Err)
	ctx := context.Background()
	order := orderstore.Order{ID: "abc", Provider: "binance", StrategyInstance: "lambda-1", ClientOrderID: "client-1", Symbol: "BTC-USDT", Side: "BUY", Type: "Limit", Quantity: "1", State: "pending", PlacedAt: 0}
	if err := store.CreateOrder(ctx, order); err == nil {
		t.Fatalf("expected error when pool nil")
	}
	if err := store.UpdateOrder(ctx, orderstore.OrderUpdate{ID: "abc", State: "ack"}); err == nil {
		t.Fatalf("expected error when pool nil")
	}
	exec := orderstore.Execution{OrderID: "abc", Provider: "binance", ExecutionID: "1", Quantity: "1", Price: "10", Liquidity: "Taker", TradedAt: 0}
	if err := store.RecordExecution(ctx, exec); err == nil {
		t.Fatalf("expected error when pool nil")
	}
	bal := orderstore.BalanceSnapshot{Provider: "binance", Asset: "USDT", Total: "1", Available: "1", SnapshotAt: 0}
	if err := store.UpsertBalance(ctx, bal); err == nil {
		t.Fatalf("expected error when pool nil")
	}
	if err := store.WithTransaction(ctx, func(ctx context.Context, tx orderstore.Tx) error {
		return nil
	}); err == nil {
		t.Fatalf("expected error when pool nil")
	}
	if _, err := store.ListOrders(ctx, orderstore.OrderQuery{StrategyInstance: "lambda-1"}); err == nil {
		t.Fatalf("expected error when pool nil")
	}
	if _, err := store.ListExecutions(ctx, orderstore.ExecutionQuery{StrategyInstance: "lambda-1"}); err == nil {
		t.Fatalf("expected error when pool nil")
	}
	if _, err := store.ListBalances(ctx, orderstore.BalanceQuery{Provider: "binance"}); err == nil {
		t.Fatalf("expected error when pool nil")
	}
}

// The next gateway must never build its opening positions and its
// open-order set on opposite sides of an old projection's COMMIT.
func TestStartupCannotPassAnInFlightAccountWrite(t *testing.T) {
	db := testpostgres.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	original, err := risk.Open(ctx, risk.Limits{}, NewRiskJournal(db))
	if err != nil {
		t.Fatal(err)
	}
	store := NewOrderStore(db, original.VerifyWriter)
	var successor *risk.Manager
	err = store.WithTransaction(ctx, func(ctx context.Context, _ orderstore.Tx) error {
		if err := original.Close(ctx, false); err != nil {
			return err
		}
		next, err := risk.Open(ctx, risk.Limits{}, NewRiskJournal(db))
		if err != nil {
			return err
		}
		successor = next
		t.Cleanup(func() {
			if err := next.Close(context.Background(), false); err != nil {
				t.Error(err)
			}
		})
		if err := NewContextStore(db, next.VerifyWriter).CheckRestoreSettled(ctx); !errors.Is(err, contextstore.ErrUnverified) {
			t.Errorf("startup crossed unfinished projection: %v", err)
		}
		return nil
	})
	if err != nil || successor == nil {
		t.Fatal("initial write did not finish", err)
	}
	if err := NewContextStore(db, successor.VerifyWriter).CheckRestoreSettled(ctx); err != nil {
		t.Fatal(err)
	}
}

// Only the original session goes away. A working pool isn't authority
// to arm unsent orders, confirm receipts, change holdings or repair funds.
func TestSupersededOrderWriterCannotChangeDebits(t *testing.T) {
	ctx := t.Context()
	db := testpostgres.New(t)
	session := NewRiskJournal(db)
	original, err := risk.Open(ctx, risk.Limits{}, session)
	if err != nil {
		t.Fatal(err)
	}
	prior := NewOrderStore(db, original.VerifyWriter)
	defs := NewContextStore(db, original.VerifyWriter)
	if err := defs.SaveProvider(ctx, providerstore.Snapshot{Name: "desk", Adapter: "local"}); err != nil {
		t.Fatal(err)
	}
	origin := uuid.NewString()
	if err := defs.Save(ctx, strategystore.Snapshot{OriginID: origin, ID: "bot", Strategy: strategystore.Strategy{Identifier: "meter"}}); err != nil {
		t.Fatal(err)
	}
	pending := orderstore.Order{ID: uuid.NewString(), Provider: "desk", OriginID: origin, StrategyInstance: "bot", ClientOrderID: "pending", Owner: "local", Symbol: "BTC-USDT", Type: "Market", Side: "BUY", Quantity: "1", State: "PENDING", Metadata: map[string]any{"awaitingDispatch": true, "reservationPrice": "40"}}
	sent := pending
	sent.ID, sent.ClientOrderID = uuid.NewString(), "sent"
	for _, row := range []orderstore.Order{pending, sent} {
		if err := prior.CreateOrder(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	if err := prior.ArmOrder(ctx, sent.ID, sent.Owner); err != nil {
		t.Fatal(err)
	}
	if err := session.Close(ctx, false); err != nil {
		t.Fatal(err)
	}
	next, err := risk.Open(ctx, risk.Limits{}, NewRiskJournal(db))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := next.Close(ctx, false); err != nil {
			t.Error(err)
		}
	}()
	if err := NewContextStore(db, next.VerifyWriter).CheckRestoreSettled(ctx); err != nil {
		t.Fatal(err)
	}
	current := NewOrderStore(db, next.VerifyWriter)
	fresh := pending
	fresh.ID, fresh.ClientOrderID = uuid.NewString(), "new"
	key := orderstore.Key{Provider: sent.Provider, Symbol: sent.Symbol, ClientOrderID: sent.ClientOrderID}
	execution := orderstore.Execution{OrderID: sent.ID, Provider: sent.Provider, ExecutionID: "1", Quantity: "1", Price: "40", TradedAt: time.Now().UnixMilli()}
	balance := orderstore.BalanceSnapshot{Provider: sent.Provider, Asset: "USDT", Total: "40", Available: "0", SnapshotAt: execution.TradedAt}
	checks := map[string]error{
		"reserve": prior.CreateOrder(ctx, fresh),
		"arm":     prior.ArmOrder(ctx, pending.ID, pending.Owner),
		"raise":   prior.RaiseReservation(ctx, sent.ID, sent.Owner, "60"),
		"bind":    prior.BindReceipt(ctx, key, sent.Owner, "42"),
		"reject":  prior.UpdateOrder(ctx, orderstore.OrderUpdate{ID: pending.ID, OnlyPending: true, State: "REJECTED"}),
		"fill":    prior.RecordExecution(ctx, execution),
		"balance": prior.UpsertBalance(ctx, balance),
	}
	for name, err := range checks {
		if !errors.Is(err, risk.ErrGateStorage) {
			t.Errorf("superseded %s: %v", name, err)
		}
	}
	exposure, err := current.LoadExposure(ctx)
	if err != nil || len(exposure.Open) != 2 || len(exposure.Positions) != 0 {
		t.Fatal("exposure changed", exposure, err)
	}
	for _, row := range exposure.Open {
		if row.ExternalReference != "" || row.AwaitingDispatch != (row.ClientOrderID == pending.ClientOrderID) || row.Price != "40" {
			t.Fatal("stale writer changed reservation", row)
		}
	}
	if rows, err := current.ListBalances(ctx, orderstore.BalanceQuery{Provider: sent.Provider, Asset: "USDT"}); err != nil || len(rows) != 0 {
		t.Fatal("stale balance", rows, err)
	}
	if err := current.BindReceipt(ctx, key, sent.Owner, "42"); !errors.Is(err, risk.ErrGateStorage) {
		t.Fatal("new writer accepted a receipt before restoring exposure", err)
	}
	if err := next.Restore(exposure); err != nil {
		t.Fatal(err)
	}
	if err := current.BindReceipt(ctx, key, sent.Owner, "42"); err != nil {
		t.Fatal("current writer could not bind", err)
	}
}
