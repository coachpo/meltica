package okx

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"hash/crc32"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	json "github.com/goccy/go-json"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/spot"
	"github.com/coachpo/meltica/internal/infra/adapters/shared"
	"github.com/coachpo/meltica/internal/infra/pool"
	"github.com/shopspring/decimal"
)

const extensionHeartbeatInterval = 30 * time.Second

// Provider implements the OKX spot market adapter.
type Provider struct {
	name   string
	opts   Options
	pools  *pool.PoolManager
	clock  func() time.Time
	client *http.Client

	events chan *schema.Event
	errs   chan error

	ctx    context.Context
	cancel context.CancelFunc

	started atomic.Bool

	publisher *shared.Publisher

	instrumentsMu sync.RWMutex
	instruments   provider.InstrumentCatalog
	metas         map[string]symbolMeta
	instIDToSym   map[string]string

	wsMu sync.Mutex
	ws   *wsManager

	bookMu      sync.Mutex
	bookHandles map[string]*bookHandle
}

type bookHandle struct {
	assembler  *shared.OrderBookAssembler
	mu         sync.Mutex
	seeded     bool
	lastSeq    uint64
	lastCRC    int32
	resyncing  bool
	generation uint64
	detached   bool
	cancel     context.CancelFunc
}

// NewProvider constructs an OKX provider instance.
func NewProvider(opts Options) *Provider {
	opts = withDefaults(opts)
	p := &Provider{
		name:          opts.Config.Name,
		opts:          opts,
		pools:         opts.Pools,
		clock:         time.Now,
		client:        shared.AccountHTTP(opts.httpTimeoutDuration()),
		events:        make(chan *schema.Event, 2048),
		errs:          make(chan error, 32),
		ctx:           nil,
		cancel:        nil,
		started:       atomic.Bool{},
		publisher:     nil,
		instrumentsMu: sync.RWMutex{},
		instruments:   provider.InstrumentCatalog{},
		metas:         make(map[string]symbolMeta),
		instIDToSym:   make(map[string]string),
		wsMu:          sync.Mutex{},
		ws:            nil,
		bookMu:        sync.Mutex{},
		bookHandles:   make(map[string]*bookHandle),
	}
	if p.pools == nil {
		log.Printf("okx/provider: Pools not injected; provider cannot start without shared PoolManager")
		panic("okx/provider: nil PoolManager in options")
	}
	p.publisher = shared.NewPublisher(p.name, p.events, p.errs, p.pools, p.clock)
	return p
}

// Name returns the configured provider name.
func (p *Provider) Name() string { return p.name }

// Events exposes the event stream.
func (p *Provider) Events() <-chan *schema.Event { return p.events }

// Errors exposes asynchronous provider errors.
func (p *Provider) Errors() <-chan error { return p.errs }

// Start activates the provider until the context is cancelled.
func (p *Provider) Start(ctx context.Context) error {
	if ctx == nil {
		return errors.New("okx provider requires context")
	}
	if !p.started.CompareAndSwap(false, true) {
		return errors.New("okx provider already started")
	}
	runCtx, cancel := context.WithCancel(ctx)
	p.ctx = runCtx
	p.cancel = cancel

	if err := p.refreshInstruments(runCtx); err != nil {
		p.started.Store(false)
		cancel()
		return fmt.Errorf("seed instruments: %w", err)
	}

	go p.instrumentRefreshLoop()

	if p.hasTradingCredentials() {
		go p.startUserDataStream()
	} else if strings.TrimSpace(p.opts.Config.APIKey) == "" {
		log.Printf("okx/provider: API key not configured; private subscriptions (balances, execution reports) require API key, secret, and passphrase for %s", p.name)
	} else if strings.TrimSpace(p.opts.Config.APISecret) == "" {
		log.Printf("okx/provider: API secret not configured; private subscriptions (balances, execution reports) require API key, secret, and passphrase for %s", p.name)
	} else if strings.TrimSpace(p.opts.Config.Passphrase) == "" {
		log.Printf("okx/provider: API passphrase not configured; private subscriptions (balances, execution reports) require API key, secret, and passphrase for %s", p.name)
	}

	p.startExtensionEmitter()

	go func() {
		<-runCtx.Done()
		p.publisher.Close()
		p.wsMu.Lock()
		if p.ws != nil {
			p.ws.stop()
			p.ws = nil
		}
		p.wsMu.Unlock()
	}()

	return nil
}

