package eventbus

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coachpo/meltica/internal/domain/outboxstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/pool"
	json "github.com/goccy/go-json"
)

// ErrNoHandoff indicates no durable acceptance could be verified.
var ErrNoHandoff = errors.New("outbox handoff not confirmed")

// ErrProjection means the record was persisted, but the account projection failed.
var ErrProjection = errors.New("durable bus projection")

// ErrFanout means the record was persisted but subscriber delivery did not finish.
var ErrFanout = errors.New("durable bus fan-out")

// ErrDeliveryMarker means projection and fan-out succeeded. Only the
// acknowledgement to the outbox failed, so replay is still possible.
var ErrDeliveryMarker = errors.New("durable bus mark delivered")

// DurableOption configures the durable bus wrapper.
type DurableOption func(*DurableBus)

// WithProjection applies an idempotent state transition after enqueue and
// before fan-out, including on replay. The bus retains ownership of the event.
func WithProjection(project func(context.Context, *schema.Event) error) DurableOption {
	return func(b *DurableBus) { b.project = project }
}

// WithDurableLogger overrides the default logger used by the durable bus.
func WithDurableLogger(logger *log.Logger) DurableOption {
	return func(b *DurableBus) {
		if logger != nil {
			b.logger = logger
		}
	}
}

// WithReplayInterval tweaks the polling cadence for replaying undelivered events.
func WithReplayInterval(interval time.Duration) DurableOption {
	return func(b *DurableBus) {
		if interval > 0 {
			b.replayInterval = interval
		}
	}
}

// WithReplayBatchSize configures the number of rows claimed per replay tick.
func WithReplayBatchSize(size int) DurableOption {
	return func(b *DurableBus) {
		if size > 0 {
			b.replayBatchSize = size
		}
	}
}

// WithReplayLease configures how long a replay claim is protected before it can be reclaimed.
func WithReplayLease(lease time.Duration) DurableOption {
	return func(b *DurableBus) {
		if lease > 0 {
			b.replayLease = lease
		}
	}
}

// WithReplayDisabled skips starting the background replay worker.
func WithReplayDisabled() DurableOption {
	return func(b *DurableBus) {
		b.replayDisabled = true
	}
}

// WithDurablePoolManager injects the pool manager used when reconstructing replay events.
func WithDurablePoolManager(pools *pool.PoolManager) DurableOption {
	return func(b *DurableBus) {
		if pools != nil {
			b.pools = pools
		}
	}
}

// WithExtensionPayloadCapBytes overrides the maximum payload size allowed for extension events.
func WithExtensionPayloadCapBytes(limit int) DurableOption {
	return func(b *DurableBus) {
		if limit > 0 {
			b.extensionPayloadCapBytes = limit
		}
	}
}

type poolAwareBus interface {
	PoolManager() *pool.PoolManager
}

// DurableBus wraps an event bus with outbox-backed at-least-once handoff into
// the inner bus/outbox pipeline. It does not make inner-bus subscriber fan-out
// durable; MemoryBus subscribers remain best-effort under backpressure.
type DurableBus struct {
	closed    atomic.Bool
	closeOnce sync.Once
	inner     Bus
	store     outboxstore.Store
	project   func(context.Context, *schema.Event) error

	logger          *log.Logger
	replayInterval  time.Duration
	replayBatchSize int
	replayLease     time.Duration
	replayDisabled  bool

	pools *pool.PoolManager

	extensionPayloadCapBytes int

	replayCtx    context.Context
	replayCancel context.CancelFunc
	replayWG     sync.WaitGroup
}

const (
	defaultReplayInterval  = 5 * time.Second
	defaultReplayBatchSize = 128
	defaultReplayLease     = 2 * time.Minute
)

