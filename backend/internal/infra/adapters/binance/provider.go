package binance

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/goccy/go-json"
	"github.com/shopspring/decimal"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/spot"
	"github.com/coachpo/meltica/internal/infra/adapters/shared"
	"github.com/coachpo/meltica/internal/infra/pool"
	"github.com/coachpo/meltica/internal/infra/telemetry"
)

const extensionHeartbeatInterval = 30 * time.Second

// Provider implements the Binance spot market adapter.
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
	metrics   *providerMetrics

	instrumentsMu sync.RWMutex
	instruments   provider.InstrumentCatalog
	symbols       map[string]symbolMeta // canonical symbol -> meta
	restToCanon   map[string]string     // REST symbol -> canonical

	tradeMu      sync.Mutex
	tradeManager *streamManager

	tickerMu      sync.Mutex
	tickerManager *streamManager

	bookMu      sync.Mutex
	bookManager *streamManager
	bookHandles map[string]*bookHandle

	userStreamMu     sync.Mutex
	userStreamCancel context.CancelFunc
	userStreamWG     sync.WaitGroup

	balanceSession string
	balanceMu      sync.Mutex
	balances       map[string]balanceSnapshot
}

// NewProvider constructs a Binance provider instance.
func NewProvider(opts Options) *Provider {
	opts = withDefaults(opts)
	p := &Provider{
		name:             opts.Config.Name,
		opts:             opts,
		pools:            opts.Pools,
		clock:            time.Now,
		client:           shared.AccountHTTP(opts.httpTimeoutDuration()),
		events:           make(chan *schema.Event, 2048),
		errs:             make(chan error, 32),
		ctx:              nil,
		cancel:           nil,
		started:          atomic.Bool{},
		publisher:        nil,
		metrics:          nil,
		instrumentsMu:    sync.RWMutex{},
		instruments:      provider.InstrumentCatalog{},
		symbols:          make(map[string]symbolMeta),
		restToCanon:      make(map[string]string),
		tradeMu:          sync.Mutex{},
		tradeManager:     nil,
		tickerMu:         sync.Mutex{},
		tickerManager:    nil,
		bookMu:           sync.Mutex{},
		bookManager:      nil,
		bookHandles:      make(map[string]*bookHandle),
		userStreamMu:     sync.Mutex{},
		userStreamCancel: nil,
		userStreamWG:     sync.WaitGroup{},
		balanceMu:        sync.Mutex{},
		balanceSession:   "", balances: make(map[string]balanceSnapshot),
	}
	if p.pools == nil {
		log.Printf("binance/provider: Pools not injected; provider cannot start without shared PoolManager")
		panic("binance/provider: nil PoolManager in options")
	}
	p.publisher = shared.NewPublisher(p.name, p.events, p.errs, p.pools, p.clock)
	p.metrics = newProviderMetrics(p)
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
		return errors.New("binance provider requires context")
	}
	if !p.started.CompareAndSwap(false, true) {
		return errors.New("binance provider already started")
	}
	runCtx, cancel := context.WithCancel(ctx)
	p.ctx = runCtx
	p.cancel = cancel

	if err := p.refreshInstruments(runCtx); err != nil {
		p.started.Store(false)
		cancel()
		return fmt.Errorf("seed instruments: %w", err)
	}

	// Initialize stream managers for live subscribe/unsubscribe
	if err := p.initStreamManagers(runCtx); err != nil {
		p.started.Store(false)
		cancel()
		p.publisher.Close()
		p.stopAllStreams()
		return fmt.Errorf("init stream managers: %w", err)
	}

	go p.instrumentRefreshLoop()
	if p.hasTradingCredentials() {
		p.startUserDataStream()
	} else if strings.TrimSpace(p.opts.Config.APIKey) == "" {
		log.Printf("binance/provider: API key not configured; private subscriptions (balances, execution reports) need API key and secret for %s", p.name)
	} else if strings.TrimSpace(p.opts.Config.APISecret) == "" {
		log.Printf("binance/provider: API secret not configured; private subscriptions (balances, execution reports) require both API key and secret for %s", p.name)
	}

	p.startExtensionEmitter()

	go func() {
		<-runCtx.Done()
		p.stopAllStreams()
		p.publisher.Close()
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

// SubscribeRoute activates streaming for the specified route.
func (p *Provider) SubscribeRoute(route dispatcher.Route) error {
	if err := p.ensureRunning(); err != nil {
		return err
	}
	instruments := route.Instruments()
	switch route.Type {
	case schema.RouteTypeTrade:
		return p.configureTradeStreams(instruments)
	case schema.RouteTypeTicker:
		return p.configureTickerStreams(instruments)
	case schema.RouteTypeOrderbookSnapshot:
		return p.configureOrderBookStreams(instruments)
	case schema.RouteTypeAccountBalance,
		schema.RouteTypeExecutionReport:
		if schema.RouteRequiresAuthentication(route.Type) && !p.hasTradingCredentials() {
			if strings.TrimSpace(p.opts.Config.APIKey) == "" {
				log.Printf("binance/provider: skipped %s subscription for %s because API key is not configured", route.Type, p.name)
			} else if strings.TrimSpace(p.opts.Config.APISecret) == "" {
				log.Printf("binance/provider: skipped %s subscription for %s because API secret is not configured (requires API key and secret)", route.Type, p.name)
			} else {
				log.Printf("binance/provider: skipped %s subscription for %s because API credentials are incomplete", route.Type, p.name)
			}
		}
		return nil
	case schema.RouteTypeKlineSummary,
		schema.RouteTypeInstrumentUpdate,
		schema.RouteTypeRiskControl,
		schema.RouteTypeExtension:
		return nil
	default:
		// Unsupported routes are acknowledged but inert.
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
		return p.unsubscribeTradeStreams(instruments)
	case schema.RouteTypeTicker:
		return p.unsubscribeTickerStreams(instruments)
	case schema.RouteTypeOrderbookSnapshot:
		return p.unsubscribeOrderBookStreams(instruments)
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

func (p *Provider) ensureRunning() error {
	if !p.started.Load() || p.ctx == nil || p.ctx.Err() != nil {
		return errors.New("binance provider not started")
	}
	return nil
}

func (p *Provider) refreshInstruments(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, p.opts.httpTimeoutDuration())
	defer cancel()
	list, metas, err := p.fetchExchangeInfo(ctx)
	if err != nil {
		return err
	}
	catalog := provider.NewInstrumentCatalog(list)
	p.instrumentsMu.Lock()
	p.instruments = catalog
	p.symbols = metas
	p.restToCanon = make(map[string]string, len(metas))
	for canonical, meta := range metas {
		p.restToCanon[meta.rest] = canonical
	}
	p.instrumentsMu.Unlock()
	return nil
}

func (p *Provider) instrumentRefreshLoop() {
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
		if p.metrics != nil {
			p.metrics.recordEvent(p.ctx, telemetry.EventTypeInstrumentUpdate, inst.Symbol)
		}
	}
}

func (p *Provider) metaForInstrument(symbol string) (symbolMeta, bool) {
	normalized := strings.ToUpper(strings.TrimSpace(symbol))
	p.instrumentsMu.RLock()
	defer p.instrumentsMu.RUnlock()
	meta, ok := p.symbols[normalized]
	return meta, ok
}

func (p *Provider) configureTradeStreams(instruments []string) error {
	p.tradeMu.Lock()
	defer p.tradeMu.Unlock()

	if p.tradeManager == nil {
		return errors.New("trade stream manager not initialized")
	}

	streams := make([]string, 0, len(instruments))
	for _, inst := range instruments {
		meta, ok := p.metaForInstrument(inst)
		if !ok {
			p.reportError(fmt.Errorf("trade stream instrument not found: %s", inst))
			continue
		}
		streams = append(streams, meta.stream+"@trade")
	}

	if len(streams) > 0 {
		if err := p.tradeManager.subscribe(streams); err != nil {
			return err
		}
		p.publisher.Streams.Select(schema.EventTypeTrade, instruments, true)
		return nil
	}
	return nil
}

func (p *Provider) unsubscribeTradeStreams(instruments []string) error {
	p.tradeMu.Lock()
	defer p.tradeMu.Unlock()

	if p.tradeManager == nil {
		return nil
	}

	streams := make([]string, 0, len(instruments))
	for _, inst := range instruments {
		meta, ok := p.metaForInstrument(inst)
		if !ok {
			continue
		}
		streams = append(streams, meta.stream+"@trade")
	}

	if len(streams) == 0 {
		return nil
	}

	if err := p.tradeManager.unsubscribe(streams); err != nil {
		return err
	}
	p.publisher.Streams.Select(schema.EventTypeTrade, instruments, false)
	return nil
}

func (p *Provider) configureTickerStreams(instruments []string) error {
	p.tickerMu.Lock()
	defer p.tickerMu.Unlock()

	if p.tickerManager == nil {
		return errors.New("ticker stream manager not initialized")
	}

	streams := make([]string, 0, len(instruments))
	for _, inst := range instruments {
		meta, ok := p.metaForInstrument(inst)
		if !ok {
			p.reportError(fmt.Errorf("ticker stream instrument not found: %s", inst))
			continue
		}
		streams = append(streams, meta.stream+"@ticker")
	}

	if len(streams) > 0 {
		if err := p.tickerManager.subscribe(streams); err != nil {
			return err
		}
		p.publisher.Streams.Select(schema.EventTypeTicker, instruments, true)
		return nil
	}
	return nil
}

func (p *Provider) unsubscribeTickerStreams(instruments []string) error {
	p.tickerMu.Lock()
	defer p.tickerMu.Unlock()

	if p.tickerManager == nil {
		return nil
	}

	streams := make([]string, 0, len(instruments))
	for _, inst := range instruments {
		meta, ok := p.metaForInstrument(inst)
		if !ok {
			continue
		}
		streams = append(streams, meta.stream+"@ticker")
	}

	if len(streams) == 0 {
		return nil
	}

	if err := p.tickerManager.unsubscribe(streams); err != nil {
		return err
	}
	p.publisher.Streams.Select(schema.EventTypeTicker, instruments, false)
	return nil
}

func (p *Provider) configureOrderBookStreams(instruments []string) error {
	p.bookMu.Lock()
	defer p.bookMu.Unlock()

	if p.bookManager == nil {
		return errors.New("orderbook stream manager not initialized")
	}

	streams := make([]string, 0, len(instruments))
	for _, inst := range instruments {
		meta, ok := p.metaForInstrument(inst)
		if !ok {
			p.reportError(fmt.Errorf("orderbook stream instrument not found: %s", inst))
			continue
		}

		// Create book handle if not exists
		if _, exists := p.bookHandles[meta.canonical]; !exists {
			p.bookHandles[meta.canonical] = newBookHandle(p.ctx, p.opts.Config.SnapshotDepth)
		}

		streams = append(streams, meta.stream+"@depth@100ms")
	}

	if len(streams) > 0 {
		if err := p.bookManager.subscribe(streams); err != nil {
			return err
		}
		p.publisher.Streams.Select(schema.EventTypeBookSnapshot, instruments, true)
		return nil
	}
	return nil
}

func (p *Provider) unsubscribeOrderBookStreams(instruments []string) error {
	p.bookMu.Lock()
	defer p.bookMu.Unlock()

	if p.bookManager == nil {
		return nil
	}

	streams := make([]string, 0, len(instruments))
	for _, inst := range instruments {
		meta, ok := p.metaForInstrument(inst)
		if !ok {
			continue
		}
		streams = append(streams, meta.stream+"@depth@100ms")
	}

	if len(streams) == 0 {
		return nil
	}

	if err := p.bookManager.unsubscribe(streams); err != nil {
		return err
	}
	p.publisher.Streams.Select(schema.EventTypeBookSnapshot, instruments, false)
	for _, inst := range instruments {
		if handle := p.bookHandles[inst]; handle != nil {
			handle.cancel()
			delete(p.bookHandles, inst)
		}
	}
	return nil
}

func (p *Provider) stopAllStreams() {
	if p.tradeManager != nil {
		p.tradeManager.stop()
	}
	if p.tickerManager != nil {
		p.tickerManager.stop()
	}
	if p.bookManager != nil {
		p.bookManager.stop()
	}
	p.stopUserDataStream()
}

func (p *Provider) initStreamManagers(ctx context.Context) error {
	baseURL := p.opts.websocketURL()

	// Trade stream handler
	tradeHandler := func(data []byte) error {
		var event tradeMessage
		if err := json.Unmarshal(data, &event); err != nil {
			return fmt.Errorf("decode trade message: %w", err)
		}
		meta, ok := p.metaForRESTSymbol(event.Symbol)
		if !ok {
			return nil // Ignore unknown symbols
		}
		payload := schema.TradePayload{
			TradeID:   fmt.Sprintf("%s-%d", meta.canonical, event.TradeID),
			Side:      tradeSideFromAggressor(event.IsBuyerMaker),
			Price:     event.Price,
			Quantity:  event.Quantity,
			Timestamp: time.UnixMilli(event.TradeTime.Int64()).UTC(),
		}
		p.publisher.PublishTrade(p.ctx, meta.canonical, payload)
		if p.metrics != nil {
			p.metrics.recordEvent(p.ctx, telemetry.EventTypeTrade, meta.canonical)
		}
		return nil
	}

	// Ticker stream handler
	tickerHandler := func(data []byte) error {
		var event tickerMessage
		if err := json.Unmarshal(data, &event); err != nil {
			return fmt.Errorf("decode ticker message: %w", err)
		}
		meta, ok := p.metaForRESTSymbol(event.Symbol)
		if !ok {
			return nil // Ignore unknown symbols
		}
		payload := schema.TickerPayload{
			LastPrice: event.LastPrice,
			BidPrice:  event.BidPrice,
			AskPrice:  event.AskPrice,
			Volume24h: event.Volume,
			Timestamp: time.UnixMilli(event.EventTime.Int64()).UTC(),
		}
		p.publisher.PublishTicker(p.ctx, meta.canonical, payload)
		if p.metrics != nil {
			p.metrics.recordEvent(p.ctx, telemetry.EventTypeTicker, meta.canonical)
		}
		return nil
	}

	// Orderbook stream handler
	bookHandler := func(data []byte) error {
		var diff depthDiffMessage
		if err := json.Unmarshal(data, &diff); err != nil {
			return fmt.Errorf("decode depth message: %w", err)
		}
		meta, ok := p.metaForRESTSymbol(diff.Symbol)
		if !ok {
			return nil // Ignore unknown symbols
		}

		p.bookMu.Lock()
		handle := p.bookHandles[meta.canonical]
		p.bookMu.Unlock()
		if handle == nil {
			return nil
		}
		return p.handleDepth(meta, handle, diff)
	}

	// Create stream managers
	p.tradeManager = newStreamManager(ctx, baseURL, tradeHandler, p.reportError, "trade", p.name)
	p.tradeManager.connection = func(up bool) {
		p.publisher.Streams.Connect(up, schema.EventTypeTrade)
	}
	if err := p.tradeManager.start(); err != nil {
		return fmt.Errorf("start trade manager: %w", err)
	}

	p.tickerManager = newStreamManager(ctx, baseURL, tickerHandler, p.reportError, "ticker", p.name)
	p.tickerManager.connection = func(up bool) {
		p.publisher.Streams.Connect(up, schema.EventTypeTicker)
	}
	if err := p.tickerManager.start(); err != nil {
		return fmt.Errorf("start ticker manager: %w", err)
	}

	p.bookManager = newStreamManager(ctx, baseURL, bookHandler, p.reportError, "orderbook", p.name)
	p.bookManager.connection = func(up bool) {
		p.publisher.Streams.Connect(up, schema.EventTypeBookSnapshot)
		if !up {
			p.bookMu.Lock()
			for symbol, current := range p.bookHandles {
				current.cancel()
				p.bookHandles[symbol] = newBookHandle(p.ctx, p.opts.Config.SnapshotDepth)
			}
			p.bookMu.Unlock()
		}
	}
	if err := p.bookManager.start(); err != nil {
		return fmt.Errorf("start book manager: %w", err)
	}

	return nil
}

func (p *Provider) hasTradingCredentials() bool {
	return strings.TrimSpace(p.opts.Config.APIKey) != "" && strings.TrimSpace(p.opts.Config.APISecret) != ""
}

func (p *Provider) startUserDataStream() {
	p.userStreamMu.Lock()
	defer p.userStreamMu.Unlock()
	if p.userStreamCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(p.ctx)
	p.userStreamCancel = cancel
	p.userStreamWG.Add(1)
	go func() {
		defer p.userStreamWG.Done()
		p.runUserDataStream(ctx)
	}()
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

func (p *Provider) stopUserDataStream() {
	p.userStreamMu.Lock()
	cancel := p.userStreamCancel
	p.userStreamCancel = nil
	p.userStreamMu.Unlock()
	if cancel != nil {
		cancel()
		p.userStreamWG.Wait()
	}
}

func (p *Provider) handleUserDataMessage(data []byte) {
	var header userDataEvent
	if err := json.Unmarshal(data, &header); err != nil {
		p.reportError(fmt.Errorf("decode user data header: %w", err))
		return
	}
	switch strings.ToLower(header.EventType) {
	case "outboundaccountposition":
		var event accountPositionEvent
		if err := json.Unmarshal(data, &event); err != nil {
			p.reportError(fmt.Errorf("decode account position: %w", err))
			return
		}
		p.handleAccountPosition(event)
	case "balanceupdate":
		var event balanceDeltaEvent
		if err := json.Unmarshal(data, &event); err != nil {
			p.reportError(fmt.Errorf("decode balance update: %w", err))
			return
		}
		p.handleBalanceDelta(event)
	case "executionreport":
		var event executionReportEvent
		if err := json.Unmarshal(data, &event); err != nil {
			p.reportError(fmt.Errorf("decode execution report: %w", err))
			return
		}
		p.handleExecutionReport(event)
	default:
		// ignore other user data events for now
	}
}

func (p *Provider) handleAccountPosition(event accountPositionEvent) {
	ts := event.UpdatedAt.Int64()
	if ts == 0 {
		ts = event.EventTime.Int64()
	}
	if ts <= 0 {
		return
	}
	timestamp := time.UnixMilli(ts).UTC()
	for _, bal := range event.Balances {
		asset := strings.ToUpper(strings.TrimSpace(bal.Asset))
		if asset == "" {
			continue
		}
		if !p.acceptBalance(asset, bal.Free, bal.Locked, timestamp) {
			p.reportError(errors.New("binance: incomplete account balance"))
		}
	}
}

func (p *Provider) handleBalanceDelta(event balanceDeltaEvent) {
	asset := strings.ToUpper(strings.TrimSpace(event.Asset))
	if asset == "" {
		return
	}
	delta, ok := parseDecimal(event.Delta)
	ts := event.ClearedAt.Int64()
	if ts == 0 {
		ts = event.EventTime.Int64()
	}
	if ts <= 0 {
		return
	}
	timestamp := time.UnixMilli(ts).UTC()
	p.balanceMu.Lock()
	snapshot := p.balances[asset]
	// Buffered deltas at or before a full account snapshot are already
	// included in the absolute balance returned by the exchange.
	if !timestamp.After(snapshot.updatedAt) {
		p.balanceMu.Unlock()
		return
	}
	if !ok || snapshot.invalid || snapshot.updatedAt.IsZero() || snapshot.free.Add(delta).IsNegative() {
		// A delta cannot restore an invalid baseline. It advances the
		// watermark so a delayed position cannot resurrect a stale value.
		p.balances[asset] = balanceSnapshot{invalid: true, updatedAt: timestamp, free: decimal.Zero, locked: decimal.Zero}
		p.balanceMu.Unlock()
		return
	}
	if delta.IsZero() {
		p.balanceMu.Unlock()
		return
	}
	snapshot.free = snapshot.free.Add(delta)
	snapshot.updatedAt = timestamp
	p.balances[asset] = snapshot
	p.balanceMu.Unlock()
	p.emitBalance(asset, snapshot.free, snapshot.locked, timestamp)
}

func (p *Provider) handleExecutionReport(event executionReportEvent) {
	meta, ok := p.metaForRESTSymbol(event.Symbol)
	if !ok {
		return
	}
	side, err := binanceSideFromString(event.Side)
	if err != nil {
		p.reportError(fmt.Errorf("binance exec side: %w", err))
		return
	}
	orderType, err := binanceOrderTypeFromString(event.OrderType)
	if err != nil {
		p.reportError(fmt.Errorf("binance exec order type: %w", err))
		return
	}
	ts := event.TransactionTime.Int64()
	if ts == 0 {
		ts = event.EventTime.Int64()
	}
	if event.OrderID <= 0 || ts <= 0 || event.CumulativeQuantity == "" {
		p.reportError(fmt.Errorf("unverified account report identity or progress"))
		return
	}
	timestamp := time.UnixMilli(ts).UTC()
	clientOrderID := strings.TrimSpace(event.ClientOrderID)
	if event.OrderStatus == "CANCELED" && event.OriginalClientID != "" {
		clientOrderID = event.OriginalClientID
	}
	price := strings.TrimSpace(event.Price)
	if price == "" {
		price = strings.TrimSpace(event.LastExecutedPrice)
	}
	quantity := strings.TrimSpace(event.OriginalQuantity)
	filled := strings.TrimSpace(event.CumulativeQuantity)
	remaining := calculateRemaining(event.OriginalQuantity, event.CumulativeQuantity)
	avgFill := calculateAveragePrice(event.CumulativeQuoteQty, event.CumulativeQuantity)
	commissionAsset := ""
	if event.CommissionAsset != nil {
		commissionAsset = strings.TrimSpace(*event.CommissionAsset)
	}
	rejectReason := strings.TrimSpace(event.OrderRejectReason)
	if binanceStatusToExecState(event.OrderStatus) == "" {
		p.reportError(fmt.Errorf("unrecognized order status"))
		return
	}
	payload := &schema.ExecReportPayload{
		Matches: nil, LastQuantity: event.LastExecutedQty,
		ClientOrderID:    clientOrderID,
		ExchangeOrderID:  strconv.FormatInt(event.OrderID, 10),
		State:            binanceStatusToExecState(event.OrderStatus),
		Side:             side,
		OrderType:        orderType,
		Price:            price,
		Quantity:         quantity,
		FilledQuantity:   filled,
		RemainingQty:     remaining,
		AvgFillPrice:     avgFill,
		CommissionAmount: strings.TrimSpace(event.Commission),
		CommissionAsset:  commissionAsset,
		Timestamp:        timestamp,
		RejectReason:     nil,
	}
	if rejectReason != "" {
		localReason := rejectReason
		payload.RejectReason = &localReason
	}
	p.publisher.PublishExecReport(p.ctx, meta.canonical, *payload)
	if p.metrics != nil {
		tif := strings.ToUpper(strings.TrimSpace(event.TimeInForce))
		state := payload.State
		p.metrics.recordEvent(p.ctx, telemetry.EventTypeExecReport, meta.canonical)
		p.metrics.recordOrder(p.ctx, meta.canonical, side, orderType, tif, state)
		if state == schema.ExecReportStateREJECTED || state == schema.ExecReportStateEXPIRED {
			reason := rejectReason
			if reason == "" && payload.RejectReason != nil {
				reason = *payload.RejectReason
			}
			p.metrics.recordOrderRejection(p.ctx, meta.canonical, string(state), reason)
		}
		latency := time.Since(timestamp)
		if p.clock != nil {
			latency = p.clock().UTC().Sub(timestamp)
		}
		p.metrics.recordOrderLatency(p.ctx, meta.canonical, side, orderType, tif, state, latency)
	}
}

// A partial account update is not an authoritative zero. Invalidate
// the delta base for this currency until a complete value arrives.
func (p *Provider) acceptBalance(asset, freeRaw, lockedRaw string, at time.Time) bool {
	free, ok := parseDecimal(freeRaw)
	locked, valid := parseDecimal(lockedRaw)
	if !ok || !valid || free.IsNegative() || locked.IsNegative() {
		p.balanceMu.Lock()
		if !at.Before(p.balances[asset].updatedAt) {
			p.balances[asset] = balanceSnapshot{invalid: true, updatedAt: at, free: decimal.Zero, locked: decimal.Zero}
		}
		p.balanceMu.Unlock()
		return false
	}
	p.publishBalance(asset, free, locked, at)
	return true
}

func (p *Provider) publishBalance(asset string, free, locked decimal.Decimal, timestamp time.Time) {
	p.balanceMu.Lock()
	if timestamp.Before(p.balances[asset].updatedAt) {
		p.balanceMu.Unlock()
		return
	}
	p.balances[asset] = balanceSnapshot{invalid: false, free: free, locked: locked, updatedAt: timestamp}
	p.balanceMu.Unlock()
	p.emitBalance(asset, free, locked, timestamp)
}

func (p *Provider) emitBalance(asset string, free, locked decimal.Decimal, timestamp time.Time) {
	total := free.Add(locked)
	payload := schema.BalanceUpdatePayload{
		Currency:  asset,
		Total:     total.String(),
		Available: free.String(),
		Timestamp: timestamp,
	}
	p.publisher.PublishBalanceUpdate(p.ctx, asset, payload)
	if p.metrics != nil {
		p.metrics.recordEvent(p.ctx, telemetry.EventTypeBalanceUpdate, asset)
		p.metrics.recordBalanceUpdate(p.ctx, asset)
	}
}

func (p *Provider) metaForRESTSymbol(symbol string) (symbolMeta, bool) {
	key := strings.ToUpper(strings.TrimSpace(symbol))
	if key == "" {
		var empty symbolMeta
		return empty, false
	}
	p.instrumentsMu.RLock()
	defer p.instrumentsMu.RUnlock()
	canonical, ok := p.restToCanon[key]
	if !ok {
		var empty symbolMeta
		return empty, false
	}
	meta, ok := p.symbols[canonical]
	return meta, ok
}

func (p *Provider) publishBalanceSnapshot(ctx context.Context) error {
	if !p.hasTradingCredentials() {
		return nil
	}
	var account accountInfoResponse
	if err := p.signedRead(ctx, "/api/v3/account", nil, &account); err != nil {
		return fmt.Errorf("account snapshot unavailable: %w", err)
	}
	if account.UpdatedAt.Int64() <= 0 || account.Balances == nil {
		return errors.New("binance: missing account update time or balances")
	}
	timestamp := time.UnixMilli(account.UpdatedAt.Int64()).UTC()
	var failure error
	for _, bal := range account.Balances {
		asset := strings.ToUpper(strings.TrimSpace(bal.Asset))
		if asset == "" || !p.acceptBalance(asset, bal.Free, bal.Locked, timestamp) {
			failure = errors.New("binance: incomplete account balance")
		}
	}
	return failure
}

func (p *Provider) submitOrder(ctx context.Context, meta symbolMeta, req schema.OrderRequest, confirm func() error, bind func(string) error) error {
	params := url.Values{}
	params.Set("symbol", meta.rest)
	side, err := binanceSide(req.Side)
	if err != nil {
		return err
	}
	params.Set("side", side)
	typeValue, err := binanceOrderType(req.OrderType)
	if err != nil {
		return err
	}
	params.Set("type", typeValue)
	quantity := strings.TrimSpace(req.Quantity)
	if quantity == "" {
		return fmt.Errorf("binance: quantity required")
	}
	params.Set("quantity", quantity)
	limitPrice := ""
	if req.Price != nil {
		limitPrice = strings.TrimSpace(*req.Price)
	}
	if req.OrderType == schema.OrderTypeLimit {
		if limitPrice == "" {
			return fmt.Errorf("binance: limit order requires price")
		}
		params.Set("price", limitPrice)
		tifValue := strings.ToUpper(strings.TrimSpace(req.TIF))
		if tifValue == "" {
			tifValue = "GTC"
		}
		params.Set("timeInForce", tifValue)
	}
	if req.ClientOrderID != "" {
		params.Set("newClientOrderId", req.ClientOrderID)
	}
	params.Set("newOrderRespType", "FULL")
	if p.opts.recvWindowDuration() > 0 {
		params.Set("recvWindow", strconv.FormatInt(p.opts.recvWindowDuration().Milliseconds(), 10))
	}
	if err := confirm(); err != nil {
		return fmt.Errorf("send not authorized: %w", err)
	}
	params.Set("timestamp", strconv.FormatInt(p.clock().UTC().UnixMilli(), 10))
	basePayload := params.Encode()
	signature := signPayload(basePayload, p.opts.Config.APISecret)
	body := basePayload + "&signature=" + signature
	endpoint := p.opts.orderEndpoint()
	if strings.TrimSpace(endpoint) == "" {
		return errors.New("binance: order endpoint not configured")
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return fmt.Errorf("create order request: %w", err)
	}
	httpReq.Header.Set("X-MBX-APIKEY", p.opts.Config.APIKey)
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("%w: submit order: %w", schema.ErrOrderOutcomeUnknown, err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%w: read order response: %w", schema.ErrOrderOutcomeUnknown, err)
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("%w: unexpected redirect", schema.ErrOrderOutcomeUnknown)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return parseOrderError(resp.StatusCode, respBody)
	}
	var order orderResponse
	if err := json.Unmarshal(respBody, &order); err != nil {
		return fmt.Errorf("%w: decode order response: %w", schema.ErrOrderOutcomeUnknown, err)
	}
	payload, err := fullOrder(meta, req, order)
	if err != nil {
		return err
	}
	receiptErr := bind(payload.ExchangeOrderID)
	p.publisher.PublishExecReport(p.ctx, meta.canonical, payload)
	timestamp := payload.Timestamp
	if p.metrics != nil {
		tif := strings.ToUpper(strings.TrimSpace(order.TimeInForce))
		state := payload.State
		p.metrics.recordEvent(p.ctx, telemetry.EventTypeExecReport, meta.canonical)
		p.metrics.recordOrder(p.ctx, meta.canonical, req.Side, req.OrderType, tif, state)
		if state == schema.ExecReportStateREJECTED || state == schema.ExecReportStateEXPIRED {
			p.metrics.recordOrderRejection(p.ctx, meta.canonical, string(state), strings.ToLower(string(state)))
		}
		latency := time.Since(timestamp)
		if p.clock != nil {
			latency = p.clock().UTC().Sub(timestamp)
		}
		p.metrics.recordOrderLatency(p.ctx, meta.canonical, req.Side, req.OrderType, tif, state, latency)
	}
	return receiptErr
}

// FULL is not a trusted echo of the request. Never fabricate missing
// identity, direction or order terms from local values after a network write.
func fullOrder(meta symbolMeta, req schema.OrderRequest, order orderResponse) (schema.ExecReportPayload, error) {
	var r schema.ExecReportPayload
	unknown := fmt.Errorf("%w: invalid Binance FULL response", schema.ErrOrderOutcomeUnknown)
	if order.ExecutedQty == "" || order.OrderID <= 0 || order.TransactTime <= 0 || order.Symbol != meta.rest || order.ClientOrderID != req.ClientOrderID || req.ClientOrderID == "" {
		return r, unknown
	}
	var err error
	r.Side, err = binanceSideFromString(order.Side)
	if err != nil {
		return r, unknown
	}
	r.OrderType, err = binanceOrderTypeFromString(order.Type)
	if err != nil {
		return r, unknown
	}
	r.ClientOrderID, r.ExchangeOrderID = order.ClientOrderID, strconv.FormatInt(order.OrderID, 10)
	r.State = binanceStatusToExecState(order.Status)
	r.Timestamp = time.UnixMilli(order.TransactTime).UTC()
	r.Price, r.Quantity = order.Price, order.OrigQty
	r.FilledQuantity, r.RemainingQty = order.ExecutedQty, calculateRemaining(order.OrigQty, order.ExecutedQty)
	r.AvgFillPrice = calculateAveragePrice(order.CummulativeQuoteQty, order.ExecutedQty)
	var terms orderstore.Progress
	terms.Quantity, terms.Side, terms.Type = req.Quantity, string(req.Side), string(req.OrderType)
	if req.Price != nil {
		terms.Price = *req.Price
	}
	var quote decimal.Decimal
	for _, v := range order.Fills {
		q, qty := funds.Amount(v.Qty)
		p, px := funds.Amount(v.Price)
		if !qty || !px {
			return r, unknown
		}
		quote = quote.Add(q.Mul(p))
		r.Matches = append(r.Matches, schema.MatchedFill{Price: v.Price, Quantity: v.Qty, Fee: v.Commission, FeeAsset: v.Asset, TradeID: v.TradeID.String()})
	}
	if !terms.Accepts(r) || len(order.Fills) > 0 && !funds.SameAmount(quote.String(), order.CummulativeQuoteQty) {
		return r, unknown
	}
	return r, nil
}

func parseOrderError(status int, body []byte) error {
	var apiErr binanceError
	if status >= 500 || status == http.StatusRequestTimeout {
		return fmt.Errorf("%w: Binance HTTP %d", schema.ErrOrderOutcomeUnknown, status)
	}
	if err := json.Unmarshal(body, &apiErr); err == nil {
		switch apiErr.Code {
		case -1002, -1003, -1013, -1014, -1015, -1020, -1021, -1022, -1100, -1101, -1102, -1103, -1104, -1105, -1106, -1111, -1114, -1115, -1116, -1117, -1121, -2014, -2015:
			return fmt.Errorf("binance order error (%d)", apiErr.Code)
		case -2010:
			if apiErr.Msg != "" && !strings.Contains(strings.ToLower(apiErr.Msg), "duplicate") {
				return fmt.Errorf("binance order error (%d)", apiErr.Code)
			}
		}
		if apiErr.Code != 0 {
			return fmt.Errorf("%w: Binance error %d", schema.ErrOrderOutcomeUnknown, apiErr.Code)
		}
		return fmt.Errorf("%w: Binance response missing code", schema.ErrOrderOutcomeUnknown)
	}
	return fmt.Errorf("%w: Binance order error status %d", schema.ErrOrderOutcomeUnknown, status)
}

func (p *Provider) reportError(err error) {
	if err == nil {
		return
	}
	p.publisher.ReportError(err)
	if p.metrics != nil {
		op, result, disruption := classifyBinanceError(err)
		if op == "" {
			op = "adapter.binance"
		}
		if result == "" {
			result = "error"
		}
		p.metrics.recordVenueError(p.ctx, op, result)
		if disruption != "" {
			p.metrics.recordVenueDisruption(p.ctx, disruption)
		}
	}
}

func tradeSideFromAggressor(isBuyerMaker bool) schema.TradeSide {
	if isBuyerMaker {
		return schema.TradeSideSell
	}
	return schema.TradeSideBuy
}

type binanceTimestamp int64

func (ts *binanceTimestamp) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*ts = 0
		return nil
	}

	if trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		inner := bytes.TrimSpace(trimmed[1 : len(trimmed)-1])
		if len(inner) == 0 {
			*ts = 0
			return nil
		}
		trimmed = inner
	}

	if len(trimmed) == 0 {
		*ts = 0
		return nil
	}

	if parsed, err := strconv.ParseInt(string(trimmed), 10, 64); err == nil {
		*ts = binanceTimestamp(parsed)
		return nil
	}

	if parsed, err := strconv.ParseFloat(string(trimmed), 64); err == nil {
		*ts = binanceTimestamp(int64(parsed))
		return nil
	}

	return fmt.Errorf("binance: invalid timestamp %q", string(data))
}