// ExecutionSession returns a token only after the orders subscription is confirmed.
func (p *Provider) ExecutionSession() uint64 {
	if p.ensureRunning() != nil || !p.hasTradingCredentials() {
		return 0
	}
	return p.publisher.Streams.Private()
}

// Current verifies a stamp without relying on the provider alias alone.
func (p *Provider) Current(signal schema.Signal) bool {
	return p.ensureRunning() == nil && signal.Provider == p.name && p.publisher.Streams.Current(signal)
}

// Dispatch sends one previously assessed order. It must not refresh metadata
// or wait for rate tokens after obtaining the final authorization.
func (p *Provider) Dispatch(ctx context.Context, req schema.OrderRequest, confirm func() error, bind func(string) error) error {
	if p.ExecutionSession() == 0 || confirm == nil || bind == nil {
		return spot.ErrPrivate
	}
	meta, ok := p.metaForInstrument(req.Symbol)
	if !ok || req.Provider != p.name {
		return spot.ErrRules
	}
	return p.submitOrder(ctx, meta, req, confirm, bind)
}

// SubscribeRoute activates streaming for the specified route.
func (p *Provider) SubscribeRoute(route dispatcher.Route) error {
	if err := p.ensureRunning(); err != nil {
		return err
	}
	instruments := route.Instruments()
	switch route.Type {
	case schema.RouteTypeTrade:
		return p.changeStreams("subscribe", "trades", instruments)
	case schema.RouteTypeTicker:
		return p.changeStreams("subscribe", "tickers", instruments)
	case schema.RouteTypeOrderbookSnapshot:
		return p.changeStreams("subscribe", "books", instruments)
	case schema.RouteTypeAccountBalance,
		schema.RouteTypeExecutionReport:
		if schema.RouteRequiresAuthentication(route.Type) && !p.hasTradingCredentials() {
			switch {
			case strings.TrimSpace(p.opts.Config.APIKey) == "":
				log.Printf("okx/provider: skipped %s subscription for %s because API key is not configured", route.Type, p.name)
			case strings.TrimSpace(p.opts.Config.APISecret) == "":
				log.Printf("okx/provider: skipped %s subscription for %s because API secret is not configured (requires API key, secret, and passphrase)", route.Type, p.name)
			case strings.TrimSpace(p.opts.Config.Passphrase) == "":
				log.Printf("okx/provider: skipped %s subscription for %s because API passphrase is not configured (requires API key, secret, and passphrase)", route.Type, p.name)
			default:
				log.Printf("okx/provider: skipped %s subscription for %s because API credentials are incomplete", route.Type, p.name)
			}
		}
		return nil
	case schema.RouteTypeKlineSummary,
		schema.RouteTypeInstrumentUpdate,
		schema.RouteTypeRiskControl,
		schema.RouteTypeExtension:
		return nil
	default:
		return nil
	}
}

// UnsubscribeRoute tears down streaming for the provided route type.
func (p *Provider) UnsubscribeRoute(route dispatcher.Route) error {
	if err := p.ensureRunning(); err != nil {
		return err
	}
	instruments := route.Instruments()
	switch route.Type {
	case schema.RouteTypeTrade:
		return p.changeStreams("unsubscribe", "trades", instruments)
	case schema.RouteTypeTicker:
		return p.changeStreams("unsubscribe", "tickers", instruments)
	case schema.RouteTypeOrderbookSnapshot:
		return p.changeStreams("unsubscribe", "books", instruments)
	case schema.RouteTypeAccountBalance,
		schema.RouteTypeExecutionReport,
		schema.RouteTypeKlineSummary,
		schema.RouteTypeInstrumentUpdate,
		schema.RouteTypeRiskControl,
		schema.RouteTypeExtension:
		return nil
	default:
		return nil
	}
}

