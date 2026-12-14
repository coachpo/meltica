package eventbus

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/coachpo/meltica/internal/domain/outboxstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/pool"
)

func tradeBurst(keys ...string) []*schema.Event {
	var events []*schema.Event
	for _, id := range keys {
		events = append(events, &schema.Event{EventID: id, Provider: "stream", Symbol: "BTC-USDT", Type: schema.EventTypeTrade, Payload: schema.TradePayload{TradeID: id, Price: "100"}})
	}
	return events
}

func TestTradeGroupObservesOnlyDurableOrderedEvents(t *testing.T) {
	inner := &stubBus{publishErrByEventID: map[string]error{"c": errors.New("subscriber stopped")}}
	store := new(fakeOutboxStore)
	var projected []string
	bus := NewDurableBus(inner, store, WithReplayDisabled(), WithProjection(func(_ context.Context, e *schema.Event) error {
		if len(store.enqueued) != 4 || len(store.delivered) != 0 {
			t.Errorf("projected outside the durable group: enqueued=%d marked=%d", len(store.enqueued), len(store.delivered))
		}
		projected = append(projected, e.EventID)
		if e.EventID == "b" {
			return outboxstore.ErrQuarantine
		}
		return nil
	}))
	defer bus.Close()
	names := []string{"a", "b", "c", "d"}
	results := bus.(TradePublisher).PublishTrades(t.Context(), tradeBurst(names...))
	if len(results) != 4 || results[0] != nil || !errors.Is(results[1], ErrProjection) || !errors.Is(results[2], ErrFanout) || results[3] != nil {
		t.Fatal(results)
	}
	if !slices.Equal(names, projected) || len(inner.published) != 2 || inner.published[0].EventID != "a" || inner.published[1].EventID != "d" {
		t.Fatal(projected, inner.published)
	}
	requireInt64s(t, "delivered", store.delivered, []int64{1, 4})
	requireInt64s(t, "quarantined", store.quarantined, []int64{2})
	requireInt64s(t, "failed", store.failed, []int64{3})
}

