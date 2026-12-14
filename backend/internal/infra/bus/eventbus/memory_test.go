package eventbus

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/pool"
)

// setupTestBus creates a bus with properly initialized pool manager for testing
func setupTestBus(t *testing.T) (Bus, *pool.PoolManager) {
	t.Helper()

	poolMgr := pool.NewPoolManager()
	err := poolMgr.RegisterPool("Event", 100, 0, func() any {
		return new(schema.Event)
	})
	if err != nil {
		t.Fatalf("failed to register pool: %v", err)
	}

	bus := NewMemoryBus(MemoryConfig{
		BufferSize:    10,
		FanoutWorkers: 2,
		Pools:         poolMgr,
	})

	return bus, poolMgr
}

func TestNewMemoryBus(t *testing.T) {
	cfg := MemoryConfig{
		BufferSize:    10,
		FanoutWorkers: 2,
	}

	bus := NewMemoryBus(cfg)

	if bus == nil {
		t.Fatal("expected non-nil bus")
	}

	bus.Close()
}

func TestMemoryBusPublishNoSubscribers(t *testing.T) {
	bus := NewMemoryBus(MemoryConfig{BufferSize: 10})
	defer bus.Close()

	ctx := context.Background()
	evt := &schema.Event{
		EventID:  "test-1",
		Provider: "test",
		Type:     schema.EventTypeTrade,
		Symbol:   "BTC-USD",
	}

	// Should not error when no subscribers
	err := bus.Publish(ctx, evt)
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestMemoryBusPublishNilEvent(t *testing.T) {
	bus := NewMemoryBus(MemoryConfig{BufferSize: 10})
	defer bus.Close()

	ctx := context.Background()
	err := bus.Publish(ctx, nil)

	if err != nil {
		t.Errorf("expected no error for nil event, got %v", err)
	}
}

func TestMemoryBusPublishEmptyType(t *testing.T) {
	poolMgr := pool.NewPoolManager()
	if err := poolMgr.RegisterPool("Event", 1, 0, func() any { return new(schema.Event) }); err != nil {
		t.Fatalf("register pool: %v", err)
	}
	bus := NewMemoryBus(MemoryConfig{BufferSize: 10, Pools: poolMgr})
	defer bus.Close()

	ctx := context.Background()
	evt, err := poolMgr.BorrowEventInst(ctx)
	if err != nil {
		t.Fatalf("borrow event: %v", err)
	}
	evt.EventID = "test-1"
	evt.Type = "" // Empty type

	err = bus.Publish(ctx, evt)
	if err == nil {
		t.Error("expected error for empty event type")
	}
	shutdownCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if err := poolMgr.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("expected MemoryBus to reclaim invalid-type source event before shutdown: %v", err)
	}
}

func TestMemoryBusSubscribeAndPublish(t *testing.T) {
	bus, poolMgr := setupTestBus(t)
	defer bus.Close()
	defer poolMgr.Shutdown(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Subscribe
	subID, inbox, err := bus.Subscribe(ctx, schema.EventTypeTrade)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer bus.Unsubscribe(subID)

	// Publish - borrow event from pool
	testEvent, err := poolMgr.BorrowEventInst(ctx)
	if err != nil {
		t.Fatalf("BorrowEventInst() error = %v", err)
	}
	expectedEventID := "test-1"
	testEvent.EventID = expectedEventID
	testEvent.Provider = "binance"
	testEvent.Type = schema.EventTypeTrade
	testEvent.Symbol = "BTC-USD"

	err = bus.Publish(ctx, testEvent)
	if err != nil {
		t.Fatalf("Publish() error = %v", err)
	}

	wait, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	received, err := inbox.Next(wait)
	if err != nil || received == nil {
		t.Fatalf("missing event: %v", err)
	}
	if received.EventID != expectedEventID {
		t.Errorf("expected EventID %s, got %s", expectedEventID, received.EventID)
	}
	poolMgr.ReturnEventInst(received)
}

func TestMemoryBusSubscribeEmptyType(t *testing.T) {
	bus := NewMemoryBus(MemoryConfig{BufferSize: 10})
	defer bus.Close()

	ctx := context.Background()
	_, _, err := bus.Subscribe(ctx, "")

	if err == nil {
		t.Error("expected error for empty event type")
	}
}

func TestMemoryBusUnsubscribe(t *testing.T) {
	bus := NewMemoryBus(MemoryConfig{BufferSize: 10})
	defer bus.Close()

	ctx := context.Background()
	subID, inbox, err := bus.Subscribe(ctx, schema.EventTypeTrade)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}

	bus.Unsubscribe(subID)

	wait, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if e, err := inbox.Next(wait); !errors.Is(err, io.EOF) || e != nil {
		t.Fatalf("expected closed subscription, got %v, %v", e, err)
	}
}