// NewDurableBus wraps the provided bus with outbox persistence. When store is nil the
// original bus is returned unmodified.
func NewDurableBus(inner Bus, store outboxstore.Store, opts ...DurableOption) Bus {
	if inner == nil {
		return nil
	}
	if store == nil {
		return inner
	}
	durable := &DurableBus{
		closed:                   atomic.Bool{},
		closeOnce:                sync.Once{},
		inner:                    inner,
		store:                    store,
		project:                  nil,
		logger:                   log.New(os.Stdout, "eventbus/durable ", log.LstdFlags|log.Lmicroseconds),
		replayInterval:           defaultReplayInterval,
		replayBatchSize:          defaultReplayBatchSize,
		replayLease:              defaultReplayLease,
		replayDisabled:           false,
		pools:                    nil,
		extensionPayloadCapBytes: DefaultExtensionPayloadCapBytes,
		replayCtx:                nil,
		replayCancel:             nil,
		replayWG:                 sync.WaitGroup{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(durable)
		}
	}
	if durable.pools == nil {
		if aware, ok := inner.(poolAwareBus); ok {
			durable.pools = aware.PoolManager()
		}
	}
	if durable.extensionPayloadCapBytes <= 0 {
		durable.extensionPayloadCapBytes = DefaultExtensionPayloadCapBytes
	}
	if durable.replayBatchSize <= 0 {
		durable.replayBatchSize = defaultReplayBatchSize
	}
	if durable.replayInterval <= 0 {
		durable.replayInterval = defaultReplayInterval
	}
	if durable.replayLease <= 0 {
		durable.replayLease = defaultReplayLease
	}
	if !durable.replayDisabled {
		durable.startReplayWorker()
	}
	return durable
}

// Publish persists the event to the outbox before delegating to the inner bus.
// Once called, DurableBus or its inner bus owns pooled-event reclamation on failure.
func (b *DurableBus) Publish(ctx context.Context, evt *schema.Event) error {
	if b == nil {
		return nil
	}
	if b.closed.Load() {
		b.recycle(evt)
		return fmt.Errorf("%w: durable bus: closed", ErrNoHandoff)
	}
	if err := enforceExtensionPayloadCap(evt, b.extensionPayloadCapBytes); err != nil {
		b.recycle(evt)
		return err
	}
	if b.store == nil {
		if b.inner == nil {
			b.recycle(evt)
			return fmt.Errorf("durable bus: inner bus unavailable")
		}
		if err := b.inner.Publish(ctx, evt); err != nil {
			return fmt.Errorf("durable bus passthrough publish: %w", err)
		}
		return nil
	}
	id, err := b.handoff(ctx, evt)
	if err != nil {
		return err
	}
	return b.markDelivered(ctx, []int64{id})
}

func (b *DurableBus) handoff(ctx context.Context, evt *schema.Event) (int64, error) {
	recordID, err := b.enqueueEvent(ctx, evt)
	if err != nil {
		b.recycle(evt)
		return 0, errors.Join(ErrNoHandoff, err)
	}
	if err := b.deliver(ctx, evt); err != nil {
		b.markFailure(ctx, recordID, err)
		return 0, fmt.Errorf("durable bus publish: %w", err)
	}
	return recordID, nil
}