// PriceIncrement reads the current canonical instrument under the same
// lock as a catalog refresh. Unknown or delisted symbols have no grid.
func (p *Provider) PriceIncrement(symbol string) string {
	return p.Catalog().PriceIncrement(symbol)
}

// Catalog captures the same instrument generation as the venue mappings.
func (p *Provider) Catalog() provider.InstrumentCatalog {
	p.instrumentsMu.RLock()
	defer p.instrumentsMu.RUnlock()
	return p.instruments
}

func (p *Provider) ensureRunning() error {
	if !p.started.Load() || p.ctx == nil || p.ctx.Err() != nil {
		return errors.New("okx provider not started")
	}
	return nil
}

func (p *Provider) refreshInstruments(ctx context.Context) error {
	requestCtx, cancel := context.WithTimeout(ctx, p.opts.httpTimeoutDuration())
	defer cancel()
	list, metas, err := p.fetchInstruments(requestCtx)
	if err != nil {
		return err
	}
	catalog := provider.NewInstrumentCatalog(list)
	p.instrumentsMu.Lock()
	p.instruments = catalog
	p.metas = metas
	p.instIDToSym = make(map[string]string, len(metas))
	for symbol, meta := range metas {
		p.instIDToSym[strings.ToUpper(meta.instID)] = symbol
	}
	p.instrumentsMu.Unlock()
	return nil
}

func (p *Provider) instrumentRefreshLoop() {
	// The dispatcher starts after the factory returns, so initial catalog
	// publication cannot block the synchronous startup path.
	p.publishInstrumentUpdates()
	ticker := time.NewTicker(p.opts.instrumentRefreshDuration())
	defer ticker.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-ticker.C:
			if err := p.refreshInstruments(p.ctx); err != nil {
				p.reportError(fmt.Errorf("refresh instruments: %w", err))
				continue
			}
			p.publishInstrumentUpdates()
		}
	}
}

func (p *Provider) publishInstrumentUpdates() {
	for _, inst := range p.Catalog().List() {
		if p.ctx.Err() != nil {
			return
		}
		payload := schema.InstrumentUpdatePayload{Instrument: inst}
		p.publisher.PublishInstrumentUpdate(p.ctx, inst.Symbol, payload)
	}
}

func (p *Provider) startExtensionEmitter() {
	if p == nil || p.publisher == nil {
		return
	}
	ctx := p.ctx
	if ctx == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(extensionHeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				symbol := fmt.Sprintf("%s-extension", strings.ToUpper(strings.TrimSpace(p.name)))
				payload := map[string]any{
					"kind":      "extension_heartbeat",
					"provider":  p.name,
					"emittedAt": now.UTC().Format(time.RFC3339Nano),
				}
				p.publisher.PublishExtension(ctx, symbol, payload)
			}
		}
	}()
}

func (p *Provider) reportError(err error) {
	if err == nil {
		return
	}
	p.publisher.ReportError(err)
}

func (p *Provider) changeStreams(op, channel string, instruments []string) error {
	if len(instruments) == 0 {
		return nil
	}
	p.wsMu.Lock()
	defer p.wsMu.Unlock()
	if p.ws == nil && op == "unsubscribe" {
		return nil
	}
	if err := p.ensureWSLocked(); err != nil {
		return err
	}
	args := make([]wsArgument, 0, len(instruments))
	for _, symbol := range instruments {
		meta, ok := p.metaForInstrument(symbol)
		if !ok {
			return fmt.Errorf("okx: instrument %s not found", symbol)
		}
		args = append(args, wsArgument{Channel: channel, InstID: meta.instID, InstType: ""})
	}
	if channel == "books" && op == "subscribe" {
		for _, symbol := range instruments {
			p.ensureOrderBookHandle(symbol)
		}
	}
	if err := p.ws.changeSubscriptions(op, args); err != nil {
		return err
	}
	feed := map[string]schema.EventType{"books": schema.EventTypeBookSnapshot, "trades": schema.EventTypeTrade, "tickers": schema.EventTypeTicker}
	p.publisher.Streams.Select(feed[channel], instruments, op == "subscribe")
	if channel == "books" && op == "unsubscribe" {
		p.bookMu.Lock()
		for _, symbol := range instruments {
			if h := p.bookHandles[symbol]; h != nil {
				h.mu.Lock()
				h.generation++
				h.detached = true
				if h.cancel != nil {
					h.cancel()
				}
				h.mu.Unlock()
				delete(p.bookHandles, symbol)
			}
		}
		p.bookMu.Unlock()
	}
	return nil
}