func (ts binanceTimestamp) Int64() int64 {
	return int64(ts)
}

type tradeMessage struct {
	Ignore       bool             `json:"M"`
	EventType    string           `json:"e"`
	EventTime    binanceTimestamp `json:"E"`
	Symbol       string           `json:"s"`
	TradeID      int64            `json:"t"`
	Price        string           `json:"p"`
	Quantity     string           `json:"q"`
	TradeTime    binanceTimestamp `json:"T"`
	IsBuyerMaker bool             `json:"m"`
}

type tickerMessage struct {
	BestBidQty string           `json:"B"`
	BestAskQty string           `json:"A"`
	CloseTime  binanceTimestamp `json:"C"`
	EventType  string           `json:"e"`
	EventTime  binanceTimestamp `json:"E"`
	Symbol     string           `json:"s"`
	LastPrice  string           `json:"c"`
	BidPrice   string           `json:"b"`
	AskPrice   string           `json:"a"`
	Volume     string           `json:"v"`
}

type depthDiffMessage struct {
	EventType     string           `json:"e"`
	EventTime     binanceTimestamp `json:"E"`
	Symbol        string           `json:"s"`
	FirstUpdateID uint64           `json:"U"`
	FinalUpdateID uint64           `json:"u"`
	Bids          [][]string       `json:"b"`
	Asks          [][]string       `json:"a"`
}