// PublishTrades commits the input before updating any market reference.
// Each subscriber still sees individual events, never a pre-applied batch.
func (b *DurableBus) PublishTrades(ctx context.Context, events []*schema.Event) []error {
	ctx = safeContext(ctx)
	results := make([]error, len(events))
	records := make([]outboxstore.Event, len(events))
	var err error
	for i, e := range events {
		if b.closed.Load() || ctx.Err() != nil {
			err = errors.Join(ErrNoHandoff, ctx.Err())
			break
		}
		if e == nil || e.Type != schema.EventTypeTrade {
			err = fmt.Errorf("%w: expected public trades", ErrNoHandoff)
			break
		}
		records[i], err = b.outboxEvent(e)
		if err != nil {
			err = outboxstore.ErrInvalidBatch
			break
		}
	}
	var ids []int64
	if err == nil {
		ids, err = b.store.Enqueue(ctx, records...)
	}
	if err != nil {
		// A data rejection permits isolating the bad row. Failure before
		// sending counts as the first event's attempt; offer its untouched
		// successors individually. Never split an indeterminate insert.
		invalid, unsent := errors.Is(err, outboxstore.ErrInvalidBatch), errors.Is(err, outboxstore.ErrNotSent)
		for i, e := range events {
			if (invalid || i > 0 && unsent) && ctx.Err() == nil {
				results[i] = b.Publish(ctx, e)
			} else {
				b.recycle(e)
				results[i] = errors.Join(ErrNoHandoff, err)
			}
		}
		return results
	}
	delivered := ids[:0]
	for i, e := range events {
		if err := b.deliver(ctx, e); err != nil {
			results[i] = err
			b.markFailure(ctx, ids[i], err)
			continue
		}
		delivered = append(delivered, ids[i])
	}
	if err := b.markDelivered(ctx, delivered); err != nil {
		for i := range results {
			if results[i] == nil {
				results[i] = err
			}
		}
	}
	return results
}

func (b *DurableBus) markDelivered(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	if err := b.store.MarkDelivered(safeContext(ctx), ids...); err != nil {
		b.logf("mark delivered failed: %v", err)
		return fmt.Errorf("%w: %w", ErrDeliveryMarker, err)
	}
	return nil
}

func (b *DurableBus) deliver(ctx context.Context, event *schema.Event) error {
	// A committed trade remaining after shutdown is replayable, but no
	// longer a live price. The projection precedes the inner bus's check.
	if event.Type == schema.EventTypeTrade && (safeContext(ctx).Err() != nil || b.closed.Load()) {
		b.recycle(event)
		return errors.Join(ErrProjection, safeContext(ctx).Err())
	}
	if b.project != nil {
		if err := b.project(safeContext(ctx), event); err != nil {
			b.recycle(event)
			return fmt.Errorf("%w: %w", ErrProjection, err)
		}
	}
	if err := b.inner.Publish(ctx, event); err != nil {
		return fmt.Errorf("%w: %w", ErrFanout, err)
	}
	return nil
}

// Subscribe delegates to the inner bus.
func (b *DurableBus) Subscribe(ctx context.Context, typ schema.EventType) (SubscriptionID, *Subscription, error) {
	if b == nil || b.inner == nil {
		return "", nil, fmt.Errorf("durable bus: inner bus unavailable")
	}
	id, ch, err := b.inner.Subscribe(ctx, typ)
	if err != nil {
		return "", nil, fmt.Errorf("durable bus subscribe: %w", err)
	}
	return id, ch, nil
}

// Unsubscribe delegates to the inner bus.
func (b *DurableBus) Unsubscribe(id SubscriptionID) {
	if b == nil || b.inner == nil {
		return
	}
	b.inner.Unsubscribe(id)
}

// Close stops the replay worker before closing the inner bus.
func (b *DurableBus) Close() {
	if b == nil {
		return
	}
	b.closeOnce.Do(func() {
		b.closed.Store(true)
		if b.replayCancel != nil {
			b.replayCancel()
			b.replayWG.Wait()
		}
		b.inner.Close()
	})
}

func (b *DurableBus) startReplayWorker() {
	if b.store == nil || b.inner == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.replayCtx = ctx
	b.replayCancel = cancel
	b.replayWG.Add(1)
	go func() {
		defer b.replayWG.Done()
		ticker := time.NewTicker(b.replayInterval)
		defer ticker.Stop()
		b.replayPendingEvents()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				b.replayPendingEvents()
			}
		}
	}()
}