func (p *Provider) ensureOrderBookHandle(symbol string) {
	p.bookMu.Lock()
	_, ok := p.bookHandles[symbol]
	if !ok {
		handle := &bookHandle{
			assembler:  shared.NewOrderBookAssembler(0), // No depth limit, assembler handles diffs
			mu:         sync.Mutex{},
			seeded:     false,
			lastSeq:    0,
			lastCRC:    0,
			resyncing:  false,
			generation: 0,
			detached:   false,
			cancel:     nil,
		}
		p.bookHandles[symbol] = handle
	}
	p.bookMu.Unlock()
}

func (p *Provider) ensureWSLocked() error {
	if p.ws != nil {
		return nil
	}
	baseURL := p.opts.websocketURL()
	if strings.TrimSpace(baseURL) == "" {
		return errors.New("okx: websocket url not configured")
	}
	manager := newWSManager(p.ctx, baseURL, p.handleWSMessage, p.reportError)
	manager.connection = func(up bool) {
		p.publisher.Streams.Connect(up, schema.EventTypeTrade, schema.EventTypeTicker, schema.EventTypeBookSnapshot)
		if up {
			return
		}
		p.bookMu.Lock()
		defer p.bookMu.Unlock()
		for _, h := range p.bookHandles {
			h.mu.Lock()
			h.generation++
			h.resyncing, h.seeded = false, false
			if h.cancel != nil {
				h.cancel()
				h.cancel = nil
			}
			h.mu.Unlock()
		}
	}
	if err := manager.start(); err != nil {
		return fmt.Errorf("start ws manager: %w", err)
	}
	p.ws = manager
	return nil
}

func (p *Provider) handleWSMessage(envelope wsEnvelope) error {
	channel := strings.ToLower(strings.TrimSpace(envelope.Arg.Channel))
	switch channel {
	case "trades":
		return p.handleTrades(envelope)
	case "tickers":
		return p.handleTickers(envelope)
	case "books":
		return p.handleBooks(envelope)
	default:
		return nil
	}
}

func (p *Provider) handleTrades(envelope wsEnvelope) error {
	for _, raw := range envelope.Data {
		var evt tradeEvent
		if err := json.Unmarshal(raw, &evt); err != nil {
			return fmt.Errorf("decode trade event: %w", err)
		}
		instID := strings.TrimSpace(evt.InstID)
		if instID == "" {
			instID = strings.TrimSpace(envelope.Arg.InstID)
		}
		if instID == "" {
			continue
		}
		symbol, ok := p.symbolForInstID(instID)
		if !ok {
			continue
		}
		side := schema.TradeSideBuy
		switch strings.ToLower(strings.TrimSpace(evt.Side)) {
		case "sell":
			side = schema.TradeSideSell
		case "buy":
			side = schema.TradeSideBuy
		default:
		}
		payload := schema.TradePayload{
			TradeID:   strings.TrimSpace(evt.TradeID),
			Side:      side,
			Price:     strings.TrimSpace(evt.Price),
			Quantity:  strings.TrimSpace(evt.Quantity),
			Timestamp: parseMilliTimestamp(evt.Timestamp),
		}
		p.publisher.PublishTrade(p.ctx, symbol, payload)
	}
	return nil
}