type userDataEvent struct {
	EventType string           `json:"e"`
	EventTime binanceTimestamp `json:"E"`
}

type accountPositionEvent struct {
	UpdatedAt binanceTimestamp         `json:"u"`
	EventType string                   `json:"e"`
	EventTime binanceTimestamp         `json:"E"`
	Balances  []accountPositionBalance `json:"B"`
}

type accountPositionBalance struct {
	Asset  string `json:"a"`
	Free   string `json:"f"`
	Locked string `json:"l"`
}

type balanceDeltaEvent struct {
	ClearedAt binanceTimestamp `json:"T"`
	EventType string           `json:"e"`
	EventTime binanceTimestamp `json:"E"`
	Asset     string           `json:"a"`
	Delta     string           `json:"d"`
}

type executionReportEvent struct {
	OriginalClientID   string           `json:"C"`
	ExecutionType      string           `json:"x"`
	TradeID            int64            `json:"t"`
	ExecutionID        int64            `json:"I"`
	QuoteOrderQty      string           `json:"Q"`
	EventType          string           `json:"e"`
	EventTime          binanceTimestamp `json:"E"`
	Symbol             string           `json:"s"`
	ClientOrderID      string           `json:"c"`
	Side               string           `json:"S"`
	OrderType          string           `json:"o"`
	TimeInForce        string           `json:"f"`
	OriginalQuantity   string           `json:"q"`
	Price              string           `json:"p"`
	StopPrice          string           `json:"P"`
	TrailingDelta      string           `json:"d"`
	OrderStatus        string           `json:"X"`
	OrderID            int64            `json:"i"`
	LastExecutedQty    string           `json:"l"`
	CumulativeQuantity string           `json:"z"`
	LastExecutedPrice  string           `json:"L"`
	Commission         string           `json:"n"`
	CommissionAsset    *string          `json:"N"`
	OrderRejectReason  string           `json:"r"`
	TransactionTime    binanceTimestamp `json:"T"`
	CumulativeQuoteQty string           `json:"Z"`
}