func (b *DurableBus) replayPendingEvents() {
	ctx := b.replayCtx
	if ctx == nil {
		ctx = context.Background()
	}
	records, err := b.store.ClaimPending(ctx, b.replayBatchSize, b.replayLease)
	if err != nil {
		b.logf("outbox replay claim failed: %v", err)
		return
	}
	for _, record := range records {
		event, err := b.prepareReplayEvent(ctx, record.Payload)
		if err != nil {
			b.logf("outbox replay decode failed (id=%d): %v", record.ID, err)
			_ = b.store.MarkFailed(ctx, record.ID, err.Error())
			continue
		}
		if err := b.deliver(ctx, event); err != nil {
			b.logf("outbox replay publish failed (id=%d): %v", record.ID, err)
			b.markFailure(ctx, record.ID, err)
			continue
		}
		if err := b.store.MarkDelivered(ctx, record.ID); err != nil {
			b.logf("outbox replay mark delivered failed (id=%d): %v", record.ID, err)
		}
	}
}

func (b *DurableBus) recycle(evt *schema.Event) {
	if b == nil || evt == nil {
		return
	}
	if b.pools != nil {
		b.pools.ReturnEventInst(evt)
	}
}

func (b *DurableBus) prepareReplayEvent(ctx context.Context, payload json.RawMessage) (*schema.Event, error) {
	decoded, err := rawToEvent(payload)
	if err != nil {
		return nil, err
	}
	decoded.Replayed = true
	if b.pools == nil {
		return decoded, nil
	}
	evt, borrowErr := b.pools.BorrowEventInst(ctx)
	if borrowErr != nil {
		return nil, fmt.Errorf("outbox replay borrow event: %w", borrowErr)
	}
	schema.CopyEvent(evt, decoded)
	return evt, nil
}

func (b *DurableBus) outboxEvent(evt *schema.Event) (outboxstore.Event, error) {
	if evt == nil {
		return outboxstore.Event{}, fmt.Errorf("durable bus: event required")
	}
	payload, err := eventToJSON(evt)
	if err != nil {
		return outboxstore.Event{}, fmt.Errorf("durable bus: encode payload: %w", err)
	}
	headers := map[string]any{}
	if trimmed := strings.TrimSpace(evt.Provider); trimmed != "" {
		headers["provider"] = trimmed
	}
	if trimmed := strings.TrimSpace(evt.Symbol); trimmed != "" {
		headers["symbol"] = trimmed
	}
	if trimmed := strings.TrimSpace(evt.EventID); trimmed != "" {
		headers["eventId"] = trimmed
	}
	aggregateType, aggregateID := aggregateIdentifiers(evt)
	record := outboxstore.Event{
		AggregateType: aggregateType,
		AggregateID:   aggregateID,
		EventType:     string(evt.Type),
		Payload:       payload,
		Headers:       headers,
		// Do not replay a fresh row while its initial handoff is in progress.
		AvailableAt: time.Now().Add(b.replayLease),
	}
	return record, nil
}

func (b *DurableBus) enqueueEvent(ctx context.Context, evt *schema.Event) (int64, error) {
	record, err := b.outboxEvent(evt)
	if err != nil {
		return 0, err
	}
	attempts := 1
	if evt.Type == schema.EventTypeExecReport || evt.Type == schema.EventTypeBalanceUpdate {
		attempts = 3
	}
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			select {
			case <-safeContext(ctx).Done():
				return 0, fmt.Errorf("account handoff interrupted: %w", ctx.Err())
			case <-time.After(time.Duration(attempt) * 25 * time.Millisecond):
			}
		}
		var saved []int64
		saved, err = b.store.Enqueue(safeContext(ctx), record)
		if err == nil {
			return saved[0], nil
		}
	}
	return 0, fmt.Errorf("durable bus enqueue: %w", err)
}