func (p *Provider) handleTickers(envelope wsEnvelope) error {
	for _, raw := range envelope.Data {
		var evt tickerEvent
		if err := json.Unmarshal(raw, &evt); err != nil {
			return fmt.Errorf("decode ticker event: %w", err)
		}
		instID := strings.TrimSpace(evt.InstID)
		if instID == "" {
			instID = strings.TrimSpace(envelope.Arg.InstID)
		}
		if instID == "" {
			continue
		}
		symbol, ok := p.symbolForInstID(instID)
		if !ok {
			continue
		}
		payload := schema.TickerPayload{
			LastPrice: strings.TrimSpace(evt.Last),
			BidPrice:  strings.TrimSpace(evt.Bid),
			AskPrice:  strings.TrimSpace(evt.Ask),
			Volume24h: strings.TrimSpace(evt.Volume24h),
			Timestamp: parseMilliTimestamp(evt.Timestamp),
		}
		p.publisher.PublishTicker(p.ctx, symbol, payload)
	}
	return nil
}

func (p *Provider) handleBooks(envelope wsEnvelope) error {
	action := strings.ToLower(strings.TrimSpace(envelope.Action))

	for _, raw := range envelope.Data {
		var evt bookEvent
		if err := json.Unmarshal(raw, &evt); err != nil {
			return fmt.Errorf("decode book event: %w", err)
		}
		instID := strings.TrimSpace(evt.InstID)
		if instID == "" {
			instID = strings.TrimSpace(envelope.Arg.InstID)
		}
		if instID == "" {
			continue
		}
		symbol, ok := p.symbolForInstID(instID)
		if !ok {
			continue
		}
		meta, ok := p.metaForInstrument(symbol)
		if !ok {
			continue
		}
		p.bookMu.Lock()
		handle := p.bookHandles[symbol]
		p.bookMu.Unlock()
		if handle == nil {
			continue
		}

		seq, err := strconv.ParseUint(evt.SeqID.String(), 10, 64)
		if err != nil {
			return fmt.Errorf("okx book %s sequence: %w", symbol, err)
		}
		prev, err := strconv.ParseInt(evt.PrevSeqID.String(), 10, 64)
		if err != nil {
			return fmt.Errorf("okx book %s previous sequence: %w", symbol, err)
		}
		ts := parseMilliTimestamp(evt.Timestamp)
		if action == "snapshot" || prev == -1 {
			snapshot := schema.BookSnapshotPayload{
				Bids: convertPriceLevels(evt.Bids), Asks: convertPriceLevels(evt.Asks),
				Checksum: "", LastUpdate: ts, FirstUpdateID: seq, FinalUpdateID: seq,
			}
			handle.mu.Lock()
			if handle.detached {
				handle.mu.Unlock()
				continue
			}
			handle.generation++
			if handle.cancel != nil {
				handle.cancel()
				handle.cancel = nil
			}
			handle.resyncing = false
			err := p.installBookLocked(symbol, handle, snapshot, evt.Checksum)
			handle.mu.Unlock()
			if err != nil {
				return err
			}
			continue
		}
		if prev < 0 {
			return fmt.Errorf("okx book %s invalid previous sequence %d", symbol, prev)
		}
		previous := uint64(prev)
		diff := shared.OrderBookDiff{
			PreviousID: &previous, SequenceID: seq, Bids: convertDiffLevels(evt.Bids),
			Asks: convertDiffLevels(evt.Asks), Timestamp: ts,
		}
		handle.mu.Lock()
		if handle.resyncing || handle.detached {
			handle.mu.Unlock()
			continue
		}
		if !handle.seeded || handle.lastSeq != previous {
			p.resyncLocked(symbol, meta, handle, fmt.Sprintf("expected previous sequence %d, received %d", handle.lastSeq, previous))
			handle.mu.Unlock()
			continue
		}
		payload, applied, err := handle.assembler.ApplyDiff(diff)
		if err != nil {
			p.resyncLocked(symbol, meta, handle, err.Error())
		} else if applied {
			checksum := computeOKXChecksum(payload)
			if evt.Checksum != 0 && checksum != evt.Checksum {
				p.resyncLocked(symbol, meta, handle, "diff checksum mismatch")
			} else {
				payload.Checksum = strconv.FormatInt(int64(checksum), 10)
				if previous < seq {
					payload.FirstUpdateID = previous + 1
				}
				handle.lastSeq = seq
				handle.lastCRC = checksum
				p.publisher.PublishBookSnapshot(p.ctx, symbol, payload)
			}
		}
		handle.mu.Unlock()
	}
	return nil
}

