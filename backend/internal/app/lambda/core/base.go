// Package core implements the reusable trading lambda primitives shared across
// Meltica strategies.
package core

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

	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/app/spot"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	checks "github.com/coachpo/meltica/internal/domain/spot"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/pool"
	"github.com/sourcegraph/conc"
)

// TradingStrategy defines the interface for custom trading logic that can be plugged into a Lambda.
// Implement this interface to create custom trading strategies.
type TradingStrategy interface {
	// Market data callbacks
	OnTrade(ctx context.Context, evt *schema.Event, payload schema.TradePayload, price float64)
	OnTicker(ctx context.Context, evt *schema.Event, payload schema.TickerPayload)
	OnBookSnapshot(ctx context.Context, evt *schema.Event, payload schema.BookSnapshotPayload)
	OnKlineSummary(ctx context.Context, evt *schema.Event, payload schema.KlineSummaryPayload)
	OnInstrumentUpdate(ctx context.Context, evt *schema.Event, payload schema.InstrumentUpdatePayload)
	OnBalanceUpdate(ctx context.Context, evt *schema.Event, payload schema.BalanceUpdatePayload)

	// Order lifecycle callbacks (trading decisions)
	OnOrderFilled(ctx context.Context, evt *schema.Event, payload schema.ExecReportPayload)
	OnOrderRejected(ctx context.Context, evt *schema.Event, payload schema.ExecReportPayload, reason string)
	OnOrderPartialFill(ctx context.Context, evt *schema.Event, payload schema.ExecReportPayload)
	OnOrderCancelled(ctx context.Context, evt *schema.Event, payload schema.ExecReportPayload)

	// Order tracking callbacks (for persistence, auditing, metrics)
	OnOrderAcknowledged(ctx context.Context, evt *schema.Event, payload schema.ExecReportPayload)
	OnOrderExpired(ctx context.Context, evt *schema.Event, payload schema.ExecReportPayload)

	// Risk control notifications
	OnRiskControl(ctx context.Context, evt *schema.Event, payload schema.RiskControlPayload)

	// SubscribedEvents declares the event types the strategy consumes.
	SubscribedEvents() []schema.EventType

	// WantsCrossProviderEvents indicates whether the strategy expects to receive events from
	// multiple providers concurrently.
	WantsCrossProviderEvents() bool
}

// ExtensionEventConsumer marks strategies that elect to consume ExtensionEventType payloads.
type ExtensionEventConsumer interface {
	OnExtensionEvent(ctx context.Context, evt *schema.Event, payload any)
}

// BaseLambda provides the core infrastructure for trading lambdas.
// Extend this by embedding it in your custom lambda and providing a TradingStrategy.
type BaseLambda struct {
	id             string
	config         Config
	bus            eventbus.Bus
	orderSubmitter OrderSubmitter
	orderStore     orderstore.Store
	pools          *pool.PoolManager
	logger         *log.Logger
	strategy       TradingStrategy
	riskManager    *risk.Manager

	providerSet       map[string]struct{}
	providerSymbols   map[string]map[string]struct{}
	balanceCurrencies map[string]map[string]struct{}
	marketMu          sync.RWMutex
	markets           map[schema.MarketKey]MarketState
	active            atomic.Bool
	orderCount        atomic.Int64
}

// Config defines configuration for a lambda trading bot instance.
type Config struct {
	QuoteSource     func(provider string) QuoteSource
	OriginID        string
	Providers       []string
	ProviderSymbols map[string][]string
	DryRun          bool
}

// OrderSubmitter defines the interface for submitting orders to a provider.
type OrderSubmitter interface {
	Prepare(ctx context.Context, req schema.OrderRequest) (spot.Admission, error)
}

// NewBaseLambda creates a new base lambda with the provided strategy.
func NewBaseLambda(id string, config Config, bus eventbus.Bus, orderSubmitter OrderSubmitter, pools *pool.PoolManager, strategy TradingStrategy, riskManager *risk.Manager, orderStore orderstore.Store) *BaseLambda {
	providerSet := make(map[string]struct{}, len(config.Providers))
	for _, provider := range config.Providers {
		providerSet[provider] = struct{}{}
	}
	instruments := make(map[string]map[string]struct{}, len(config.ProviderSymbols))
	currencies := make(map[string]map[string]struct{}, len(config.ProviderSymbols))
	for name, symbols := range config.ProviderSymbols {
		instruments[name] = make(map[string]struct{}, len(symbols))
		currencies[name] = make(map[string]struct{})
		for _, symbol := range symbols {
			instruments[name][symbol] = struct{}{}
		}
		for _, asset := range schema.ScopeCurrencies(symbols) {
			currencies[name][asset] = struct{}{}
		}
	}
	return &BaseLambda{
		id:                id,
		config:            config,
		bus:               bus,
		orderSubmitter:    orderSubmitter,
		orderStore:        orderStore,
		pools:             pools,
		logger:            log.New(os.Stdout, "", log.LstdFlags),
		strategy:          strategy,
		riskManager:       riskManager,
		providerSet:       providerSet,
		providerSymbols:   instruments,
		balanceCurrencies: currencies,
		marketMu:          sync.RWMutex{},
		markets:           make(map[schema.MarketKey]MarketState),
		active:            atomic.Bool{},
		orderCount:        atomic.Int64{},
	}
}