func (b *DurableBus) markFailure(ctx context.Context, id int64, publishErr error) {
	if b.store == nil || id == 0 {
		return
	}
	msg := "publish failed"
	if publishErr != nil && strings.TrimSpace(publishErr.Error()) != "" {
		msg = publishErr.Error()
	}
	if errors.Is(publishErr, outboxstore.ErrQuarantine) {
		if err := b.store.Quarantine(safeContext(ctx), id, msg); err != nil {
			b.logf("outbox quarantine failed (id=%d): %v", id, err)
		}
		return
	}
	if err := b.store.MarkFailed(safeContext(ctx), id, msg); err != nil {
		b.logf("outbox mark failed error: %v", err)
	}
}

func (b *DurableBus) logf(format string, args ...any) {
	if b.logger == nil {
		return
	}
	b.logger.Printf(format, args...)
}

func eventToJSON(evt *schema.Event) (json.RawMessage, error) {
	if evt == nil {
		return nil, fmt.Errorf("nil event")
	}
	data, err := json.Marshal(evt)
	if err != nil {
		return nil, fmt.Errorf("marshal event: %w", err)
	}
	return json.RawMessage(data), nil
}

func rawToEvent(payload json.RawMessage) (*schema.Event, error) {
	if len(payload) == 0 {
		return nil, fmt.Errorf("empty payload")
	}
	// Do not round-trip typed values through map[string]any: sequence
	// numbers can exceed the exact integer range of float64.
	var wire struct {
		schema.Event
		Raw json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(payload, &wire); err != nil {
		return nil, fmt.Errorf("unmarshal payload: %w", err)
	}
	if len(wire.Raw) != 0 && string(wire.Raw) != "null" {
		value, err := decodePayload(wire.Type, wire.Raw)
		if err != nil {
			return nil, fmt.Errorf("unmarshal %s payload: %w", wire.Type, err)
		}
		wire.Payload = value
	}
	return &wire.Event, nil
}

func aggregateIdentifiers(evt *schema.Event) (string, string) {
	aggType := strings.TrimSpace(evt.Provider)
	if aggType == "" {
		aggType = strings.ToLower(strings.TrimSpace(string(evt.Type)))
	}
	if aggType == "" {
		aggType = "eventbus"
	}
	aggID := strings.TrimSpace(evt.EventID)
	if aggID == "" {
		if route, ok := schema.PrimaryRouteForEvent(evt.Type); ok {
			aggID = schema.BuildEventKey(evt.Symbol, route, evt.SeqProvider)
		}
	}
	if aggID == "" {
		aggID = fmt.Sprintf("%s:%s:%d", strings.TrimSpace(evt.Provider), strings.TrimSpace(evt.Symbol), evt.SeqProvider)
	}
	return aggType, aggID
}

func safeContext(ctx context.Context) context.Context {
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func decodePayload(typ schema.EventType, raw json.RawMessage) (any, error) {
	switch typ {
	case schema.EventTypeTrade:
		return decodeAs[schema.TradePayload](raw)
	case schema.EventTypeTicker:
		return decodeAs[schema.TickerPayload](raw)
	case schema.EventTypeBookSnapshot:
		return decodeAs[schema.BookSnapshotPayload](raw)
	case schema.EventTypeExecReport:
		return decodeAs[schema.ExecReportPayload](raw)
	case schema.EventTypeKlineSummary:
		return decodeAs[schema.KlineSummaryPayload](raw)
	case schema.EventTypeInstrumentUpdate:
		return decodeAs[schema.InstrumentUpdatePayload](raw)
	case schema.EventTypeBalanceUpdate:
		return decodeAs[schema.BalanceUpdatePayload](raw)
	case schema.EventTypeRiskControl:
		return decodeAs[schema.RiskControlPayload](raw)
	case schema.ExtensionEventType:
		return decodeAs[any](raw)
	default:
		return nil, fmt.Errorf("unknown event type %q", typ)
	}
}

func decodeAs[T any](raw json.RawMessage) (any, error) {
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("decode event: %w", err)
	}
	return v, nil
}

var _ Bus = (*DurableBus)(nil)
