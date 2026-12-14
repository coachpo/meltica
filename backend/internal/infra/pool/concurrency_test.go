package pool

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coachpo/meltica/internal/domain/schema"
)

func newEventPool(tb testing.TB, capacity, queue int) *PoolManager {
	tb.Helper()
	pm := NewPoolManager()
	if err := pm.RegisterPool("Event", capacity, queue, func() any { return new(schema.Event) }); err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if err := pm.Shutdown(context.Background()); err != nil {
			tb.Error(err)
		}
	})
	return pm
}

func TestTryBorrowReturnsImmediatelyAtCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pm := newEventPool(t, 1, 1)
		obj, err := pm.BorrowEventInst(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			got, ok, err := pm.TryBorrowEventInst()
			if ok {
				pm.ReturnEventInst(got)
			}
			if ok || err != nil || got != nil {
				t.Errorf("occupied pool: got %p, %t, %v", got, ok, err)
			}
		}()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Error("TryBorrowEventInst blocked behind a borrower")
		}
		pm.ReturnEventInst(obj)
		<-done
	})
}

func TestBatchCancellationDoesNotHoldPartialCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pm := newEventPool(t, 2, 1)
		obj, err := pm.BorrowEventInst(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := pm.BorrowEventInsts(ctx, 2)
			done <- err
		}()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled batch: %v", err)
		}
		pm.ReturnEventInst(obj)
		batch, ok, err := pm.TryBorrowEventInsts(2)
		if !ok || err != nil || len(batch) != 2 {
			t.Fatalf("lost capacity: %v %v %v", batch, ok, err)
		}
		pm.ReturnEventInsts(batch)
	})
}

func TestWaitingBorrowersAndReturnDuringShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pm := newEventPool(t, 1, 1)
		obj, err := pm.BorrowEventInst(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		borrow := func() <-chan error {
			result := make(chan error, 1)
			go func() { _, err := pm.BorrowEventInst(t.Context()); result <- err }()
			synctest.Wait()
			return result
		}
		first, second := borrow(), borrow()
		if err := <-first; err == nil || !strings.Contains(err.Error(), "queue full") {
			t.Fatalf("oldest waiter: %v", err)
		}
		done := make(chan error, 1)
		go func() { done <- pm.Shutdown(t.Context()) }()
		synctest.Wait()
		if err := <-second; !errors.Is(err, ErrPoolManagerClosed) {
			t.Errorf("pending borrower: %v", err)
		}
		select {
		case <-done:
			t.Fatal("shutdown finished while object was borrowed")
		default:
		}
		if ok, err := pm.TryPut("Event", obj); err != nil || !ok {
			t.Fatalf("late return: %v", err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if ok, err := pm.TryPut("Event", obj); ok || err == nil {
			t.Fatal("double return accepted")
		}
	})
}

func TestShutdownTimeoutStillAllowsReturn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pm := newEventPool(t, 2, 1)
		evt, err := pm.BorrowEventInst(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := pm.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("shutdown timeout: %v", err)
		}
		pm.ReturnEventInst(evt)
		if err := pm.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestBufferedTradesDoNotChangeTheOrdinaryLimit(t *testing.T) {
	pm := newEventPool(t, 2, 2)
	ctx := t.Context()
	events, err := pm.BorrowEventInsts(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range events {
		e.Type = schema.EventTypeExecReport
		if err := pm.BufferTrade(e); err == nil {
			t.Fatal("account receipt charged to a trade subscription")
		}
		e.SeqProvider = uint64(i + 1)
		e.Type = schema.EventTypeTrade
		if err := pm.BufferTrade(e); err != nil {
			t.Fatal(err)
		}
		if err := pm.BufferTrade(e); err == nil {
			t.Fatal("same lease buffered twice")
		}
	}
	batch, ok, err := pm.TryBorrowEventInsts(2)
	if err != nil || !ok || len(batch) != 2 {
		t.Fatal(ok, err)
	}
	if batch[0] == batch[1] || batch[0].SeqProvider != 0 || batch[1].SeqProvider != 0 {
		t.Fatal("queued data reused by active borrower")
	}
	if extra, ok, err := pm.TryBorrowEventInst(); err != nil || ok || extra != nil {
		t.Fatal("ordinary capacity expanded")
	}
	pm.ReturnEventInsts(batch)
	if events[0].SeqProvider != 1 || events[1].SeqProvider != 2 {
		t.Fatal("queued event was reset too early")
	}
	pm.ReturnEventInsts(events)
	if ok, err := pm.TryPut("Event", events[0]); ok || err == nil {
		t.Fatal("duplicate return accepted")
	}
	if extra, ok, err := pm.TryBorrowEventInsts(3); err != nil || ok || len(extra) != 0 {
		t.Fatal("overflow became permanent capacity")
	}
}

func TestQueuedTradeWakesWaiterAndDelaysShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pm := newEventPool(t, 1, 1)
		e, err := pm.BorrowEventInst(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		e.Type = schema.EventTypeTrade
		pending := make(chan *schema.Event, 1)
		go func() {
			next, err := pm.BorrowEventInst(t.Context())
			if err != nil {
				t.Error(err)
			}
			pending <- next
		}()
		synctest.Wait()
		if err := pm.BufferTrade(e); err != nil {
			t.Fatal(err)
		}
		next := <-pending
		if next == nil || next == e {
			t.Fatal("waiter did not receive an independent trade slot")
		}
		pm.ReturnEventInst(next)
		p, err := pm.lookup("Event")
		if err != nil || p.getAvailable() != 1 {
			t.Fatal("no free ordinary slot", err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := pm.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "1 unreturned") {
			t.Fatalf("missing active subscription lease: %v", err)
		}
		pm.ReturnEventInst(e)
		if err := pm.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

func BenchmarkEventLease(b *testing.B) {
	pm := newEventPool(b, 256, 256)
	ctx := b.Context()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		evt, err := pm.BorrowEventInst(ctx)
		if err != nil {
			b.Fatal(err)
		}
		pm.ReturnEventInst(evt)
	}
}