// Validate and seed before publishing: the recipient owns the level slices.
func (p *Provider) installBookLocked(symbol string, handle *bookHandle, snapshot schema.BookSnapshotPayload, expected int32) error {
	p.publisher.Streams.Gap(schema.EventTypeBookSnapshot, symbol)
	handle.seeded = false
	checksum := computeOKXChecksum(snapshot)
	if expected != 0 && expected != checksum {
		return fmt.Errorf("okx orderbook snapshot checksum mismatch for %s: got %d want %d", symbol, checksum, expected)
	}
	payload, err := handle.assembler.ApplySnapshot(snapshot.FinalUpdateID, snapshot)
	if err != nil {
		return fmt.Errorf("initialize orderbook %s: %w", symbol, err)
	}
	payload.Checksum = strconv.FormatInt(int64(checksum), 10)
	handle.lastSeq = payload.FinalUpdateID
	handle.lastCRC = checksum
	handle.seeded = true
	p.publisher.PublishBookSnapshot(p.ctx, symbol, payload)
	return nil
}

func (p *Provider) resyncLocked(symbol string, meta symbolMeta, handle *bookHandle, reason string) {
	p.publisher.Streams.Gap(schema.EventTypeBookSnapshot, symbol)
	handle.seeded = false
	handle.resyncing = true
	handle.generation++
	generation := handle.generation
	ctx, cancel := context.WithCancel(p.ctx)
	handle.cancel = cancel
	go func() {
		defer cancel()
		snapshot, expected, err := p.fetchOrderBookSnapshot(ctx, meta.instID)
		handle.mu.Lock()
		defer handle.mu.Unlock()
		// A fresh WebSocket snapshot supersedes this in-flight request.
		if handle.generation != generation {
			return
		}
		handle.resyncing = false
		if err == nil {
			err = p.installBookLocked(symbol, handle, snapshot, expected)
		}
		if err != nil {
			p.reportError(fmt.Errorf("resync okx orderbook %s (%s): %w", symbol, reason, err))
		}
	}()
}

func computeOKXChecksum(snapshot schema.BookSnapshotPayload) int32 {
	const depthLimit = 25
	var builder strings.Builder
	appendPart := func(price, qty string) {
		price = strings.TrimSpace(price)
		qty = strings.TrimSpace(qty)
		if price == "" || qty == "" {
			return
		}
		if builder.Len() > 0 {
			builder.WriteByte(':')
		}
		builder.WriteString(price)
		builder.WriteByte(':')
		builder.WriteString(qty)
	}

	for i := 0; i < depthLimit; i++ {
		if i < len(snapshot.Bids) {
			appendPart(snapshot.Bids[i].Price, snapshot.Bids[i].Quantity)
		}
		if i < len(snapshot.Asks) {
			appendPart(snapshot.Asks[i].Price, snapshot.Asks[i].Quantity)
		}
	}
	if builder.Len() == 0 {
		return 0
	}
	rawCRC := crc32.ChecksumIEEE([]byte(builder.String()))
	return int32(rawCRC) // #nosec G115 -- OKX requires signed CRC32 representation
}

func (p *Provider) metaForInstrument(symbol string) (symbolMeta, bool) {
	p.instrumentsMu.RLock()
	defer p.instrumentsMu.RUnlock()
	meta, ok := p.metas[strings.ToUpper(strings.TrimSpace(symbol))]
	return meta, ok
}

func (p *Provider) symbolForInstID(instID string) (string, bool) {
	p.instrumentsMu.RLock()
	defer p.instrumentsMu.RUnlock()
	symbol, ok := p.instIDToSym[strings.ToUpper(strings.TrimSpace(instID))]
	return symbol, ok
}