func TestTradeGroupCancellationDoesNotProjectItsTail(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pm := pool.NewPoolManager()
	if err := pm.RegisterPool("Event", 3, 1, func() any { return new(schema.Event) }); err != nil {
		t.Fatal(err)
	}
	var events []*schema.Event
	for _, src := range tradeBurst("a", "b", "c") {
		item, err := pm.BorrowEventInst(ctx)
		if err != nil {
			t.Fatal(err)
		}
		schema.CopyEvent(item, src)
		events = append(events, item)
	}
	store := new(fakeOutboxStore)
	var projected []string
	inner := NewMemoryBus(MemoryConfig{Pools: pm})
	bus := NewDurableBus(inner, store, WithReplayDisabled(), WithProjection(func(_ context.Context, e *schema.Event) error {
		projected = append(projected, e.EventID)
		cancel()
		return nil
	}))
	results := bus.(TradePublisher).PublishTrades(ctx, events)
	bus.Close()
	if !slices.Equal(projected, []string{"a"}) || len(store.delivered) != 0 || len(store.enqueued) != 3 || len(results) != 3 {
		t.Fatal(projected, store.delivered, len(store.enqueued), results)
	}
	for _, err := range results {
		if err == nil || errors.Is(err, ErrNoHandoff) || !errors.Is(err, context.Canceled) {
			t.Fatalf("lost committed row on cancellation: %v", err)
		}
	}
	if err := pm.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestTradeGroupMarkerFailureKeepsTheOriginalDelivery(t *testing.T) {
	store := new(lostMarker)
	inner := &stubBus{}
	bus := NewDurableBus(inner, store, WithReplayDisabled())
	defer bus.Close()
	results := bus.(TradePublisher).PublishTrades(t.Context(), tradeBurst("a", "b"))
	if len(results) != 2 || len(inner.published) != 2 || len(store.failed) > 0 {
		t.Fatal(results, len(inner.published))
	}
	for _, err := range results {
		if !errors.Is(err, ErrDeliveryMarker) || errors.Is(err, ErrNoHandoff) {
			t.Fatal(err)
		}
	}
}

type groupReceiptLost struct {
	fakeOutboxStore
	calls int
}

func (s *groupReceiptLost) Enqueue(ctx context.Context, input ...outboxstore.Event) ([]int64, error) {
	s.calls++
	if _, err := s.fakeOutboxStore.Enqueue(ctx, input...); err != nil {
		return nil, err
	}
	return nil, context.DeadlineExceeded
}

func TestTradeGroupLostInsertResultDoesNotRepublish(t *testing.T) {
	store := new(groupReceiptLost)
	inner := &stubBus{}
	var observed []string
	bus := NewDurableBus(inner, store, WithReplayDisabled(), WithProjection(func(_ context.Context, e *schema.Event) error {
		if !e.Replayed {
			t.Fatal("unconfirmed trade projected as live")
		}
		observed = append(observed, e.EventID)
		return nil
	})).(*DurableBus)
	defer bus.Close()
	results := bus.PublishTrades(t.Context(), tradeBurst("a", "b"))
	if len(results) != 2 || store.calls != 1 || len(store.pending) != 2 || len(inner.published)+len(observed)+len(store.delivered) != 0 {
		t.Fatal(results, store.calls, observed)
	}
	for _, err := range results {
		if !errors.Is(err, ErrNoHandoff) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	}
	bus.replayPendingEvents()
	bus.replayPendingEvents()
	if store.calls != 1 || len(inner.published) != 2 || !slices.Equal(observed, []string{"a", "b"}) {
		t.Fatal(store.calls, observed)
	}
	requireInt64s(t, "recovered", store.delivered, []int64{1, 2})
}

type rejectedGroup struct{ fakeOutboxStore }

func (s *rejectedGroup) Enqueue(ctx context.Context, events ...outboxstore.Event) ([]int64, error) {
	for _, e := range events {
		if e.AggregateID == "bad" {
			return nil, outboxstore.ErrInvalidBatch
		}
	}
	return s.fakeOutboxStore.Enqueue(ctx, events...)
}
func TestTradeGroupIsolatesConfirmedInputRejection(t *testing.T) {
	store := new(rejectedGroup)
	inner := &stubBus{}
	bus := NewDurableBus(inner, store, WithReplayDisabled())
	defer bus.Close()
	results := bus.(TradePublisher).PublishTrades(t.Context(), tradeBurst("first", "bad", "last"))
	if len(results) != 3 || results[0] != nil || !errors.Is(results[1], ErrNoHandoff) || results[2] != nil {
		t.Fatal(results)
	}
	if len(inner.published) != 2 || inner.published[0].EventID != "first" || inner.published[1].EventID != "last" {
		t.Fatal(inner.published)
	}
	requireInt64s(t, "isolated", store.delivered, []int64{1, 2})
}

type unavailableOnce struct {
	fakeOutboxStore
	attempts int
}

func (s *unavailableOnce) Enqueue(ctx context.Context, events ...outboxstore.Event) ([]int64, error) {
	s.attempts++
	if s.attempts == 1 {
		return nil, outboxstore.ErrNotSent
	}
	return s.fakeOutboxStore.Enqueue(ctx, events...)
}

func TestTradeGroupDoesNotExtendALostConnectionToTheUnsentTail(t *testing.T) {
	store := new(unavailableOnce)
	inner := &stubBus{}
	bus := NewDurableBus(inner, store, WithReplayDisabled())
	defer bus.Close()
	results := bus.(TradePublisher).PublishTrades(t.Context(), tradeBurst("first", "second", "third"))
	if len(results) != 3 || !errors.Is(results[0], ErrNoHandoff) || results[1] != nil || results[2] != nil {
		t.Fatal(results)
	}
	if store.attempts != 3 || len(inner.published) != 2 || inner.published[0].EventID != "second" || inner.published[1].EventID != "third" {
		t.Fatal(store.attempts, inner.published)
	}
}
