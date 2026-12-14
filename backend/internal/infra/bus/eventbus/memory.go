package eventbus

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	concpool "github.com/sourcegraph/conc/pool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/coachpo/meltica/internal/domain/errs"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/pool"
	"github.com/coachpo/meltica/internal/infra/telemetry"
)

// MemoryBus is an in-memory implementation of the data bus.
type MemoryBus struct {
	cfg MemoryConfig

	ctx    context.Context
	cancel context.CancelFunc
	pools  *pool.PoolManager

	mu           sync.RWMutex
	subscribers  map[schema.EventType]map[SubscriptionID]*Subscription
	shutdownOnce sync.Once
	nextID       uint64
	workers      int

	eventsPublishedCounter metric.Int64Counter
	subscriberGauge        metric.Int64UpDownCounter
	deliveryErrorCounter   metric.Int64Counter
	fanoutHistogram        metric.Int64Histogram
	publishDuration        metric.Float64Histogram
	deliveryBlockedCounter metric.Int64Counter
}

// NewMemoryBus constructs a memory-backed data bus.
func NewMemoryBus(cfg MemoryConfig) *MemoryBus {
	cfg = cfg.normalize()
	ctx, cancel := context.WithCancel(context.Background())
	bus := new(MemoryBus)
	bus.cfg = cfg
	bus.ctx = ctx
	bus.cancel = cancel
	bus.pools = cfg.Pools
	bus.subscribers = make(map[schema.EventType]map[SubscriptionID]*Subscription)
	bus.workers = cfg.FanoutWorkers

	meter := otel.Meter("eventbus")
	bus.eventsPublishedCounter, _ = meter.Int64Counter("eventbus.events.published",
		metric.WithDescription("Number of events published to the bus"),
		metric.WithUnit("{event}"))
	bus.subscriberGauge, _ = meter.Int64UpDownCounter("eventbus.subscribers",
		metric.WithDescription("Number of active subscribers"),
		metric.WithUnit("{subscriber}"))
	bus.deliveryErrorCounter, _ = meter.Int64Counter("eventbus.delivery.errors",
		metric.WithDescription("Number of event delivery errors"),
		metric.WithUnit("{error}"))
	bus.fanoutHistogram, _ = meter.Int64Histogram("eventbus.fanout.size",
		metric.WithDescription("Number of subscribers per fanout"),
		metric.WithUnit("{subscriber}"))
	bus.publishDuration, _ = meter.Float64Histogram("eventbus.publish.duration",
		metric.WithDescription("Latency of eventbus publish operations"),
		metric.WithUnit("ms"))
	bus.deliveryBlockedCounter, _ = meter.Int64Counter("eventbus.delivery.blocked",
		metric.WithDescription("Number of deliveries dropped due to subscriber backpressure"),
		metric.WithUnit("{event}"))

	return bus
}

