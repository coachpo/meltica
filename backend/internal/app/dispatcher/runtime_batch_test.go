package dispatcher

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/pool"
)

type groupedBus struct {
	eventbus.Bus
	batches [][]string
	singles []string
	output  func([]string) []error
}

func (g *groupedBus) Publish(_ context.Context, e *schema.Event) error {
	g.singles = append(g.singles, e.EventID)
	*e = schema.Event{}
	return nil
}
func (g *groupedBus) PublishTrades(_ context.Context, events []*schema.Event) []error {
	var names []string
	for _, e := range events {
		names = append(names, e.EventID)
		*e = schema.Event{}
	}
	g.batches = append(g.batches, names)
	return g.output(names)
}

func TestQueuedTradesRetryOnlyUnacceptedRows(t *testing.T) {
	now := time.Now()
	g := &groupedBus{}
	g.output = func(names []string) []error {
		result := make([]error, len(names))
		if len(g.batches) == 1 {
			if !slices.Equal(names, []string{"a", "b", "c", "d"}) {
				t.Fatalf("bad first group %v", names)
			}
			result[0] = eventbus.ErrNoHandoff
			result[1] = eventbus.ErrDeliveryMarker
			result[2] = eventbus.ErrFanout
			result[3] = eventbus.ErrProjection
			now = now.Add(time.Minute)
		}
		return result
	}
	r := NewRuntime(g, nil, nil)
	r.clock = func() time.Time { return now }
	ch := make(chan *schema.Event, 10)
	for _, id := range []string{"a", "b", "c", "d", "a", "e", "b", "c", "d", "e"} {
		ch <- &schema.Event{EventID: id, Provider: "feed", Type: schema.EventTypeTrade}
	}
	close(ch)
	errs := make(chan error, 10)
	r.run(t.Context(), ch, errs)
	if len(errs) != 4 || len(g.singles) > 0 || len(g.batches) != 2 || !slices.Equal(g.batches[1], []string{"a", "e"}) {
		t.Fatalf("wrong retry after handoff: errors=%d singles=%v groups=%v", len(errs), g.singles, g.batches)
	}
	now = now.Add(4 * time.Minute)
	if r.markSeen("a") || r.markSeen("e") || !r.markSeen("b") || !r.markSeen("c") || !r.markSeen("d") {
		t.Fatal("failed handoff expired the retry or extended an unrelated ID")
	}
}

type cancelingTrades struct {
	eventbus.Bus
	pools    *pool.PoolManager
	cancel   context.CancelFunc
	accounts []string
}

func (g *cancelingTrades) PublishTrades(_ context.Context, events []*schema.Event) []error {
	g.cancel()
	result := make([]error, len(events))
	for i, e := range events {
		g.pools.ReturnEventInst(e)
		result[i] = eventbus.ErrNoHandoff
	}
	return result
}
func (g *cancelingTrades) Publish(ctx context.Context, e *schema.Event) error {
	defer g.pools.ReturnEventInst(e)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	g.accounts = append(g.accounts, e.EventID)
	return nil
}

func TestQueuedTradeCancellationStillDrainsLookaheadAccount(t *testing.T) {
	pm := pool.NewPoolManager()
	if err := pm.RegisterPool("Event", 5, 1, func() any { return new(schema.Event) }); err != nil {
		t.Fatal(err)
	}
	ch := make(chan *schema.Event, 5)
	for i, typ := range []schema.EventType{schema.EventTypeTrade, schema.EventTypeTrade, schema.EventTypeExecReport, schema.EventTypeTrade, schema.EventTypeBalanceUpdate} {
		e, err := pm.BorrowEventInst(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		e.Type, e.EventID, e.Provider = typ, string("abcde"[i]), "feed"
		ch <- e
	}
	close(ch)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g := &cancelingTrades{pools: pm, cancel: cancel}
	var count int
	for err := range NewRuntime(g, nil, pm).Start(ctx, ch) {
		if !errors.Is(err, eventbus.ErrNoHandoff) {
			t.Fatal(err)
		}
		count++
	}
	if count != 2 || !slices.Equal(g.accounts, []string{"c", "e"}) {
		t.Fatal(count, g.accounts)
	}
	stop, done := context.WithTimeout(t.Context(), time.Second)
	defer done()
	if err := pm.Shutdown(stop); err != nil {
		t.Fatal(err)
	}
}