func TestMemoryBusClose(t *testing.T) {
	bus := NewMemoryBus(MemoryConfig{BufferSize: 10})

	ctx := context.Background()
	_, inbox, err := bus.Subscribe(ctx, schema.EventTypeTrade)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}

	bus.Close()

	wait, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if e, err := inbox.Next(wait); !errors.Is(err, io.EOF) || e != nil {
		t.Fatalf("expected closed subscription after bus close: %v, %v", e, err)
	}
}

func TestMemoryBusBackpressureDropsOldestEvent(t *testing.T) {
	// MemoryBus subscriber delivery is intentionally best-effort: under
	// backpressure it drops the oldest buffered event and keeps the newest one.
	poolMgr := pool.NewPoolManager()
	if err := poolMgr.RegisterPool("Event", 10, 0, func() any {
		return new(schema.Event)
	}); err != nil {
		t.Fatalf("failed to register pool: %v", err)
	}

	bus := NewMemoryBus(MemoryConfig{
		BufferSize:    1,
		FanoutWorkers: 1,
		Pools:         poolMgr,
	})
	defer bus.Close()
	defer func() {
		if err := poolMgr.Shutdown(context.Background()); err != nil {
			t.Fatalf("pool shutdown: %v", err)
		}
	}()

	ctx := context.Background()
	subID, inbox, err := bus.Subscribe(ctx, schema.EventTypeTrade)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer bus.Unsubscribe(subID)

	for _, eventID := range []string{"oldest", "middle", "newest"} {
		evt, err := poolMgr.BorrowEventInst(ctx)
		if err != nil {
			t.Fatalf("BorrowEventInst() error = %v", err)
		}
		evt.EventID = eventID
		evt.Provider = "test"
		evt.Type = schema.EventTypeTrade
		evt.Symbol = "BTC-USD"

		if err := bus.Publish(ctx, evt); err != nil {
			t.Fatalf("Publish(%s) error = %v", eventID, err)
		}
	}

	wait, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	received, err := inbox.Next(wait)
	if err != nil {
		t.Fatalf("missing backpressure survivor: %v", err)
	}
	if received.EventID != "newest" {
		t.Fatalf("expected newest event to survive backpressure, got %s", received.EventID)
	}
	poolMgr.ReturnEventInst(received)
	if inbox.Pending() != 0 {
		t.Fatal("expected drop-oldest policy to leave only the newest event buffered")
	}
	idle, end := context.WithTimeout(ctx, time.Millisecond)
	defer end()
	if extra, err := inbox.Next(idle); extra != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected open, empty subscription: %v %v", extra, err)
	}
}

func TestMemoryBusMultipleSubscribers(t *testing.T) {
	bus, poolMgr := setupTestBus(t)
	defer bus.Close()
	defer poolMgr.Shutdown(context.Background())

	ctx := context.Background()

	// Subscribe twice
	sub1, ch1, err1 := bus.Subscribe(ctx, schema.EventTypeTrade)
	if err1 != nil {
		t.Fatalf("Subscribe 1 error = %v", err1)
	}
	defer bus.Unsubscribe(sub1)

	sub2, ch2, err2 := bus.Subscribe(ctx, schema.EventTypeTrade)
	if err2 != nil {
		t.Fatalf("Subscribe 2 error = %v", err2)
	}
	defer bus.Unsubscribe(sub2)

	// Publish - borrow event from pool
	testEvent, err := poolMgr.BorrowEventInst(ctx)
	if err != nil {
		t.Fatalf("BorrowEventInst() error = %v", err)
	}
	expectedEventID := "test-multi"
	testEvent.EventID = expectedEventID
	testEvent.Provider = "binance"
	testEvent.Type = schema.EventTypeTrade
	testEvent.Symbol = "ETH-USD"

	err = bus.Publish(ctx, testEvent)
	if err != nil {
		t.Fatalf("Publish() error = %v", err)
	}

	wait, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	for i, sub := range []*Subscription{ch1, ch2} {
		evt, err := sub.Next(wait)
		if err != nil || evt == nil {
			t.Fatalf("subscriber %d did not receive event: %v", i, err)
		}
		if evt.EventID != expectedEventID {
			t.Errorf("subscriber %d received %q", i, evt.EventID)
		}
		poolMgr.ReturnEventInst(evt)
	}
}

