package persistence_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	json "github.com/goccy/go-json"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/outboxstore"
	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/strategystore"
	pgstore "github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

func TestPostgresPersistenceStores(t *testing.T) {
	ctx := t.Context()
	testPool := testpostgres.New(t)
	resources := pgstore.NewContextStore(testPool, context.Context.Err)
	orderStore := pgstore.NewOrderStore(testPool, context.Context.Err)
	outboxStore := pgstore.NewOutboxStore(testPool)

	providerSnapshot := providerstore.Snapshot{
		Name:        "binance",
		DisplayName: "Binance Futures",
		Adapter:     "binance.futures",
		Config: map[string]any{
			"apiKey":    "abc",
			"apiSecret": "xyz",
		},
		Status: "active",
		Metadata: map[string]any{
			"region": "sg",
		},
	}
	if err := resources.SaveProvider(ctx, providerSnapshot); err != nil {
		t.Fatalf("save provider: %v", err)
	}

	routes := []providerstore.RouteSnapshot{
		{
			Type:     schema.RouteTypeTrade,
			WSTopics: []string{"trades"},
			RestFns: []providerstore.RouteRestFn{
				{
					Name:     "ticker",
					Endpoint: "/api/v3/ticker",
					Interval: time.Second * 30,
					Parser:   "tickerParser",
				},
			},
			Filters: []providerstore.RouteFilter{
				{
					Field: "symbol",
					Op:    "eq",
					Value: "BTCUSDT",
				},
			},
		},
	}
	if err := resources.SaveRoutes(ctx, providerSnapshot.Name, routes); err != nil {
		t.Fatalf("save routes: %v", err)
	}

	strategySnapshot := strategystore.Snapshot{OriginID: uuid.NewString(),
		ID: "strat-" + uuid.NewString(),
		Strategy: strategystore.Strategy{
			Identifier: "momentum",
			Selector:   "momentum-v1",
			Tag:        "beta",
			Hash:       "hash-123",
			Contract:   2,
			Config: map[string]any{
				"window": "24h",
			},
		},
		Providers:       []string{providerSnapshot.Name},
		ProviderSymbols: map[string][]string{providerSnapshot.Name: {"BTCUSDT"}},
		Running:         true,
		Dynamic:         false,
		Baseline:        false,
		Metadata: map[string]any{
			"owner": "qa",
		},
	}
	if err := resources.Save(ctx, strategySnapshot); err != nil {
		t.Fatalf("save strategy: %v", err)
	}

	modified := strategySnapshot
	modified.Strategy.Contract = 1
	if err := resources.Save(ctx, modified); err == nil {
		t.Fatal("reused an order owner for a different script API")
	}
	secondSnapshot := strategySnapshot
	secondSnapshot.OriginID = uuid.NewString()
	secondSnapshot.ID = "strat-" + uuid.NewString()
	if err := resources.Save(ctx, secondSnapshot); err != nil {
		t.Fatalf("save duplicate strategy identifier: %v", err)
	}
	snapshots, err := resources.Load(ctx)
	if err != nil {
		t.Fatalf("load strategy snapshots: %v", err)
	}
	var duplicateCount int
	for _, snapshot := range snapshots {
		if snapshot.Strategy.Identifier == strategySnapshot.Strategy.Identifier && snapshot.Strategy.Tag == strategySnapshot.Strategy.Tag {
			if snapshot.Strategy.Contract != 2 {
				t.Fatal("lost pinned contract", snapshot.Strategy.Contract)
			}
			duplicateCount++
		}
	}
	if duplicateCount < 2 {
		t.Fatalf("expected multiple snapshots for strategy %s tag %s, found %d", strategySnapshot.Strategy.Identifier, strategySnapshot.Strategy.Tag, duplicateCount)
	}

	orderID := uuid.NewString()
	clientOrderID := "cli-" + uuid.NewString()
	price := "27500.50"
	fee := "3.21"
	filledAt := time.Now().Add(2 * time.Minute).UnixMilli()
	ackAt := time.Now().Add(30 * time.Second).UnixMilli()
	doneAt := time.Now().Add(4 * time.Minute).UnixMilli()
	secondOrderID := uuid.NewString()
	secondClientID := "cli-" + uuid.NewString()
	secondQuantity := "  2.5000  "

	err = orderStore.WithTransaction(ctx, func(ctx context.Context, tx orderstore.Tx) error {
		if err := tx.CreateOrder(ctx, orderstore.Order{OriginID: strategySnapshot.OriginID,
			ID:                orderID,
			Provider:          providerSnapshot.Name,
			StrategyInstance:  strategySnapshot.ID,
			ClientOrderID:     clientOrderID,
			Symbol:            "BTCUSDT",
			Side:              "BUY",
			Type:              "LIMIT",
			Quantity:          "1.25",
			Price:             &price,
			State:             "NEW",
			ExternalReference: "ext-1234",
			PlacedAt:          time.Now().UnixMilli(),
			Metadata: map[string]any{
				"source": "integration-test",
			},
		}); err != nil {
			return fmt.Errorf("create order: %w", err)
		}
		if err := tx.UpdateOrder(ctx, orderstore.OrderUpdate{
			ID:             orderID,
			State:          "FILLED",
			AcknowledgedAt: &ackAt,
			CompletedAt:    &doneAt,
			Metadata: map[string]any{
				"status": "completed",
			},
		}); err != nil {
			return fmt.Errorf("update order: %w", err)
		}
		if err := tx.RecordExecution(ctx, orderstore.Execution{
			OrderID:     orderID,
			Provider:    providerSnapshot.Name,
			ExecutionID: "exec-" + uuid.NewString(),
			Quantity:    "1.25",
			Price:       "27499.99",
			Fee:         &fee,
			FeeAsset:    ptr("USDT"),
			Liquidity:   "MAKER",
			TradedAt:    filledAt,
			Metadata: map[string]any{
				"leg": "primary",
			},
		}); err != nil {
			return fmt.Errorf("record execution: %w", err)
		}
		if err := tx.UpsertBalance(ctx, orderstore.BalanceSnapshot{
			Provider:   providerSnapshot.Name,
			Asset:      "USDT",
			Total:      "1000.00",
			Available:  "750.50",
			SnapshotAt: time.Now().UnixMilli(),
			Metadata: map[string]any{
				"account": "primary",
			},
		}); err != nil {
			return fmt.Errorf("upsert balance: %w", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("order transaction: %v", err)
	}

	if err := orderStore.WithTransaction(ctx, func(ctx context.Context, tx orderstore.Tx) error {
		return tx.CreateOrder(ctx, orderstore.Order{OriginID: strategySnapshot.OriginID,
			ID:               secondOrderID,
			Provider:         providerSnapshot.Name,
			StrategyInstance: strategySnapshot.ID,
			ClientOrderID:    secondClientID,
			Symbol:           "ETHUSDT",
			Side:             "SELL",
			Type:             "MARKET",
			Quantity:         secondQuantity,
			State:            "NEW",
			PlacedAt:         time.Now().Add(90 * time.Second).UnixMilli(),
			Metadata: map[string]any{
				"source": "integration-test-secondary",
			},
		})
	}); err != nil {
		t.Fatalf("second order create: %v", err)
	}

	orders, err := orderStore.ListOrders(ctx, orderstore.OrderQuery{
		StrategyInstance: strategySnapshot.ID,
		Provider:         providerSnapshot.Name,
	})
	if err != nil {
		t.Fatalf("list orders: %v", err)
	}
	if len(orders) != 2 {
		t.Fatalf("expected 2 orders, got %d", len(orders))
	}
	var filledOrder, pendingOrder *orderstore.OrderRecord
	for i := range orders {
		switch orders[i].Order.ID {
		case orderID:
			filledOrder = &orders[i]
		case secondOrderID:
			pendingOrder = &orders[i]
		}
	}
	if filledOrder == nil || pendingOrder == nil {
		t.Fatalf("orders missing primary (%v) or secondary (%v)", filledOrder != nil, pendingOrder != nil)
	}
	if filledOrder.Order.Price == nil || !numericEqual(*filledOrder.Order.Price, price) {
		t.Fatalf("expected price %s, got %v", price, filledOrder.Order.Price)
	}
	if filledOrder.CompletedAt == nil || *filledOrder.CompletedAt != doneAt {
		t.Fatalf("expected completedAt %d, got %v", doneAt, filledOrder.CompletedAt)
	}
	if pendingOrder.Order.Price != nil {
		t.Fatalf("expected pending order price to be nil, got %v", pendingOrder.Order.Price)
	}
	if !numericEqual(pendingOrder.Order.Quantity, strings.TrimSpace(secondQuantity)) {
		t.Fatalf("pending order quantity mismatch, got %s", pendingOrder.Order.Quantity)
	}

	stateFiltered, err := orderStore.ListOrders(ctx, orderstore.OrderQuery{
		StrategyInstance: strategySnapshot.ID,
		Provider:         providerSnapshot.Name,
		States:           []string{"FILLED"},
	})
	if err != nil {
		t.Fatalf("list orders with state filter: %v", err)
	}
	if len(stateFiltered) != 1 || stateFiltered[0].Order.ID != orderID {
		t.Fatalf("expected only filled order in filter results")
	}
	cancelledFiltered, err := orderStore.ListOrders(ctx, orderstore.OrderQuery{
		StrategyInstance: strategySnapshot.ID,
		Provider:         providerSnapshot.Name,
		States:           []string{"CANCELLED"},
	})
	if err != nil {
		t.Fatalf("list cancelled orders: %v", err)
	}
	if len(cancelledFiltered) != 0 {
		t.Fatalf("expected zero cancelled orders, got %d", len(cancelledFiltered))
	}

	executions, err := orderStore.ListExecutions(ctx, orderstore.ExecutionQuery{
		StrategyInstance: strategySnapshot.ID,
		Provider:         providerSnapshot.Name,
		OrderID:          orderID,
	})
	if err != nil {
		t.Fatalf("list executions: %v", err)
	}
	if len(executions) != 1 {
		t.Fatalf("expected 1 execution, got %d", len(executions))
	}
	if executions[0].Execution.Fee == nil || !numericEqual(*executions[0].Execution.Fee, fee) {
		t.Fatalf("expected fee %s, got %v", fee, executions[0].Execution.Fee)
	}
	if executions[0].Execution.Price == "" || !numericEqual(executions[0].Execution.Price, "27499.99") {
		t.Fatalf("unexpected execution price %s", executions[0].Execution.Price)
	}

	balances, err := orderStore.ListBalances(ctx, orderstore.BalanceQuery{
		Provider: providerSnapshot.Name,
		Asset:    "USDT",
	})
	if err != nil {
		t.Fatalf("list balances: %v", err)
	}
	if len(balances) != 1 {
		t.Fatalf("expected 1 balance, got %d", len(balances))
	}
	if balances[0].BalanceSnapshot.Asset != "USDT" {
		t.Fatalf("unexpected balance asset %s", balances[0].BalanceSnapshot.Asset)
	}
	latestBalance := orderstore.BalanceSnapshot{
		Provider:   providerSnapshot.Name,
		Asset:      "USDT",
		Total:      "900.75",
		Available:  "640.10",
		SnapshotAt: time.Now().Add(5 * time.Minute).UnixMilli(),
		Metadata: map[string]any{
			"account": "primary",
			"marker":  "latest",
		},
	}
	if err := orderStore.UpsertBalance(ctx, latestBalance); err != nil {
		t.Fatalf("upsert latest balance: %v", err)
	}
	limitedBalances, err := orderStore.ListBalances(ctx, orderstore.BalanceQuery{
		Provider: providerSnapshot.Name,
		Limit:    1,
	})
	if err != nil {
		t.Fatalf("list balances limit: %v", err)
	}
	if len(limitedBalances) != 1 {
		t.Fatalf("expected 1 limited balance, got %d", len(limitedBalances))
	}
	if !numericEqual(limitedBalances[0].BalanceSnapshot.Total, latestBalance.Total) {
		t.Fatalf("expected limited balance total %s, got %s", latestBalance.Total, limitedBalances[0].BalanceSnapshot.Total)
	}

	loadedProviders, err := resources.LoadProviders(ctx)
	if err != nil {
		t.Fatalf("load providers: %v", err)
	}
	if len(loadedProviders) != 1 {
		t.Fatalf("expected 1 provider, got %d", len(loadedProviders))
	}
	if loadedProviders[0].Name != providerSnapshot.Name {
		t.Fatalf("unexpected provider name %s", loadedProviders[0].Name)
	}

	loadedRoutes, err := resources.LoadRoutes(ctx, providerSnapshot.Name)
	if err != nil {
		t.Fatalf("load routes: %v", err)
	}
	if len(loadedRoutes) != len(routes) {
		t.Fatalf("expected %d routes, got %d", len(routes), len(loadedRoutes))
	}
	if loadedRoutes[0].Type != schema.NormalizeRouteType(routes[0].Type) {
		t.Fatalf("unexpected route type %s", loadedRoutes[0].Type)
	}

	payload, err := json.Marshal(map[string]any{
		"orderId": orderID,
		"state":   "FILLED",
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	eventIDs, err := outboxStore.Enqueue(ctx, outboxstore.Event{
		AggregateType: "order",
		AggregateID:   orderID,
		EventType:     "OrderFilled",
		Payload:       payload,
		Headers: map[string]any{
			"source": "integration-test",
		},
		AvailableAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("enqueue event: %v", err)
	}
	if len(eventIDs) != 1 || eventIDs[0] == 0 {
		t.Fatalf("expected event id to be set")
	}

	pending := waitForPending(t, ctx, outboxStore, 10, 1)
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending event, got %d", len(pending))
	}

	if err := outboxStore.MarkDelivered(ctx, eventIDs[0]); err != nil {
		t.Fatalf("mark delivered: %v", err)
	}

	pendingAfterDelivery, err := outboxStore.ClaimPending(ctx, 10, time.Minute)
	if err != nil {
		t.Fatalf("claim pending after delivery: %v", err)
	}
	if len(pendingAfterDelivery) != 0 {
		t.Fatalf("expected 0 pending events after delivery, got %d", len(pendingAfterDelivery))
	}

	if err := outboxStore.Delete(ctx, eventIDs[0]); err != nil {
		t.Fatalf("delete event: %v", err)
	}
}

func ptr(value string) *string {
	return &value
}

func numericEqual(a, b string) bool {
	da, err := decimal.NewFromString(strings.TrimSpace(a))
	if err != nil {
		return false
	}
	db, err := decimal.NewFromString(strings.TrimSpace(b))
	if err != nil {
		return false
	}
	return da.Equal(db)
}

func waitForPending(t *testing.T, ctx context.Context, store outboxstore.Store, limit int, expected int) []outboxstore.EventRecord {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		rows, err := store.ClaimPending(ctx, limit, time.Minute)
		if err != nil {
			t.Fatalf("claim pending: %v", err)
		}
		if len(rows) >= expected {
			return rows
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected %d pending events, got %d", expected, len(rows))
		}
		time.Sleep(50 * time.Millisecond)
	}
}
