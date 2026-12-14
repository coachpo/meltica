package shared

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/pool"
)

func TestClosePublisherPreservesAcceptedAndReclaimsBlockedEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pools := pool.NewPoolManager()
		if err := pools.RegisterPool("Event", 4, 1, func() any { return new(schema.Event) }); err != nil {
			t.Fatal(err)
		}
		events := make(chan *schema.Event, 1)
		errs := make(chan error, 1)
		pub := NewPublisher("local", events, errs, pools, time.Now)
		pub.PublishTicker(t.Context(), "BTC-USDT", schema.TickerPayload{LastPrice: "100"})
		var wg sync.WaitGroup
		wg.Go(func() { pub.PublishTrade(t.Context(), "BTC-USDT", schema.TradePayload{Price: "101"}) })
		synctest.Wait()
		pub.Close()
		wg.Wait()
		pub.ReportError(errors.New("late error"))
		pub.PublishExtension(t.Context(), "hello", map[string]any{"type": "heartbeat"})
		evt, ok := <-events
		if !ok || evt.Type != schema.EventTypeTicker {
			t.Fatal("accepted event lost")
		}
		pools.ReturnEventInst(evt)
		if _, ok := <-events; ok {
			t.Fatal("event sent after close")
		}
		if _, ok := <-errs; ok {
			t.Fatal("error channel open")
		}
		if err := pools.Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestEventIdentityKeepsSymbolBoundaries(t *testing.T) {
	pools := pool.NewPoolManager()
	if err := pools.RegisterPool("Event", 2, 1, func() any { return new(schema.Event) }); err != nil {
		t.Fatal(err)
	}
	events := make(chan *schema.Event, 1)
	pub := NewPublisher("local", events, make(chan error, 1), pools, time.Now)
	defer pub.Close()
	var previous string
	for _, symbol := range []string{"A-BC", "AB-C"} {
		pub.PublishTrade(t.Context(), symbol, schema.TradePayload{Price: "1", Timestamp: time.Now()})
		evt := <-events
		if previous == evt.EventID || evt.SeqProvider != 1 {
			t.Errorf("colliding event identity %s for %s", evt.EventID, symbol)
		}
		previous = evt.EventID
		pools.ReturnEventInst(evt)
	}
	if err := pools.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestExecutionAcknowledgementDoesNotWaitBehindMarketData(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pools := pool.NewPoolManager()
		if err := pools.RegisterPool("Event", 1, 1, func() any { return new(schema.Event) }); err != nil {
			t.Fatal(err)
		}
		market, err := pools.BorrowEventInst(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		events := make(chan *schema.Event, 1)
		pub := NewPublisher("local", events, make(chan error, 1), pools, time.Now)
		defer pub.Close()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		pub.PublishExecReport(ctx, "BTC-USDT", schema.ExecReportPayload{ClientOrderID: "ack-1"})
		if ctx.Err() != nil {
			t.Fatal("synchronous acknowledgement waited for its triggering callback")
		}
		pools.ReturnEventInst(market)
		ack := <-events
		if ack.Payload.(schema.ExecReportPayload).ClientOrderID != "ack-1" {
			t.Fatal("lost order acknowledgement")
		}
		shutdown, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		if err := pools.Shutdown(shutdown); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("shutdown forgot outstanding acknowledgement: %v", err)
		}
		pools.ReturnEventInst(ack)
		if err := pools.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}