func convertDiffLevels(levels [][]string) []schema.PriceLevel {
	if len(levels) == 0 {
		return nil
	}
	out := make([]schema.PriceLevel, 0, len(levels))
	for _, level := range levels {
		if len(level) < 2 {
			continue
		}
		price := strings.TrimSpace(level[0])
		qty := strings.TrimSpace(level[1])
		if price == "" {
			continue
		}
		out = append(out, schema.PriceLevel{Price: price, Quantity: qty})
	}
	return out
}

type tradeEvent struct {
	InstID    string `json:"instId"`
	TradeID   string `json:"tradeId"`
	Price     string `json:"px"`
	Quantity  string `json:"sz"`
	Side      string `json:"side"`
	Timestamp string `json:"ts"`
}

type tickerEvent struct {
	InstID    string `json:"instId"`
	Last      string `json:"last"`
	Bid       string `json:"bidPx"`
	Ask       string `json:"askPx"`
	Volume24h string `json:"vol24h"`
	Timestamp string `json:"ts"`
}

type bookEvent struct {
	InstID    string      `json:"instId"`
	Asks      [][]string  `json:"asks"`
	Bids      [][]string  `json:"bids"`
	SeqID     json.Number `json:"seqId"`
	PrevSeqID json.Number `json:"prevSeqId"`
	Checksum  int32       `json:"checksum"`
	Timestamp string      `json:"ts"`
}

func (p *Provider) hasTradingCredentials() bool {
	return strings.TrimSpace(p.opts.Config.APIKey) != "" &&
		strings.TrimSpace(p.opts.Config.APISecret) != "" &&
		strings.TrimSpace(p.opts.Config.Passphrase) != ""
}

func (p *Provider) startUserDataStream() {
	manager := newWSManager(p.ctx, p.opts.privateWebsocketURL(), p.handlePrivateWSMessage, p.reportError)
	defer manager.stop()
	manager.login = p.generateLoginRequest
	manager.connection = func(up bool) {
		if !up {
			p.publisher.Streams.Account(false)
		}
	}
	manager.onConnected = func() {
		if err := p.publishBalanceSnapshot(p.ctx); err != nil {
			p.reportError(fmt.Errorf("okx balance snapshot: %w", err))
		}
		p.publisher.Streams.Account(true)
	}
	for _, arg := range []wsArgument{
		{Channel: "orders", InstType: "SPOT", InstID: ""},
		{Channel: "account", InstType: "", InstID: ""},
	} {
		manager.subscriptions[arg.key()] = arg
	}
	if err := manager.connectLoop(); err != nil && !errors.Is(err, context.Canceled) {
		p.reportError(fmt.Errorf("okx private stream: %w", err))
	}
}

func (p *Provider) generateLoginRequest() wsLoginRequest {
	timestamp := strconv.FormatInt(p.clock().UTC().Unix(), 10)
	message := timestamp + "GET" + "/users/self/verify"

	mac := hmac.New(sha256.New, []byte(p.opts.Config.APISecret))
	mac.Write([]byte(message))
	signature := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	return wsLoginRequest{
		Op: "login",
		Args: []wsLoginArg{
			{
				APIKey:     p.opts.Config.APIKey,
				Passphrase: p.opts.Config.Passphrase,
				Timestamp:  timestamp,
				Sign:       signature,
			},
		},
	}

}

type wsLoginRequest struct {
	Op   string       `json:"op"`
	Args []wsLoginArg `json:"args"`
}

type wsLoginArg struct {
	APIKey     string `json:"apiKey"`
	Passphrase string `json:"passphrase"`
	Timestamp  string `json:"timestamp"`
	Sign       string `json:"sign"`
}

func (p *Provider) handlePrivateWSMessage(envelope wsEnvelope) error {
	channel := strings.ToLower(strings.TrimSpace(envelope.Arg.Channel))

	switch channel {
	case "orders":
		return p.handleOrders(envelope)
	case "account":
		if err := p.handleAccount(envelope); !errors.Is(err, errIncompleteBalance) {
			return err
		}
		p.reportError(errIncompleteBalance)
		return nil
	default:
		return nil
	}
}

