package dispatcher

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/pool"
	"github.com/coachpo/meltica/internal/infra/telemetry"
)

// Runtime coordinates dispatcher ingestion and delivery.
type Runtime struct {
	accountFailure func()
	bus            eventbus.Bus
	table          *Table
	pools          *pool.PoolManager
	clock          func() time.Time
	dedupe         map[string]struct{}
	dedupeWindow   time.Duration
	expiry         []seenEvent

	eventsIngestedCounter  metric.Int64Counter
	publishErrorsCounter   metric.Int64Counter
	eventsDuplicateCounter metric.Int64Counter
	processingDuration     metric.Float64Histogram
}

// NewRuntime constructs a dispatcher runtime instance.
func NewRuntime(bus eventbus.Bus, table *Table, pools *pool.PoolManager) *Runtime {
	clock := time.Now
	runtime := new(Runtime)
	runtime.bus = bus
	runtime.table = table
	runtime.pools = pools
	runtime.clock = clock
	runtime.dedupe = make(map[string]struct{}, 1024)
	runtime.dedupeWindow = 5 * time.Minute

	meter := otel.Meter("dispatcher")
	runtime.eventsIngestedCounter, _ = meter.Int64Counter("dispatcher.events.ingested",
		metric.WithDescription("Number of events ingested by dispatcher"),
		metric.WithUnit("{event}"))
	runtime.publishErrorsCounter, _ = meter.Int64Counter("dispatcher.publish.errors",
		metric.WithDescription("Initial publication failures by stage, not lost events"),
		metric.WithUnit("{event}"))
	runtime.eventsDuplicateCounter, _ = meter.Int64Counter("dispatcher.events.duplicate",
		metric.WithDescription("Number of duplicate events detected"),
		metric.WithUnit("{event}"))
	runtime.processingDuration, _ = meter.Float64Histogram("dispatcher.processing.duration",
		metric.WithDescription("Event processing duration"),
		metric.WithUnit("ms"))

	return runtime
}

// OnAccountLoss installs a synchronous notification before Start. A full
// diagnostics channel must not silently authorize a clean shutdown.
func (r *Runtime) OnAccountLoss(notify func()) { r.accountFailure = notify }

// Start consumes canonical events and delivers them onto the data bus until the context is cancelled.
func (r *Runtime) Start(ctx context.Context, events <-chan *schema.Event) <-chan error {
	errCh := make(chan error, 4)
	go r.run(ctx, events, errCh)
	return errCh
}

func (r *Runtime) run(ctx context.Context, events <-chan *schema.Event, errCh chan<- error) {
	defer close(errCh)
	batches, _ := r.bus.(eventbus.TradePublisher)
	var next *schema.Event
	for {
		evt := next
		next = nil
		if evt == nil {
			select {
			case <-ctx.Done():
				r.drain(events, nil, errCh)
				return
			case e, ok := <-events:
				if !ok {
					return
				}
				if e == nil {
					continue
				}
				evt = e
			}
		}
		if ctx.Err() != nil {
			r.drain(events, evt, errCh)
			return
		}
		if !r.admit(ctx, evt) {
			continue
		}
		switch {
		case isAccountEvent(evt.Type):
			handoff, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountDrainTimeout)
			r.publish(handoff, evt, errCh)
			cancel()
		case batches != nil && len(events) > 0 && batchTrade(evt):
			next = r.publishTrades(ctx, batches, evt, events, errCh)
		default:
			r.publish(ctx, evt, errCh)
		}
	}
}

func (r *Runtime) admit(ctx context.Context, evt *schema.Event) bool {
	start := r.clock()

	if r.eventsIngestedCounter != nil {
		r.eventsIngestedCounter.Add(ctx, 1, metric.WithAttributes(
			attribute.String("environment", telemetry.Environment()),
			attribute.String("event_type", string(evt.Type)),
			attribute.String("provider", evt.Provider),
			attribute.String("symbol", evt.Symbol)))
	}

	if rv := r.currentRoutingVersion(); rv > 0 {
		evt.RoutingVersion = rv
	}
	if evt.EmitTS.IsZero() {
		evt.EmitTS = r.clock().UTC()
	}
	if !r.markSeen(evt.EventID) {
		if r.eventsDuplicateCounter != nil {
			r.eventsDuplicateCounter.Add(ctx, 1, metric.WithAttributes(
				attribute.String("environment", telemetry.Environment()),
				attribute.String("event_type", string(evt.Type)),
				attribute.String("provider", evt.Provider),
				attribute.String("symbol", evt.Symbol)))
		}
		r.releaseEvent(evt)
		return false
	}
	duration := r.clock().Sub(start)
	if r.processingDuration != nil {
		r.processingDuration.Record(ctx, float64(duration)/float64(time.Millisecond), metric.WithAttributes(
			attribute.String("environment", telemetry.Environment()),
			attribute.String("event_type", string(evt.Type)),
			attribute.String("provider", evt.Provider),
			attribute.String("symbol", evt.Symbol)))
	}

	return true
}

const maxTradeBatch = 32

func batchTrade(e *schema.Event) bool {
	return e.Type == schema.EventTypeTrade && e.EventID != "" && e.EventID == strings.TrimSpace(e.EventID)
}

