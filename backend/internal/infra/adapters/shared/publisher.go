package shared

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	json "github.com/goccy/go-json"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/pool"
	"github.com/coachpo/meltica/internal/infra/telemetry"
)

// Publisher is a helper for creating and emitting canonical events.
type Publisher struct {
	Streams      *Streams
	providerName string
	events       chan *schema.Event
	errs         chan error
	sendMu       sync.RWMutex
	stop         chan struct{}
	closeOnce    sync.Once
	closed       bool
	pools        *pool.PoolManager
	clock        func() time.Time
	seqMu        sync.Mutex
	seq          map[string]uint64
}

var (
	extensionMetricsOnce   sync.Once
	extensionEventsCounter metric.Int64Counter
	extensionPayloadBytes  metric.Int64Histogram
)

// NewPublisher creates a new shared event publisher.
func NewPublisher(providerName string, events chan *schema.Event, errs chan error, pools *pool.PoolManager, clock func() time.Time) *Publisher {
	if clock == nil {
		clock = time.Now
	}
	return &Publisher{
		Streams:      NewStreams(),
		providerName: providerName,
		events:       events,
		errs:         errs,
		sendMu:       sync.RWMutex{},
		stop:         make(chan struct{}),
		closeOnce:    sync.Once{},
		closed:       false,
		pools:        pools,
		clock:        clock,
		seqMu:        sync.Mutex{},
		seq:          make(map[string]uint64),
	}
}

// PublishTicker creates and emits a ticker event.
func (p *Publisher) PublishTicker(ctx context.Context, symbol string, payload schema.TickerPayload) {
	seq := p.nextSeq(schema.EventTypeTicker, symbol)
	evt := p.newEvent(ctx, schema.EventTypeTicker, symbol, seq, payload, payload.Timestamp)
	if evt == nil {
		return
	}
	p.emitEvent(ctx, evt)
}

// PublishTrade creates and emits a trade event.
func (p *Publisher) PublishTrade(ctx context.Context, symbol string, payload schema.TradePayload) {
	seq := p.nextSeq(schema.EventTypeTrade, symbol)
	evt := p.newEvent(ctx, schema.EventTypeTrade, symbol, seq, payload, payload.Timestamp)
	if evt == nil {
		return
	}
	p.emitEvent(ctx, evt)
}

// PublishBookSnapshot creates and emits an order book snapshot event.
func (p *Publisher) PublishBookSnapshot(ctx context.Context, symbol string, payload schema.BookSnapshotPayload) {
	seq := p.nextSeq(schema.EventTypeBookSnapshot, symbol)
	evt := p.newEvent(ctx, schema.EventTypeBookSnapshot, symbol, seq, payload, payload.LastUpdate)
	if evt == nil {
		return
	}
	p.emitEvent(ctx, evt)
}

// PublishBalanceUpdate creates and emits a balance update event.
func (p *Publisher) PublishBalanceUpdate(ctx context.Context, currency string, payload schema.BalanceUpdatePayload) {
	seq := p.nextSeq(schema.EventTypeBalanceUpdate, currency)
	evt := p.newEvent(ctx, schema.EventTypeBalanceUpdate, currency, seq, payload, payload.Timestamp)
	if evt == nil {
		return
	}
	p.emitEvent(ctx, evt)
}

// PublishExecReport creates and emits an execution report event.
func (p *Publisher) PublishExecReport(ctx context.Context, symbol string, payload schema.ExecReportPayload) {
	seq := p.nextSeq(schema.EventTypeExecReport, symbol)
	evt := p.newEvent(ctx, schema.EventTypeExecReport, symbol, seq, payload, payload.Timestamp)
	if evt == nil {
		return
	}
	p.emitEvent(ctx, evt)
}

// PublishKlineSummary creates and emits a kline summary event.
func (p *Publisher) PublishKlineSummary(ctx context.Context, symbol string, payload schema.KlineSummaryPayload) {
	seq := p.nextSeq(schema.EventTypeKlineSummary, symbol)
	evt := p.newEvent(ctx, schema.EventTypeKlineSummary, symbol, seq, payload, payload.CloseTime)
	if evt == nil {
		return
	}
	p.emitEvent(ctx, evt)
}

// PublishInstrumentUpdate creates and emits an instrument update event.
func (p *Publisher) PublishInstrumentUpdate(ctx context.Context, symbol string, payload schema.InstrumentUpdatePayload) {
	seq := p.nextSeq(schema.EventTypeInstrumentUpdate, symbol)
	evt := p.newEvent(ctx, schema.EventTypeInstrumentUpdate, symbol, seq, payload, p.clock().UTC())
	if evt == nil {
		return
	}
	p.emitEvent(ctx, evt)
}