func levelsToPriceLevels(levels [][]string) []schema.PriceLevel {
	if len(levels) == 0 {
		return nil
	}
	out := make([]schema.PriceLevel, 0, len(levels))
	for _, level := range levels {
		if len(level) < 2 {
			continue
		}
		out = append(out, schema.PriceLevel{
			Price:    level[0],
			Quantity: level[1],
		})
	}
	return out
}

type orderResponse struct {
	Fills []struct {
		Price      string      `json:"price"`
		Qty        string      `json:"qty"`
		Commission string      `json:"commission"`
		Asset      string      `json:"commissionAsset"`
		TradeID    json.Number `json:"tradeId"`
	} `json:"fills"`
	Symbol              string `json:"symbol"`
	OrderID             int64  `json:"orderId"`
	ClientOrderID       string `json:"clientOrderId"`
	TransactTime        int64  `json:"transactTime"`
	UpdateTime          int64  `json:"updateTime"`
	Price               string `json:"price"`
	OrigQty             string `json:"origQty"`
	ExecutedQty         string `json:"executedQty"`
	CummulativeQuoteQty string `json:"cummulativeQuoteQty"`
	Status              string `json:"status"`
	TimeInForce         string `json:"timeInForce"`
	Type                string `json:"type"`
	Side                string `json:"side"`
}