// Never wait to fill a batch. Preserve the first different item (including a
// queued account report) for the next turn or for shutdown drain. A repeated
// ID must wait for the outcome of its first handoff before deduplication.
func (r *Runtime) publishTrades(ctx context.Context, bus eventbus.TradePublisher, first *schema.Event, events <-chan *schema.Event, errs chan<- error) *schema.Event {
	size := min(maxTradeBatch, len(events)+1)
	group := make([]*schema.Event, 1, size)
	group[0] = first
	var next *schema.Event
collect:
	for i := 1; i < size; i++ {
		select {
		case e := <-events:
			if e == nil {
				break collect
			}
			_, seen := r.dedupe[e.EventID]
			if seen || !batchTrade(e) || e.Provider != first.Provider || ctx.Err() != nil {
				next = e
				break collect
			}
			if r.admit(ctx, e) {
				group = append(group, e)
			}
		default:
			break collect
		}
	}
	if len(group) == 1 {
		r.publish(ctx, first, errs)
		return next
	}
	provider := first.Provider
	ids := make([]string, len(group))
	for i, e := range group {
		ids[i] = e.EventID
	}
	for i, err := range bus.PublishTrades(ctx, group) {
		if err != nil {
			r.failed(ctx, ids[i], schema.EventTypeTrade, provider, err, errs)
		}
	}
	return next
}

const accountDrainTimeout = 3 * time.Second

func isAccountEvent(kind schema.EventType) bool {
	return kind == schema.EventTypeExecReport || kind == schema.EventTypeBalanceUpdate
}

func (r *Runtime) publish(ctx context.Context, evt *schema.Event, errs chan<- error) {
	// Publish owns the event even on failure. Only retain its routing identity.
	id, kind, provider := evt.EventID, evt.Type, evt.Provider
	if err := r.bus.Publish(ctx, evt); err != nil {
		r.failed(ctx, id, kind, provider, err, errs)
	}
}

func (r *Runtime) failed(ctx context.Context, id string, kind schema.EventType, provider string, err error, errs chan<- error) {
	if isAccountEvent(kind) && errors.Is(err, eventbus.ErrNoHandoff) && r.accountFailure != nil {
		r.accountFailure()
	}
	// Once the outbox accepted the record it owns recovery, even if
	// only some subscribers received it. A live duplicate could repeat
	// their callbacks. Only failed handoffs are immediately retriable.
	accepted := errors.Is(err, eventbus.ErrDeliveryMarker) || errors.Is(err, eventbus.ErrFanout) || errors.Is(err, eventbus.ErrProjection)
	if id != "" && !accepted {
		delete(r.dedupe, id)
		// The failed ID is among this dispatcher's last batch of arrivals,
		// not necessarily the last one. A stale expiry could evict its next retry.
		for i := len(r.expiry) - 1; i >= 0; i-- {
			if r.expiry[i].id == id {
				r.expiry = slices.Delete(r.expiry, i, i+1)
				break
			}
		}
	}
	if r.publishErrorsCounter != nil {
		stage := "publish"
		switch {
		case errors.Is(err, eventbus.ErrNoHandoff):
			stage = "handoff"
		case errors.Is(err, eventbus.ErrProjection):
			stage = "projection"
		case errors.Is(err, eventbus.ErrFanout):
			stage = "fanout"
		case errors.Is(err, eventbus.ErrDeliveryMarker):
			stage = "mark_delivered"
		}
		r.publishErrorsCounter.Add(ctx, 1, metric.WithAttributes(
			attribute.String("environment", telemetry.Environment()),
			attribute.String("event_type", string(kind)),
			attribute.String("provider", provider),
			attribute.String("stage", stage)))
	}
	select {
	case errs <- err:
	default:
	}

}

// A cancelled strategy no longer needs market data. Already accepted account
// reports still need a durable handoff, even during provider shutdown.
func (r *Runtime) drain(events <-chan *schema.Event, first *schema.Event, errs chan<- error) {
	if events == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), accountDrainTimeout)
	defer cancel()
	finish := func(evt *schema.Event) {
		if evt == nil {
			return
		}
		if isAccountEvent(evt.Type) && r.markSeen(evt.EventID) {
			r.publish(ctx, evt, errs)
		} else {
			r.releaseEvent(evt)
		}
	}
	finish(first)
	for {
		select {
		case evt, ok := <-events:
			if !ok {
				return
			}
			finish(evt)
		case <-ctx.Done():
			if r.accountFailure != nil {
				r.accountFailure()
			}
			select {
			case errs <- fmt.Errorf("dispatcher drain: %w", ctx.Err()):
			default:
			}
			for range len(events) {
				select {
				case evt := <-events:
					r.releaseEvent(evt)
				default:
					return
				}
			}
			return
		}
	}
}

type seenEvent struct {
	id string
	at time.Time
}

// The dispatcher is the sole writer; accepted IDs expire in arrival order.
func (r *Runtime) markSeen(eventID string) bool {
	if eventID == "" {
		return true
	}
	now := r.clock()
	for len(r.expiry) > 0 && now.Sub(r.expiry[0].at) >= r.dedupeWindow {
		delete(r.dedupe, r.expiry[0].id)
		clear(r.expiry[:1])
		r.expiry = r.expiry[1:]
	}
	if _, ok := r.dedupe[eventID]; ok {
		return false
	}
	r.dedupe[eventID] = struct{}{}
	r.expiry = append(r.expiry, seenEvent{id: eventID, at: now})
	return true
}

func (r *Runtime) currentRoutingVersion() int {
	if r.table == nil {
		return 0
	}
	return int(r.table.Version())
}

func (r *Runtime) releaseEvent(evt *schema.Event) {
	if r.pools != nil {
		r.pools.ReturnEventInst(evt)
	}
}