// Publish fan-outs the event to all subscribers of its type.
// Route-first: counts subscribers before any pool work, short-circuits when n==0.
// Once called, MemoryBus owns source-event reclamation on success and failure.
func (b *MemoryBus) Publish(ctx context.Context, evt *schema.Event) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if evt == nil {
		return nil
	}

	owned := evt
	defer func() { b.recycle(owned) }()
	provider := evt.Provider
	symbol := evt.Symbol
	eventType := string(evt.Type)
	start := time.Now()
	result := "success"

	defer func() {
		attrs := telemetry.OperationResultAttributes(telemetry.Environment(), provider, "eventbus.publish", result)
		if eventType != "" {
			attrs = append(attrs, telemetry.AttrEventType.String(eventType))
		}
		if symbol != "" {
			attrs = append(attrs, telemetry.AttrSymbol.String(symbol))
		}
		if b.publishDuration != nil {
			b.publishDuration.Record(ctx, float64(time.Since(start))/float64(time.Millisecond), metric.WithAttributes(attrs...))
		}
	}()

	if err := ctx.Err(); err != nil {
		result = "canceled"
		return fmt.Errorf("publish canceled: %w", err)
	}
	if b.ctx.Err() != nil {
		result = "closed"
		return fmt.Errorf("publish event: %w", errs.New("eventbus/publish", errs.CodeUnavailable, errs.WithMessage("bus closed")))
	}
	if evt.Type == "" {
		result = "invalid_event_type"
		return fmt.Errorf("publish event: %w", errs.New("eventbus/publish", errs.CodeInvalid, errs.WithMessage("event type required")))
	}

	if err := enforceExtensionPayloadCap(evt, b.cfg.ExtensionPayloadCapBytes); err != nil {
		result = "extension_payload_cap"
		return err
	}

	b.mu.RLock()
	subMap := b.subscribers[evt.Type]
	n := len(subMap)
	subscribers := make([]*Subscription, 0, n)
	for _, sub := range subMap {
		subscribers = append(subscribers, sub)
	}
	b.mu.RUnlock()

	if b.fanoutHistogram != nil {
		b.fanoutHistogram.Record(ctx, int64(n), metric.WithAttributes(
			attribute.String("environment", telemetry.Environment()),
			attribute.String("event_type", eventType),
			attribute.String("provider", provider),
			attribute.String("symbol", symbol)))
	}

	if n == 0 {
		result = "no_subscribers"
		return nil
	}

	clones, err := b.borrowBatchForFanout(evt, n-1)
	if err != nil {
		if b.deliveryErrorCounter != nil {
			b.deliveryErrorCounter.Add(ctx, 1, metric.WithAttributes(
				attribute.String("environment", telemetry.Environment()),
				attribute.String("error", "clone_batch_failed"),
				attribute.String("event_type", eventType),
				attribute.String("provider", provider),
				attribute.String("symbol", symbol)))
		}
		result = "clone_batch_failed"
		return err
	}

	// The last subscriber takes the original. All mutable payload copies
	// are complete before anyone can receive it.
	owned = nil
	if err := b.dispatch(ctx, subscribers, append(clones, evt)); err != nil {
		if b.deliveryErrorCounter != nil {
			b.deliveryErrorCounter.Add(ctx, 1, metric.WithAttributes(
				attribute.String("environment", telemetry.Environment()),
				attribute.String("error", "dispatch_failed"),
				attribute.String("event_type", eventType),
				attribute.String("provider", provider),
				attribute.String("symbol", symbol)))
		}
		result = "dispatch_failed"
		return err
	}

	if b.eventsPublishedCounter != nil {
		b.eventsPublishedCounter.Add(ctx, 1, metric.WithAttributes(
			attribute.String("environment", telemetry.Environment()),
			attribute.String("event_type", eventType),
			attribute.String("provider", provider),
			attribute.String("symbol", symbol)))
	}

	return nil
}

// Subscribe registers for events of the given type until cancellation or shutdown.
func (b *MemoryBus) Subscribe(ctx context.Context, typ schema.EventType) (SubscriptionID, *Subscription, error) {
	if typ == "" {
		return "", nil, fmt.Errorf("subscribe: %w", errs.New("eventbus/subscribe", errs.CodeInvalid, errs.WithMessage("event type required")))
	}
	if ctx == nil {
		ctx = context.Background()
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", nil, fmt.Errorf("subscribe canceled: %w", err)
	}
	if b.ctx.Err() != nil {
		return "", nil, fmt.Errorf("subscribe: %w", errs.New("eventbus/subscribe", errs.CodeUnavailable, errs.WithMessage("bus closed")))
	}
	id := SubscriptionID(fmt.Sprintf("sub-%d", atomic.AddUint64(&b.nextID, 1)))
	sub := newSubscription(ctx, b.cfg.BufferSize)

	sub.stop = context.AfterFunc(ctx, func() { b.Unsubscribe(id) })
	if b.subscribers[typ] == nil {
		b.subscribers[typ] = make(map[SubscriptionID]*Subscription)
	}
	b.subscribers[typ][id] = sub
	b.recordSubscription(typ, 1)
	return id, sub, nil
}

func (b *MemoryBus) recordSubscription(typ schema.EventType, delta int64) {
	b.subscriberGauge.Add(context.Background(), delta, metric.WithAttributes(
		attribute.String("environment", telemetry.Environment()),
		attribute.String("event_type", string(typ))))
}