func TestMemoryConfigNormalize(t *testing.T) {
	cfg := MemoryConfig{
		BufferSize:    0, // Should be normalized
		FanoutWorkers: 0, // Should be normalized
	}

	normalized := cfg.normalize()

	if normalized.BufferSize <= 0 {
		t.Error("expected positive buffer size after normalization")
	}
	if normalized.FanoutWorkers <= 0 {
		t.Error("expected positive fanout workers after normalization")
	}
}

func TestMemoryBusPublishExtensionPayloadWithinCap(t *testing.T) {
	poolMgr := pool.NewPoolManager()
	if err := poolMgr.RegisterPool("Event", 10, 0, func() any { return new(schema.Event) }); err != nil {
		t.Fatalf("register pool: %v", err)
	}
	bus := NewMemoryBus(MemoryConfig{
		BufferSize:               4,
		FanoutWorkers:            1,
		ExtensionPayloadCapBytes: 64,
		Pools:                    poolMgr,
	})
	defer bus.Close()
	ctx := context.Background()
	evt, err := poolMgr.BorrowEventInst(ctx)
	if err != nil {
		t.Fatalf("borrow event: %v", err)
	}
	evt.EventID = "ext-ok"
	evt.Provider = "test"
	evt.Symbol = "BTC-USD"
	evt.Type = schema.ExtensionEventType
	evt.Payload = map[string]any{"data": strings.Repeat("a", 32)}

	if err := bus.Publish(ctx, evt); err != nil {
		t.Fatalf("publish under cap: %v", err)
	}
	if err := poolMgr.Shutdown(ctx); err != nil {
		t.Fatalf("pool shutdown: %v", err)
	}
}

func TestMemoryBusPublishExtensionPayloadOverCap(t *testing.T) {
	poolMgr := pool.NewPoolManager()
	if err := poolMgr.RegisterPool("Event", 1, 0, func() any { return new(schema.Event) }); err != nil {
		t.Fatalf("register pool: %v", err)
	}
	bus := NewMemoryBus(MemoryConfig{
		BufferSize:               4,
		FanoutWorkers:            1,
		ExtensionPayloadCapBytes: 16,
		Pools:                    poolMgr,
	})
	defer bus.Close()
	ctx := context.Background()
	evt, err := poolMgr.BorrowEventInst(ctx)
	if err != nil {
		t.Fatalf("borrow event: %v", err)
	}
	evt.EventID = "ext-too-big"
	evt.Provider = "test"
	evt.Symbol = "ETH-USD"
	evt.Type = schema.ExtensionEventType
	evt.Payload = map[string]any{"payload": strings.Repeat("x", 64)}

	if err := bus.Publish(ctx, evt); err == nil {
		t.Fatal("expected error for payload exceeding cap")
	}
	reclaimed, ok, err := poolMgr.TryBorrowEventInst()
	if err != nil {
		t.Fatalf("try borrow event: %v", err)
	}
	if !ok || reclaimed == nil {
		t.Fatalf("expected MemoryBus to reclaim source event on publish failure, ok=%t reclaimed=%v", ok, reclaimed)
	}
	poolMgr.ReturnEventInst(reclaimed)
	if err := poolMgr.Shutdown(ctx); err != nil {
		t.Fatalf("pool shutdown: %v", err)
	}
}