type binanceError struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

func signPayload(payload, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

func binanceSide(side schema.TradeSide) (string, error) {
	switch side {
	case schema.TradeSideBuy:
		return "BUY", nil
	case schema.TradeSideSell:
		return "SELL", nil
	default:
		return "", fmt.Errorf("binance: unsupported trade side %q", side)
	}
}

func binanceSideFromString(input string) (schema.TradeSide, error) {
	switch strings.ToUpper(strings.TrimSpace(input)) {
	case "BUY":
		return schema.TradeSideBuy, nil
	case "SELL":
		return schema.TradeSideSell, nil
	default:
		return schema.TradeSide(""), fmt.Errorf("binance: unsupported trade side %q", input)
	}
}

func binanceOrderType(orderType schema.OrderType) (string, error) {
	switch orderType {
	case schema.OrderTypeLimit:
		return "LIMIT", nil
	case schema.OrderTypeMarket:
		return "MARKET", nil
	default:
		return "", fmt.Errorf("binance: unsupported order type %q", orderType)
	}
}

func binanceOrderTypeFromString(input string) (schema.OrderType, error) {
	switch strings.ToUpper(strings.TrimSpace(input)) {
	case "LIMIT":
		return schema.OrderTypeLimit, nil
	case "MARKET":
		return schema.OrderTypeMarket, nil
	default:
		return schema.OrderType(""), fmt.Errorf("binance: unsupported order type %q", input)
	}
}

func binanceStatusToExecState(status string) schema.ExecReportState {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "NEW":
		return schema.ExecReportStateACK
	case "PARTIALLY_FILLED":
		return schema.ExecReportStatePARTIAL
	case "FILLED":
		return schema.ExecReportStateFILLED
	case "CANCELED":
		return schema.ExecReportStateCANCELLED
	case "REJECTED":
		return schema.ExecReportStateREJECTED
	case "EXPIRED", "EXPIRED_IN_MATCH":
		return schema.ExecReportStateEXPIRED
	default:
		return ""
	}
}

func calculateRemaining(orig, executed string) string {
	origDec, okOrig := parseDecimal(orig)
	execDec, okExec := parseDecimal(executed)
	if !okOrig || !okExec {
		return strings.TrimSpace(orig)
	}
	remaining := origDec.Sub(execDec)
	if remaining.Sign() < 0 {
		remaining = decimal.Zero
	}
	return remaining.String()
}

func calculateAveragePrice(quote, executed string) string {
	quoteDec, okQuote := parseDecimal(quote)
	execDec, okExec := parseDecimal(executed)
	if !okQuote || !okExec || execDec.Sign() == 0 {
		return ""
	}
	avg := quoteDec.DivRound(execDec, 36)
	return avg.String()
}

func parseDecimal(value string) (decimal.Decimal, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return decimal.Zero, false
	}
	dec, err := decimal.NewFromString(trimmed)
	if err != nil {
		return decimal.Zero, false
	}
	return dec, true
}

type balanceSnapshot struct {
	invalid   bool
	updatedAt time.Time
	free      decimal.Decimal
	locked    decimal.Decimal
}

func (b balanceSnapshot) total() decimal.Decimal {
	return b.free.Add(b.locked)
}