// PublishExtension emits a custom extension event with arbitrary payload.
func (p *Publisher) PublishExtension(ctx context.Context, symbol string, payload any) {
	seq := p.nextSeq(schema.ExtensionEventType, symbol)
	evt := p.newEvent(ctx, schema.ExtensionEventType, symbol, seq, payload, p.clock().UTC())
	if evt == nil {
		return
	}
	p.recordExtensionTelemetry(ctx, symbol, payload)
	p.emitEvent(ctx, evt)
}

func (p *Publisher) newEvent(ctx context.Context, evtType schema.EventType, symbol string, seq uint64, payload any, ts time.Time) *schema.Event {
	if ts.UnixMilli() <= 0 && (evtType == schema.EventTypeTrade || evtType == schema.EventTypeTicker || evtType == schema.EventTypeBookSnapshot) {
		p.Streams.Gap(evtType, symbol)
	}
	stream, private := p.Streams.Stamp(evtType, symbol)
	eventID := fmt.Sprintf("%s:%s:%s:%d", p.providerName, symbol, evtType, seq)
	borrow := p.pools.BorrowEventInst
	if evtType == schema.EventTypeExecReport {
		borrow = p.pools.BorrowExecutionEvent
	}
	evt, err := borrow(ctx)
	if err != nil {
		log.Printf("publisher for %s: borrow canonical event failed: %v", p.providerName, err)
		return nil
	}
	evt.Stream, evt.Private = stream, private
	evt.EventID = eventID
	evt.Provider = p.providerName
	evt.Symbol = symbol
	evt.Type = evtType
	evt.SeqProvider = seq
	evt.IngestTS = ts
	evt.EmitTS = p.clock().UTC()
	evt.Payload = payload
	return evt
}

func (p *Publisher) emitEvent(ctx context.Context, evt *schema.Event) {
	if evt == nil {
		return
	}
	p.sendMu.RLock()
	defer p.sendMu.RUnlock()
	if p.closed || ctx.Err() != nil {
		p.pools.ReturnEventInst(evt)
		return
	}
	select {
	case <-ctx.Done():
		p.pools.ReturnEventInst(evt)
	case <-p.stop:
		p.pools.ReturnEventInst(evt)
	case p.events <- evt:
	}
}

// ReportError reports an asynchronous failure without blocking ingestion.
func (p *Publisher) ReportError(err error) {
	p.sendMu.RLock()
	defer p.sendMu.RUnlock()
	if p.closed || err == nil {
		return
	}
	select {
	case p.errs <- err:
	default:
	}
}

// Close stops concurrent senders. The dispatcher owns accepted events and
// drains queued account updates before shutting down the outbox.
func (p *Publisher) Close() {
	p.closeOnce.Do(func() {
		close(p.stop)
		p.sendMu.Lock()
		p.closed = true
		close(p.events)
		close(p.errs)
		p.sendMu.Unlock()
	})
}

func (p *Publisher) nextSeq(evtType schema.EventType, symbol string) uint64 {
	key := fmt.Sprintf("%s|%s", evtType, symbol)
	p.seqMu.Lock()
	defer p.seqMu.Unlock()
	p.seq[key]++
	return p.seq[key]
}

func (p *Publisher) recordExtensionTelemetry(ctx context.Context, symbol string, payload any) {
	ensureExtensionMetrics()
	if extensionEventsCounter == nil {
		return
	}
	ctx = ensurePublisherContext(ctx)
	attrs := telemetry.EventAttributes(telemetry.Environment(), telemetry.EventTypeExtension, p.providerName, symbol)
	extensionEventsCounter.Add(ctx, 1, metric.WithAttributes(attrs...))
	if extensionPayloadBytes == nil {
		return
	}
	size, err := extensionPayloadSize(payload)
	if err != nil {
		return
	}
	extensionPayloadBytes.Record(ctx, int64(size), metric.WithAttributes(attrs...))
}

func ensureExtensionMetrics() {
	extensionMetricsOnce.Do(func() {
		meter := otel.Meter("adapter.publisher")
		extensionEventsCounter, _ = meter.Int64Counter("adapter_extension_events",
			metric.WithDescription("Number of extension events emitted by adapters"),
			metric.WithUnit("{event}"))
		extensionPayloadBytes, _ = meter.Int64Histogram("adapter_extension_payload_bytes",
			metric.WithDescription("Size of extension event payloads"),
			metric.WithUnit("By"))
	})
}

func ensurePublisherContext(ctx context.Context) context.Context {
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func extensionPayloadSize(payload any) (int, error) {
	switch v := payload.(type) {
	case nil:
		return 0, nil
	case []byte:
		return len(v), nil
	case json.RawMessage:
		return len(v), nil
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return 0, fmt.Errorf("marshal extension payload: %w", err)
		}
		return len(data), nil
	}
}