// Start begins consuming market data and executing trading logic.
func (l *BaseLambda) Start(ctx context.Context) (<-chan error, error) {
	if l.bus == nil {
		return nil, fmt.Errorf("lambda %s: data bus required", l.id)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// Metadata defines the consumer contract, not just the provider routes.
	// Another instance subscribing to a feed must not opt this VM into it.
	eventTypes := make([]schema.EventType, 0)
	seen := make(map[schema.EventType]bool)
	for _, typ := range l.strategy.SubscribedEvents() {
		if !seen[typ] {
			eventTypes = append(eventTypes, typ)
			seen[typ] = true
		}
	}
	errs := make(chan error, len(eventTypes))
	subs := make([]subscription, 0, len(eventTypes))

	for _, typ := range eventTypes {
		subID, inbox, err := l.bus.Subscribe(ctx, typ)
		if err != nil {
			close(errs)
			for _, sub := range subs {
				l.bus.Unsubscribe(sub.id)
			}
			return nil, fmt.Errorf("subscribe to %s: %w", typ, err)
		}
		subs = append(subs, subscription{id: subID, typ: typ, inbox: inbox})
	}

	l.active.Store(true)
	go l.consume(ctx, subs, errs)

	l.logger.Printf("[%s] started for providers=%v scope=%v", l.id, l.config.Providers, l.config.ProviderSymbols)
	return errs, nil
}

type subscription struct {
	id    eventbus.SubscriptionID
	typ   schema.EventType
	inbox *eventbus.Subscription
}

func (l *BaseLambda) consume(ctx context.Context, subs []subscription, errs chan<- error) {
	defer close(errs)
	defer l.active.Store(false)

	var wg conc.WaitGroup
	for _, sub := range subs {
		wg.Go(func() {
			for {
				evt, err := sub.inbox.Next(ctx)
				if err != nil {
					return
				}
				l.handleEvent(ctx, sub.typ, evt)
			}
		})
	}

	wg.Wait()
	for _, sub := range subs {
		l.bus.Unsubscribe(sub.id)
	}
}

func (l *BaseLambda) handleEvent(ctx context.Context, typ schema.EventType, evt *schema.Event) {
	if evt == nil {
		return
	}

	// Transfer the payload before invoking callbacks. A synchronous order
	// acknowledgement must not wait on the market event that triggered it.
	local := *evt
	l.recycleEvent(evt)
	evt = &local

	// Replayed events repair ledger projections and remain available to
	// archive subscribers. They are never new signals to live strategy VMs.
	if evt.Replayed {
		return
	}

	// Filter by provider and symbol
	if !l.matchesProvider(evt) {
		return
	}

	extensionEvent := typ == schema.ExtensionEventType
	// Extension events bypass symbol filtering to allow arbitrary payloads.
	if !extensionEvent {
		if typ == schema.EventTypeBalanceUpdate {
			if _, ok := l.balanceCurrencies[evt.Provider][strings.ToUpper(strings.TrimSpace(evt.Symbol))]; !ok {
				return
			}
		} else if !l.matchesSymbol(evt) {
			return
		}
	}

	switch typ {
	case schema.EventTypeTrade:
		l.handleTrade(ctx, evt)
	case schema.EventTypeTicker:
		l.handleTicker(ctx, evt)
	case schema.EventTypeBookSnapshot:
		l.handleBookSnapshot(ctx, evt)
	case schema.EventTypeExecReport:
		l.handleExecReport(ctx, evt)
	case schema.EventTypeKlineSummary:
		l.handleKlineSummary(ctx, evt)
	case schema.EventTypeInstrumentUpdate:
		l.handleInstrumentUpdate(ctx, evt)
	case schema.EventTypeBalanceUpdate:
		l.handleBalanceUpdate(ctx, evt)
	case schema.EventTypeRiskControl:
		l.handleRiskControl(ctx, evt)
	case schema.ExtensionEventType:
		l.handleExtension(ctx, evt)
	}
}

func (l *BaseLambda) handleExecReport(ctx context.Context, evt *schema.Event) {
	payload, ok := evt.Payload.(schema.ExecReportPayload)
	if !ok {
		return
	}

	if evt.ConsumerID == "" || evt.ConsumerID != l.config.OriginID {
		return
	}

	// Delegate to strategy based on state
	if l.strategy == nil {
		return
	}

	switch payload.State {
	case schema.ExecReportStateFILLED:
		l.strategy.OnOrderFilled(ctx, evt, payload)

	case schema.ExecReportStateREJECTED:
		reason := ""
		if payload.RejectReason != nil {
			reason = *payload.RejectReason
		}
		l.strategy.OnOrderRejected(ctx, evt, payload, reason)

	case schema.ExecReportStatePARTIAL:
		l.strategy.OnOrderPartialFill(ctx, evt, payload)

	case schema.ExecReportStateCANCELLED:
		l.strategy.OnOrderCancelled(ctx, evt, payload)

	case schema.ExecReportStateACK:
		// Order acknowledged by exchange - useful for persistence, auditing, reconciliation
		l.strategy.OnOrderAcknowledged(ctx, evt, payload)

	case schema.ExecReportStateEXPIRED:
		// Order expired (e.g., GTD orders that reached time limit)
		// Useful for tracking order lifecycle, metrics, compliance
		l.strategy.OnOrderExpired(ctx, evt, payload)
	}
}

func (l *BaseLambda) handleInstrumentUpdate(ctx context.Context, evt *schema.Event) {
	if l.strategy == nil {
		return
	}
	payload, ok := evt.Payload.(schema.InstrumentUpdatePayload)
	if !ok {
		return
	}
	l.strategy.OnInstrumentUpdate(ctx, evt, payload)
}

func (l *BaseLambda) handleKlineSummary(ctx context.Context, evt *schema.Event) {
	payload, ok := evt.Payload.(schema.KlineSummaryPayload)
	if !ok {
		return
	}

	if l.strategy != nil {
		l.strategy.OnKlineSummary(ctx, evt, payload)
	}
}

func (l *BaseLambda) handleBalanceUpdate(ctx context.Context, evt *schema.Event) {
	if l.strategy == nil {
		return
	}
	payload, ok := evt.Payload.(schema.BalanceUpdatePayload)
	if !ok {
		return
	}
	l.strategy.OnBalanceUpdate(ctx, evt, payload)
}

func (l *BaseLambda) handleRiskControl(ctx context.Context, evt *schema.Event) {
	if l.strategy == nil {
		return
	}
	var payload schema.RiskControlPayload
	switch v := evt.Payload.(type) {
	case schema.RiskControlPayload:
		payload = v
	case *schema.RiskControlPayload:
		if v == nil {
			return
		}
		payload = *v
	default:
		return
	}
	if payload.StrategyID != "" && payload.StrategyID != l.id && !payload.KillSwitchEngaged && !payload.CircuitBreakerOpen {
		return
	}
	if payload.Provider == "" {
		payload.Provider = evt.Provider
	}
	if payload.Symbol == "" {
		payload.Symbol = evt.Symbol
	}
	l.strategy.OnRiskControl(ctx, evt, payload)
}

func (l *BaseLambda) handleExtension(ctx context.Context, evt *schema.Event) {
	if l.strategy == nil {
		return
	}
	consumer, ok := l.strategy.(ExtensionEventConsumer)
	if !ok {
		return
	}
	consumer.OnExtensionEvent(ctx, evt, evt.Payload)
}

// GetOrderCount returns the total number of orders submitted.
func (l *BaseLambda) GetOrderCount() int64 {
	return l.orderCount.Load()
}

// Providers returns the configured provider list.
func (l *BaseLambda) Providers() []string {
	providers := make([]string, len(l.config.Providers))
	copy(providers, l.config.Providers)
	return providers
}

func (l *BaseLambda) singleSymbol(provider string) string {
	if symbols := l.config.ProviderSymbols[provider]; len(symbols) == 1 {
		return symbols[0]
	}
	return ""
}

// SelectProvider chooses a provider based on the supplied seed.
func (l *BaseLambda) SelectProvider(seed uint64) (string, error) {
	if len(l.config.Providers) == 0 {
		return "", fmt.Errorf("no providers configured")
	}
	idx := int(seed % uint64(len(l.config.Providers))) // #nosec G115 -- modulo result is always within int range for provider slice length
	return l.config.Providers[idx], nil
}

// IsTradingActive reports whether a running VM may evaluate signals. This
// is independent of dry-run mode; submissions still pass through risk checks.
func (l *BaseLambda) IsTradingActive() bool {
	if !l.active.Load() {
		return false
	}
	if l.riskManager != nil {
		halted, _ := l.riskManager.KillSwitchStatus()
		return !halted
	}
	return true
}

// IsDryRun reports whether orders stop before reservation and routing.
func (l *BaseLambda) IsDryRun() bool { return l.config.DryRun }

func (l *BaseLambda) matchesSymbol(evt *schema.Event) bool {
	if evt == nil {
		return false
	}
	symbol := strings.ToUpper(strings.TrimSpace(evt.Symbol))
	if symbol == "" {
		return false
	}
	provider := strings.TrimSpace(evt.Provider)
	if provider == "" {
		return false
	}
	allowed, ok := l.providerSymbols[provider]
	if !ok || len(allowed) == 0 {
		return false
	}
	_, ok = allowed[symbol]
	return ok
}

func (l *BaseLambda) matchesProvider(evt *schema.Event) bool {
	if len(l.config.Providers) == 0 {
		return true
	}
	if evt == nil {
		return false
	}
	_, ok := l.providerSet[evt.Provider]
	return ok
}

func (l *BaseLambda) recycleEvent(evt *schema.Event) {
	if evt == nil {
		return
	}
	if l.pools != nil {
		if ok := l.pools.TryReturnEventInst(evt); !ok {
			// TryReturnEventInst returns false when the pool already reclaimed the object.
			// Avoid panicking on double puts—log at debug level instead.
			if l.logger != nil {
				l.logger.Printf("[%s] skipping double return for event %s from pool", l.id, evt.EventID)
			}
		}
	}
}

func (l *BaseLambda) buildRiskControlPayload(provider, symbol string, err error) schema.RiskControlPayload {
	payload := schema.RiskControlPayload{
		StrategyID:         l.id,
		Provider:           provider,
		Symbol:             symbol,
		Status:             schema.RiskControlStatusTriggered,
		Reason:             err.Error(),
		BreachType:         "PRE_TRADE",
		Metrics:            nil,
		KillSwitchEngaged:  false,
		CircuitBreakerOpen: false,
		Timestamp:          time.Now().UTC(),
	}

	var breach *risk.BreachError
	if errors.As(err, &breach) && breach != nil {
		payload.Reason = breach.Reason
		payload.BreachType = string(breach.Type)
		if len(breach.Details) > 0 {
			metrics := make(map[string]string, len(breach.Details))
			for k, v := range breach.Details {
				metrics[k] = v
			}
			payload.Metrics = metrics
		}
		payload.KillSwitchEngaged = breach.KillSwitchEngaged
		payload.CircuitBreakerOpen = breach.CircuitBreakerOpen
	} else if errors.Is(err, checks.ErrUnresolved) {
		payload.BreachType = "UNRESOLVED"
	} else if errors.Is(err, checks.ErrFunds) || errors.Is(err, checks.ErrDebit) || errors.Is(err, checks.ErrBalance) {
		payload.BreachType = "FUNDS"
	} else if errors.Is(err, checks.ErrPrivate) || errors.Is(err, checks.ErrMarket) || errors.Is(err, checks.ErrSignal) {
		payload.BreachType = "STREAM"
	} else if errors.Is(err, risk.ErrKillSwitchEngaged) {
		payload.BreachType = string(risk.BreachTypeKillSwitch)
		payload.KillSwitchEngaged = true
		payload.Reason = "kill switch engaged"
	} else if errors.Is(err, risk.ErrCircuitBreakerOpen) {
		payload.BreachType = string(risk.BreachTypeKillSwitch)
		payload.CircuitBreakerOpen = true
		payload.Reason = "circuit breaker open"
	}

	return payload
}

func (l *BaseLambda) emitRiskControlEvent(ctx context.Context, payload schema.RiskControlPayload) {
	if l.riskManager != nil {
		l.riskManager.NoteDenial(l.config.OriginID, payload)
	}
	if l.bus == nil {
		return
	}
	if payload.Timestamp.IsZero() {
		payload.Timestamp = time.Now().UTC()
	}

	if l.pools == nil {
		l.logger.Printf("[%s] risk control event skipped: event pool unavailable", l.id)
		return
	}

	// A strategy callback may already hold the last event in this pool.
	evt, available, err := l.pools.TryBorrowEventInst()
	if err != nil || !available {
		l.logger.Printf("[%s] risk control event not published: event pool unavailable (%v); %s", l.id, err, payload.Reason)
		return
	}
	evt.EventID = fmt.Sprintf("risk:%s:%d", l.id, payload.Timestamp.UnixNano())
	if payload.Provider != "" {
		evt.Provider = payload.Provider
	} else if len(l.config.Providers) == 1 {
		evt.Provider = l.config.Providers[0]
	}
	if payload.Symbol != "" {
		evt.Symbol = payload.Symbol
	} else {
		evt.Symbol = l.singleSymbol(evt.Provider)
	}
	evt.Type = schema.EventTypeRiskControl
	evt.IngestTS = payload.Timestamp
	evt.EmitTS = payload.Timestamp
	evt.Payload = payload

	// Publish takes ownership of pooled event reclamation, including failure paths.
	if err := l.bus.Publish(ctx, evt); err != nil {
		l.logger.Printf("[%s] publish risk control event: %v", l.id, err)
	}
}
