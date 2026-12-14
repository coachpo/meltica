package eventbus

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/pool"
)

func TestCloseReturnsUndeliveredEventsAndRejectsNewWork(t *testing.T) {
	bus, pools := setupTestBus(t)
	_, ch, err := bus.Subscribe(t.Context(), schema.EventTypeTrade)
	if err != nil {
		t.Fatal(err)
	}
	publish := func() error {
		evt, err := pools.BorrowEventInst(t.Context())
		if err != nil {
			return err
		}
		evt.Type = schema.EventTypeTrade
		return bus.Publish(t.Context(), evt)
	}
	if err := publish(); err != nil {
		t.Fatal(err)
	}
	bus.Close()
	if evt, err := ch.Next(t.Context()); evt != nil || !errors.Is(err, io.EOF) {
		pools.ReturnEventInst(evt)
		t.Error("closed subscription still owns an event")
	}
	if err := publish(); err == nil {
		t.Error("publish after close succeeded")
	}
	if id, _, err := bus.Subscribe(t.Context(), schema.EventTypeTrade); err == nil {
		bus.Unsubscribe(id)
		t.Error("subscribe after close succeeded")
	}
	if err := pools.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentUnsubscribeAndDelivery(t *testing.T) {
	bus, pools := setupTestBus(t)
	for range 100 {
		ctx, cancel := context.WithCancel(t.Context())
		id, _, err := bus.Subscribe(ctx, schema.EventTypeTrade)
		if err != nil {
			t.Fatal(err)
		}
		evt, err := pools.BorrowEventInst(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		evt.Type = schema.EventTypeTrade
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() { <-start; _ = bus.Publish(t.Context(), evt) })
		wg.Go(func() { <-start; cancel(); bus.Unsubscribe(id) })
		close(start)
		wg.Wait()
	}
	bus.Close()
	if err := pools.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestFanoutExhaustionDoesNotBlockDispatcher(t *testing.T) {
	pm := pool.NewPoolManager()
	if err := pm.RegisterPool("Event", 1, 1, func() any { return new(schema.Event) }); err != nil {
		t.Fatal(err)
	}
	bus := NewMemoryBus(MemoryConfig{Pools: pm})
	for range 2 {
		if _, _, err := bus.Subscribe(t.Context(), schema.EventTypeTrade); err != nil {
			t.Fatal(err)
		}
	}
	evt, err := pm.BorrowEventInst(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	evt.Type = schema.EventTypeTrade
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := bus.Publish(ctx, evt); err == nil || ctx.Err() != nil {
		t.Errorf("fan-out must fail explicitly without waiting on the source event: %v, %v", err, ctx.Err())
	}
	bus.Close()
	if err := pm.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestSingleSubscriberCanUseEntireEventPool(t *testing.T) {
	pm := pool.NewPoolManager()
	if err := pm.RegisterPool("Event", 1, 1, func() any { return new(schema.Event) }); err != nil {
		t.Fatal(err)
	}
	bus := NewMemoryBus(MemoryConfig{Pools: pm})
	_, ch, err := bus.Subscribe(t.Context(), schema.EventTypeTrade)
	if err != nil {
		t.Fatal(err)
	}
	evt, err := pm.BorrowEventInst(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	evt.Type = schema.EventTypeTrade
	evt.EventID = "only-event"
	if err := bus.Publish(t.Context(), evt); err != nil {
		t.Fatal(err)
	}
	delivered, err := ch.Next(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if delivered.EventID != "only-event" {
		t.Fatalf("delivered wrong event: %+v", delivered)
	}
	pm.ReturnEventInst(delivered)
	bus.Close()
	if err := pm.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// A slow subscriber owns the backlog in its queue. It may lose its
// oldest trade but must not prevent a peer or an account report from running.
func TestTradeBacklogIsPerSubscriber(t *testing.T) {
	ctx := t.Context()
	pm := pool.NewPoolManager()
	if err := pm.RegisterPool("Event", 3, 1, func() any { return new(schema.Event) }); err != nil {
		t.Fatal(err)
	}
	bus := NewMemoryBus(MemoryConfig{Pools: pm, BufferSize: 4, FanoutWorkers: 2})
	defer func() {
		bus.Close()
		if err := pm.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	}()
	subscribe := func(kind schema.EventType) *Subscription {
		_, ch, err := bus.Subscribe(ctx, kind)
		if err != nil {
			t.Fatal(err)
		}
		return ch
	}
	fast := subscribe(schema.EventTypeTrade)
	slow := subscribe(schema.EventTypeTrade)
	blocked := subscribe(schema.EventTypeTrade)
	reports := subscribe(schema.EventTypeExecReport)
	publish := func(kind schema.EventType, n uint64) {
		t.Helper()
		e, ok, err := pm.TryBorrowEventInst()
		if err != nil || !ok {
			t.Fatalf("shared pool blocked at %d: %v", n, err)
		}
		e.SeqProvider, e.Type, e.Symbol = n, kind, "X-Y"
		e.Stream, e.Private, e.IngestTS = n+1, n+2, time.UnixMilli(int64(n))
		if err := bus.Publish(ctx, e); err != nil {
			t.Fatalf("event %d: %v", n, err)
		}
	}
	receive := func(ch *Subscription, n uint64) {
		t.Helper()
		if ch.Pending() == 0 {
			t.Fatalf("missing observation %d", n)
		}
		e, err := ch.Next(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer pm.ReturnEventInst(e)
		if e.SeqProvider != n || e.Stream != n+1 || e.Private != n+2 || e.IngestTS.UnixMilli() != int64(n) {
			t.Fatalf("changed event, wanted %d: %v", n, e)
		}
		e.SeqProvider = 0
	}

	for n := uint64(1); n <= 64; n++ {
		publish(schema.EventTypeTrade, n)
		receive(fast, n)
		if n%4 == 0 {
			publish(schema.EventTypeExecReport, n)
			receive(reports, n)
			for i := n - 3; i <= n; i++ {
				receive(slow, i)
			}
		}
	}
	for n := uint64(61); n <= 64; n++ {
		receive(blocked, n)
	}
	if fast.Pending()+slow.Pending()+blocked.Pending()+reports.Pending() != 0 {
		t.Fatal("unexpected duplicate")
	}
	all, ok, err := pm.TryBorrowEventInsts(3)
	if err != nil || !ok {
		t.Fatal("capacity not restored", err)
	}
	defer pm.ReturnEventInsts(all)
	if extra, ok, err := pm.TryBorrowEventInst(); err != nil || ok || extra != nil {
		t.Fatalf("ordinary capacity changed: %v %v", ok, err)
	}
}

// From [A,B], reading one item while C arrives can yield A then [B,C]
// or B then [C]. A then [C] means both the reader and publisher removed
// an item before the publisher noticed the free slot.
func TestFullTradeQueueEvictionIsAtomicWithConsumption(t *testing.T) {
	ctx := t.Context()
	pm := pool.NewPoolManager()
	if err := pm.RegisterPool("Event", 4, 1, func() any { return new(schema.Event) }); err != nil {
		t.Fatal(err)
	}
	b := NewMemoryBus(MemoryConfig{Pools: pm, BufferSize: 2})
	defer func() {
		b.Close()
		if err := pm.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	}()
	_, inbox, err := b.Subscribe(ctx, schema.EventTypeTrade)
	if err != nil {
		t.Fatal(err)
	}
	publish := func(id string) {
		e, err := pm.BorrowEventInst(ctx)
		if err != nil {
			t.Fatal(err)
		}
		e.Type, e.EventID = schema.EventTypeTrade, id
		if err := b.Publish(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		e, err := inbox.Next(ctx)
		if err != nil || e == nil {
			return ""
		}
		id := e.EventID
		pm.ReturnEventInst(e)
		return id
	}
	for range 500 {
		publish("A")
		publish("B")
		ready := make(chan struct{})
		received := make(chan string, 1)
		go func() { <-ready; received <- read() }()
		close(ready)
		publish("C")
		first := <-received
		var left string
		for inbox.Pending() > 0 {
			left += read()
		}
		if !(first == "A" && left == "BC" || first == "B" && left == "C") {
			t.Fatalf("first %q remaining %q", first, left)
		}
	}
}

func TestClosingAWaitingSubscription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, mode := range []string{"cancel", "unsubscribe", "close"} {
			bus, pm := setupTestBus(t)
			ctx, cancel := context.WithCancel(t.Context())
			id, sub, err := bus.Subscribe(ctx, schema.EventTypeTrade)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { _, err := sub.Next(t.Context()); done <- err }()
			synctest.Wait()
			select {
			case err := <-done:
				t.Fatalf("%s: premature wakeup %v", mode, err)
			default:
			}
			switch mode {
			case "cancel":
				cancel()
			case "unsubscribe":
				bus.Unsubscribe(id)
			case "close":
				bus.Close()
			}
			if err := <-done; !errors.Is(err, io.EOF) {
				t.Fatalf("%s: %v", mode, err)
			}
			cancel()
			bus.Close()
			if err := pm.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
	})
}
