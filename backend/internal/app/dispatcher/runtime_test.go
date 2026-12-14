package dispatcher

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/pool"
	"github.com/coachpo/meltica/internal/infra/telemetry"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestDedupeExpiresAtWindowBoundary(t *testing.T) {
	r := NewRuntime(nil, nil, nil)
	now := time.Now()
	r.clock = func() time.Time { return now }
	if !r.markSeen("a") || r.markSeen("a") || !r.markSeen("") || !r.markSeen("") {
		t.Fatal("initial deduplication")
	}
	now = now.Add(4 * time.Minute)
	if !r.markSeen("b") {
		t.Fatal("unrelated event dropped")
	}
	now = now.Add(time.Minute)
	if !r.markSeen("a") || r.markSeen("b") {
		t.Fatal("expired the wrong event")
	}
}

func TestCancellationReclaimsQueuedEvents(t *testing.T) {
	pm := pool.NewPoolManager()
	if err := pm.RegisterPool("Event", 4, 1, func() any { return new(schema.Event) }); err != nil {
		t.Fatal(err)
	}
	ch := make(chan *schema.Event, 4)
	for i := range cap(ch) {
		evt, err := pm.BorrowEventInst(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		evt.Type = schema.EventTypeTicker
		if i == 1 {
			evt.Type = schema.EventTypeExecReport
		}
		if i == 2 {
			evt.Type = schema.EventTypeBalanceUpdate
		}
		ch <- evt
	}
	close(ch)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	bus := eventbus.NewMemoryBus(eventbus.MemoryConfig{Pools: pm})
	defer bus.Close()
	recording := &drainBus{Bus: bus}
	for err := range NewRuntime(recording, nil, pm).Start(ctx, ch) {
		t.Error(err)
	}
	if len(recording.sent) != 2 || recording.sent[0] != schema.EventTypeExecReport || recording.sent[1] != schema.EventTypeBalanceUpdate {
		t.Fatalf("queued account events lost at shutdown: %v", recording.sent)
	}
	shutdown, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	if err := pm.Shutdown(shutdown); err != nil {
		t.Fatal(err)
	}
}

type drainBus struct {
	eventbus.Bus
	sent []schema.EventType
}

func (bus *drainBus) Publish(ctx context.Context, evt *schema.Event) error {
	bus.sent = append(bus.sent, evt.Type)
	return bus.Bus.Publish(ctx, evt)
}

func BenchmarkDedupeFullWindow(b *testing.B) {
	for range b.N {
		b.StopTimer()
		r := NewRuntime(nil, nil, nil)
		for i := range 8192 {
			r.markSeen(strconv.Itoa(i))
		}
		b.StartTimer()
		for i := range 256 {
			r.markSeen(strconv.Itoa(8192 + i))
		}
	}
}

type retryHandoffBus struct {
	eventbus.Bus
	attempts int
}

func (bus *retryHandoffBus) Publish(_ context.Context, evt *schema.Event) error {
	bus.attempts++
	*evt = schema.Event{}
	if bus.attempts == 1 {
		return errors.New("not persisted")
	}
	return nil
}

func TestRejectedAccountHandoffCanRetrySameEventID(t *testing.T) {
	for _, drain := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		if drain {
			cancel()
		}
		ch := make(chan *schema.Event, 3)
		for range cap(ch) {
			ch <- &schema.Event{EventID: "x", Type: schema.EventTypeExecReport}
		}
		close(ch)
		bus := &retryHandoffBus{}
		failures := 0
		for range NewRuntime(bus, nil, nil).Start(ctx, ch) {
			failures++
		}
		cancel()
		if bus.attempts != 2 || failures != 1 {
			t.Errorf("draining=%v: %d attempts, %d failures", drain, bus.attempts, failures)
		}
	}
}

type lostBus struct{ eventbus.Bus }

func (*lostBus) Publish(context.Context, *schema.Event) error { return eventbus.ErrNoHandoff }
func TestAccountHandoffFailureIsIndependentOfErrorChannelCapacity(t *testing.T) {
	r := NewRuntime(&lostBus{}, nil, nil)
	count := 0
	r.OnAccountLoss(func() { count++ })
	ch := make(chan *schema.Event, 8)
	for n := range cap(ch) {
		ch <- &schema.Event{EventID: strconv.Itoa(n), Type: schema.EventTypeExecReport}
	}
	close(ch)
	errs := make(chan error, 1)
	r.run(t.Context(), ch, errs)
	if count != cap(ch) || len(errs) != 1 {
		t.Fatalf("dropped safety notice: %d", count)
	}
	synctest.Test(t, func(t *testing.T) {
		full := make(chan error, 1)
		full <- eventbus.ErrNoHandoff
		r.drain(make(chan *schema.Event), nil, full)
		if count != cap(ch)+1 || len(full) != cap(full) {
			t.Fatal("drain timeout lost")
		}
	})
}

type partialPublishBus struct {
	stage error
	eventbus.Bus
	attempts int
}

func (b *partialPublishBus) Publish(_ context.Context, event *schema.Event) error {
	b.attempts++
	*event = schema.Event{}
	return errors.Join(b.stage, context.DeadlineExceeded)
}

func TestDurableEventsAreNotRetriedLiveOrCountedAsDropped(t *testing.T) {
	for name, stage := range map[string]error{"mark_delivered": eventbus.ErrDeliveryMarker, "projection": eventbus.ErrProjection, "fanout": eventbus.ErrFanout} {
		t.Run(name, func(t *testing.T) { checkDeliveryStage(t, name, stage) })
	}
}

func checkDeliveryStage(t *testing.T, name string, stage error) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() {
		if err := mp.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	bus := &partialPublishBus{stage: stage}
	r := NewRuntime(bus, nil, nil)
	r.publishErrorsCounter, _ = mp.Meter("dispatcher").Int64Counter("dispatcher.publish.errors")
	r.OnAccountLoss(func() { t.Error("event was delivered") })
	events := make(chan *schema.Event, 2)
	for range 2 {
		events <- &schema.Event{EventID: "same", Provider: "sample", Type: schema.EventTypeExecReport}
	}
	close(events)
	count := 0
	for err := range r.Start(t.Context(), events) {
		count++
		if !errors.Is(err, stage) {
			t.Error(err)
		}
	}
	if bus.attempts != 1 || count != 1 {
		t.Fatalf("got %d publications and %d errors", bus.attempts, count)
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	points := data.ScopeMetrics[0].Metrics[0].Data.(metricdata.Sum[int64]).DataPoints
	if len(points) != 1 || points[0].Value != 1 {
		t.Fatal(points)
	}
	for label, expected := range map[string]string{"environment": telemetry.Environment(), "provider": "sample", "stage": name, "event_type": "ExecReport"} {
		v, _ := points[0].Attributes.Value(attribute.Key(label))
		if v.AsString() != expected {
			t.Fatal(label, v)
		}
	}
}