// Unsubscribe closes a subscription and reclaims undelivered clones.
func (b *MemoryBus) Unsubscribe(id SubscriptionID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for typ, subs := range b.subscribers {
		if sub, ok := subs[id]; ok {
			delete(subs, id)
			if len(subs) == 0 {
				delete(b.subscribers, typ)
			}
			b.closeSubscription(typ, sub)
			return
		}
	}
}

// Close stops new subscriptions and closes every existing one.
func (b *MemoryBus) Close() {
	b.shutdownOnce.Do(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.cancel()
		for typ, subs := range b.subscribers {
			for _, sub := range subs {
				b.closeSubscription(typ, sub)
			}
		}
		clear(b.subscribers)
	})
}

// A publisher may still hold a snapshot of this subscriber after removal.
// Only this critical section and deliverWithRecycle may close or send.
func (b *MemoryBus) closeSubscription(typ schema.EventType, sub *Subscription) {
	sub.stop()
	sub.mu.Lock()
	sub.closed = true
	close(sub.ready)
	close(sub.queue)
	sub.mu.Unlock()
	for evt := range sub.queue {
		b.recycle(evt)
	}
	b.recordSubscription(typ, -1)
}

func (b *MemoryBus) deliverWithRecycle(ctx context.Context, sub *Subscription, evt *schema.Event) error {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.closed || sub.ctx.Err() != nil {
		b.recycle(evt)
		return nil
	}
	if err := ctx.Err(); err != nil {
		b.recycle(evt)
		return fmt.Errorf("deliver context: %w", err)
	}
	// Only the fully acquired fan-out can move into subscription capacity.
	// Never let one slow Trade queue keep other subscriptions out of the pool.
	if evt.Type == schema.EventTypeTrade {
		if err := b.pools.BufferTrade(evt); err != nil {
			b.recycle(evt)
			return fmt.Errorf("buffer public trade: %w", err)
		}
	}
	if dropped := sub.pushLocked(evt); dropped != nil {
		attrs := telemetry.EventAttributes(telemetry.Environment(), string(dropped.Type), dropped.Provider, dropped.Symbol)
		b.recycle(dropped)
		b.deliveryBlockedCounter.Add(ctx, 1, metric.WithAttributes(attrs...))
	}
	return nil
}

func (b *MemoryBus) dispatch(ctx context.Context, subs []*Subscription, events []*schema.Event) error {
	if len(subs) == 1 {
		return b.deliverWithRecycle(ctx, subs[0], events[0])
	}
	workers := concpool.New().WithMaxGoroutines(b.workers).WithErrors()
	for i, sub := range subs {
		workers.Go(func() error { return b.deliverWithRecycle(ctx, sub, events[i]) })
	}
	if err := workers.Wait(); err != nil {
		return fmt.Errorf("dispatch: %w", err)
	}
	return nil
}

func (b *MemoryBus) recycle(evt *schema.Event) {
	if evt == nil {
		return
	}
	if b.pools != nil {
		b.pools.ReturnEventInst(evt)
	}
}

func (b *MemoryBus) borrowBatchForFanout(src *schema.Event, n int) ([]*schema.Event, error) {
	if b.pools == nil {
		return nil, fmt.Errorf("eventbus/publish: canonical event pool unavailable")
	}
	if n <= 0 {
		return nil, nil
	}

	clones, ok, err := b.pools.TryBorrowEventInsts(n)
	if err != nil {
		return nil, fmt.Errorf("eventbus/publish: borrow batch: %w", err)
	}
	if !ok {
		// Waiting here can deadlock: the source and buffered subscriber
		// events may themselves occupy the whole pool.
		return nil, fmt.Errorf("fan-out needs %d clones: %w", n, errs.New("eventbus/publish", errs.CodeUnavailable, errs.WithMessage("event pool exhausted")))
	}
	for _, clone := range clones {
		schema.CopyEvent(clone, src)
	}

	return clones, nil
}

// PoolManager exposes the underlying pool manager used for event allocations.
func (b *MemoryBus) PoolManager() *pool.PoolManager {
	if b == nil {
		return nil
	}
	return b.pools
}