func (p *Provider) handleOrders(envelope wsEnvelope) error {
	for _, raw := range envelope.Data {
		var order orderUpdateEvent
		if err := json.Unmarshal(raw, &order); err != nil {
			return fmt.Errorf("decode order event: %w", err)
		}

		symbol, ok := p.symbolForInstID(order.InstID)
		if !ok {
			continue
		}

		payload, ok := order.report()
		if !ok {
			continue
		}
		p.publisher.PublishExecReport(p.ctx, symbol, payload)
	}
	return nil
}

var errIncompleteBalance = errors.New("okx: incomplete account balance")

func (p *Provider) handleAccount(envelope wsEnvelope) error {
	var incomplete error
	for _, raw := range envelope.Data {
		var account accountDetail
		if err := json.Unmarshal(raw, &account); err != nil {
			return fmt.Errorf("decode account event: %w", err)
		}
		if err := p.publishBalances(account); err != nil {
			incomplete = err
		}
	}
	return incomplete
}

// The currency update can predate the aggregate account message. Both
// REST and the account channel use the same source-time and amount rules.
func (p *Provider) publishBalances(account accountDetail) error {
	var failure error
	for _, row := range account.Details {
		asset := strings.ToUpper(strings.TrimSpace(row.Ccy))
		amount, available := strings.TrimSpace(row.CashBal), strings.TrimSpace(row.AvailBal)
		_, cashErr := decimal.NewFromString(amount)
		_, availableErr := decimal.NewFromString(available)
		ts := row.UTime
		if ts == "" {
			ts = account.UTime
		}
		at := parseMilliTimestamp(ts)
		if asset == "" || cashErr != nil || availableErr != nil || at.UnixMilli() <= 0 {
			failure = errIncompleteBalance
			continue
		}
		p.publisher.PublishBalanceUpdate(p.ctx, asset, schema.BalanceUpdatePayload{
			Currency: asset, Available: available, Total: amount, Timestamp: at,
		})
	}
	return failure
}

func (p *Provider) publishBalanceSnapshot(ctx context.Context) error {
	if !p.hasTradingCredentials() {
		return nil
	}
	var balances []accountDetail
	if _, err := p.accountClient().call(ctx, http.MethodGet, "/account/balance", nil, nil, &balances); err != nil || len(balances) != 1 || balances[0].Details == nil {
		return errors.New("okx: account snapshot unavailable")
	}
	return p.publishBalances(balances[0])
}

type orderUpdateEvent struct {
	LastSize    string `json:"fillSz"`
	Mode        string `json:"tdMode"`
	Target      string `json:"tgtCcy"`
	Quote       string `json:"tradeQuoteCcy"`
	LastFee     string `json:"fillFee"`
	FeeCurrency string `json:"fillFeeCcy"`
	InstID      string `json:"instId"`
	OrdID       string `json:"ordId"`
	ClOrdID     string `json:"clOrdId"`
	Px          string `json:"px"`
	Sz          string `json:"sz"`
	OrdType     string `json:"ordType"`
	Side        string `json:"side"`
	State       string `json:"state"`
	AccFillSz   string `json:"accFillSz"`
	AvgPx       string `json:"avgPx"`
	UTime       string `json:"uTime"`
}

func mapOrderState(state string) schema.ExecReportState {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "live":
		return schema.ExecReportStateACK
	case "partially_filled":
		return schema.ExecReportStatePARTIAL
	case "filled":
		return schema.ExecReportStateFILLED
	case "canceled":
		return schema.ExecReportStateCANCELLED
	default:
		return ""
	}
}

func mapOrderType(ordType string) schema.OrderType {
	switch strings.ToLower(strings.TrimSpace(ordType)) {
	case "market":
		return schema.OrderTypeMarket
	case "limit":
		return schema.OrderTypeLimit
	default:
		return ""
	}
}
