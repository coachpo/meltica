package js

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dop251/goja"

	"github.com/coachpo/meltica/internal/app/lambda/core"
	"github.com/coachpo/meltica/internal/app/lambda/strategies"
	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/marketplace"
	"github.com/coachpo/meltica/internal/domain/schema"
)

// Strategy wraps a JavaScript strategy instance to satisfy core.TradingStrategy.
type Strategy struct {
	instance            *Instance
	handler             *goja.Object
	metadata            strategies.Metadata
	logger              *log.Logger
	runtime             *lambdaBridge
	crossProviderEvents atomic.Bool
}

type envConfig struct {
	Config   map[string]any      `json:"config"`
	Metadata strategies.Metadata `json:"metadata"`
	Events   []schema.EventType  `json:"events"`
	Helpers  map[string]any      `json:"helpers,omitempty"`
	Runtime  map[string]any      `json:"runtime,omitempty"`
}

// NewStrategy instantiates a JavaScript strategy from the supplied module.
func NewStrategy(ctx context.Context, module *Module, cfg map[string]any, logger *log.Logger) (*Strategy, error) {
	if module == nil {
		return nil, fmt.Errorf("js strategy: module required")
	}
	baseLogger := defaultStrategyLogger(logger)

	instance, err := NewInstance(ctx, module)
	if err != nil {
		return nil, err
	}

	bridge := newLambdaBridge(instance.ctx)

	env := envConfig{
		Config:   schema.CloneMap(cfg),
		Metadata: strategies.CloneMetadata(module.Metadata),
		Events:   append([]schema.EventType(nil), module.Metadata.Events...),
		Helpers:  map[string]any{},
		Runtime:  bridge.helpers(),
	}

	if module.Contract == marketplace.QuoteContract {
		env.Runtime["quotePrices"] = bridge.quotePrices
	}
	if env.Config == nil {
		env.Config = make(map[string]any)
	}
	env.Helpers["durationMs"] = strategies.DurationMillis
	env.Helpers["log"] = makeLogHelper(baseLogger)
	env.Helpers["sleep"] = makeSleepHelper(instance.ctx)

	object, err := createHandler(instance, module.Name, env)
	if err != nil {
		return nil, err
	}

	strategy := &Strategy{
		instance:            instance,
		handler:             object,
		metadata:            strategies.CloneMetadata(module.Metadata),
		logger:              baseLogger,
		runtime:             bridge,
		crossProviderEvents: atomic.Bool{},
	}
	strategy.crossProviderEvents.Store(strategy.detectCrossProviderPreference())
	return strategy, nil
}

func (s *Strategy) detectCrossProviderPreference() bool {
	value, err := s.instance.Execute(func(_ *goja.Runtime, _ *goja.Object) (goja.Value, error) {
		value := s.handler.Get("wantsCrossProviderEvents")
		if callable, ok := goja.AssertFunction(value); ok {
			return callable(s.handler)
		}
		return value, nil
	})
	if err != nil {
		s.logError("wantsCrossProviderEvents", err)
		return false
	}
	return value != nil && value.ToBoolean()
}

// Close releases the underlying VM resources.
func (s *Strategy) Close() {
	if s == nil {
		return
	}
	s.instance.Close()
}

// SubscribedEvents reports the static events declared by metadata.
func (s *Strategy) SubscribedEvents() []schema.EventType {
	return append([]schema.EventType(nil), s.metadata.Events...)
}

// WantsCrossProviderEvents reports whether the strategy declared cross-provider support.
func (s *Strategy) WantsCrossProviderEvents() bool {
	return s.crossProviderEvents.Load()
}

// Attach binds the Go runtime context to the strategy helpers.
func (s *Strategy) Attach(base *core.BaseLambda) {
	if s == nil {
		return
	}
	if s.runtime != nil {
		s.runtime.attach(base)
	}
}

// OnTrade dispatches trade updates to the JavaScript handler.
func (s *Strategy) OnTrade(ctx context.Context, evt *schema.Event, payload schema.TradePayload, price float64) {
	s.invoke(ctx, "onTrade", evt, payload, price)
}

// OnTicker dispatches ticker updates.
func (s *Strategy) OnTicker(ctx context.Context, evt *schema.Event, payload schema.TickerPayload) {
	s.invoke(ctx, "onTicker", evt, payload)
}

// OnBookSnapshot handles book snapshots.
func (s *Strategy) OnBookSnapshot(ctx context.Context, evt *schema.Event, payload schema.BookSnapshotPayload) {
	s.invoke(ctx, "onBookSnapshot", evt, payload)
}

// OnKlineSummary handles kline summary events.
func (s *Strategy) OnKlineSummary(ctx context.Context, evt *schema.Event, payload schema.KlineSummaryPayload) {
	s.invoke(ctx, "onKlineSummary", evt, payload)
}

// OnInstrumentUpdate handles instrument updates.
func (s *Strategy) OnInstrumentUpdate(ctx context.Context, evt *schema.Event, payload schema.InstrumentUpdatePayload) {
	s.invoke(ctx, "onInstrumentUpdate", evt, payload)
}

// OnBalanceUpdate handles balance updates.
func (s *Strategy) OnBalanceUpdate(ctx context.Context, evt *schema.Event, payload schema.BalanceUpdatePayload) {
	s.invoke(ctx, "onBalanceUpdate", evt, payload)
}

// OnOrderFilled handles filled orders.
func (s *Strategy) OnOrderFilled(ctx context.Context, evt *schema.Event, payload schema.ExecReportPayload) {
	s.invoke(ctx, "onOrderFilled", evt, payload)
}

// OnOrderRejected handles rejected orders.
func (s *Strategy) OnOrderRejected(ctx context.Context, evt *schema.Event, payload schema.ExecReportPayload, reason string) {
	s.invoke(ctx, "onOrderRejected", evt, payload, reason)
}

// OnOrderPartialFill handles partial fills.
func (s *Strategy) OnOrderPartialFill(ctx context.Context, evt *schema.Event, payload schema.ExecReportPayload) {
	s.invoke(ctx, "onOrderPartialFill", evt, payload)
}

// OnOrderCancelled handles cancellations.
func (s *Strategy) OnOrderCancelled(ctx context.Context, evt *schema.Event, payload schema.ExecReportPayload) {
	s.invoke(ctx, "onOrderCancelled", evt, payload)
}

// OnOrderAcknowledged handles acknowledgements.
func (s *Strategy) OnOrderAcknowledged(ctx context.Context, evt *schema.Event, payload schema.ExecReportPayload) {
	s.invoke(ctx, "onOrderAcknowledged", evt, payload)
}

// OnOrderExpired handles expirations.
func (s *Strategy) OnOrderExpired(ctx context.Context, evt *schema.Event, payload schema.ExecReportPayload) {
	s.invoke(ctx, "onOrderExpired", evt, payload)
}

// OnRiskControl handles risk notifications.
func (s *Strategy) OnRiskControl(ctx context.Context, evt *schema.Event, payload schema.RiskControlPayload) {
	s.invoke(ctx, "onRiskControl", evt, payload)
}

// OnExtensionEvent dispatches custom extension payloads when the strategy subscribes to them.
func (s *Strategy) OnExtensionEvent(ctx context.Context, evt *schema.Event, payload any) {
	s.invoke(ctx, "onExtensionEvent", evt, payload)
}

func (s *Strategy) invoke(ctx context.Context, method string, evt *schema.Event, args ...any) {
	if s == nil {
		return
	}
	// JS may retain the envelope beyond the callback. Never give it a pointer
	// to an event that the pool will reset and lend to another subscriber.
	params := []any{ctx, *evt}
	_, err := s.instance.Execute(func(rt *goja.Runtime, _ *goja.Object) (goja.Value, error) {
		// Different event types can arrive concurrently. Bind helpers to the
		// callback inside the same critical section used by Goja.
		s.runtime.signal = evt.Signal()
		s.runtime.market = schema.MarketKey{Provider: evt.Provider, Symbol: evt.Symbol}
		if evt.Type == schema.EventTypeBalanceUpdate || evt.Type == schema.ExtensionEventType {
			s.runtime.market.Symbol = ""
		}
		return invokeFunction(rt, s.handler, s.handler, method, append(params, args...))
	})
	if err != nil {
		if errors.Is(err, ErrFunctionMissing) {
			return
		}
		s.logError(method, err)
	}
}

func (s *Strategy) logError(method string, err error) {
	if err == nil {
		return
	}
	if s.logger != nil {
		s.logger.Printf("js strategy %s.%s: %v", strings.ToLower(strings.TrimSpace(s.metadata.Name)), method, err)
	}
}

func defaultStrategyLogger(logger *log.Logger) *log.Logger {
	if logger != nil {
		return logger
	}
	return log.New(os.Stdout, "", log.LstdFlags|log.Lmicroseconds)
}

func makeLogHelper(logger *log.Logger) func(args ...any) {
	return func(args ...any) {
		if logger == nil {
			return
		}
		msg := stringifyLogArgs(args...)
		if msg == "" {
			return
		}
		logger.Print(msg)
	}
}

func stringifyLogArgs(args ...any) string {
	if len(args) == 0 {
		return ""
	}
	var builder strings.Builder
	for i, arg := range args {
		if i > 0 {
			builder.WriteByte(' ')
		}
		_, _ = fmt.Fprint(&builder, arg)
	}
	return builder.String()
}

func makeSleepHelper(ctx context.Context) func(any) {
	return func(value any) {
		duration := parseSleepDuration(value)
		if duration <= 0 {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(duration):
		}
	}
}

func parseSleepDuration(value any) time.Duration {
	switch v := value.(type) {
	case time.Duration:
		if v < 0 {
			return 0
		}
		return v
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0
		}
		dur, err := time.ParseDuration(trimmed)
		if err != nil {
			return 0
		}
		if dur < 0 {
			return 0
		}
		return dur
	case int:
		if v <= 0 {
			return 0
		}
		return time.Duration(v) * time.Millisecond
	case int64:
		if v <= 0 {
			return 0
		}
		return time.Duration(v) * time.Millisecond
	case float64:
		if v <= 0 {
			return 0
		}
		return time.Duration(v * float64(time.Millisecond))
	case float32:
		if v <= 0 {
			return 0
		}
		return time.Duration(float64(v) * float64(time.Millisecond))
	default:
		return 0
	}
}

type lambdaBridge struct {
	ctx    context.Context
	base   atomic.Pointer[core.BaseLambda]
	market schema.MarketKey
	signal schema.Signal
}

func newLambdaBridge(ctx context.Context) *lambdaBridge {
	bridge := new(lambdaBridge)
	bridge.ctx = ctx
	return bridge
}

func (b *lambdaBridge) attach(base *core.BaseLambda) {
	b.base.Store(base)
}

func (b *lambdaBridge) helpers() map[string]any {
	return map[string]any{
		"isTradingActive":   b.isTradingActive,
		"providers":         b.providers,
		"selectProvider":    b.selectProvider,
		"submitMarketOrder": b.submitMarketOrder,
		"submitOrder":       b.submitOrder,
		"getMarketState":    b.marketState,
		"getBidPrice":       b.bidPrice,
		"getAskPrice":       b.askPrice,
		"isDryRun":          b.isDryRun,
		"getLastPrice":      b.getLastPrice,
		"openOrderCount":    b.openOrderCount,
	}
}

func (b *lambdaBridge) quotePrices(reference string, adjustments ...string) (market.PricePair, error) {
	base := b.snapshot()
	if base == nil || !b.isTradingActive() {
		return market.PricePair{}, fmt.Errorf("lambda unavailable")
	}
	prices, err := base.QuotePrices(b.market, reference, adjustments...)
	if err != nil {
		return market.PricePair{}, fmt.Errorf("quote prices: %w", err)
	}
	return prices, nil
}

func (b *lambdaBridge) openOrderCount(side string) (int, error) {
	base := b.snapshot()
	if base == nil {
		return 0, fmt.Errorf("lambda unavailable")
	}
	direction, err := parseTradeSide(side)
	if err != nil {
		return 0, err
	}
	n, err := base.OpenOrderCount(b.market, direction)
	if err != nil {
		return 0, fmt.Errorf("open orders: %w", err)
	}
	return n, nil
}

func (b *lambdaBridge) snapshot() *core.BaseLambda {
	return b.base.Load()
}

func (b *lambdaBridge) isTradingActive() bool {
	base := b.snapshot()
	if base == nil {
		return false
	}
	return b.ctx.Err() == nil && base.IsTradingActive()
}

func (b *lambdaBridge) providers() []string {
	base := b.snapshot()
	if base == nil {
		return nil
	}
	return base.Providers()
}

func (b *lambdaBridge) isDryRun() bool {
	base := b.snapshot()
	if base == nil {
		return true
	}
	return base.IsDryRun()
}

func (b *lambdaBridge) getLastPrice() float64 {
	base := b.snapshot()
	if base == nil {
		return 0
	}
	return base.GetMarketState(b.market).LastPrice
}

func (b *lambdaBridge) bidPrice() float64 {
	base := b.snapshot()
	if base == nil {
		return 0
	}
	return base.GetMarketState(b.market).BidPrice
}

func (b *lambdaBridge) askPrice() float64 {
	base := b.snapshot()
	if base == nil {
		return 0
	}
	return base.GetMarketState(b.market).AskPrice
}

func (b *lambdaBridge) marketState() map[string]float64 {
	base := b.snapshot()
	if base == nil {
		return map[string]float64{}
	}
	state := base.GetMarketState(b.market)
	return map[string]float64{
		"last":      state.LastPrice,
		"bid":       state.BidPrice,
		"ask":       state.AskPrice,
		"spread":    state.Spread,
		"spreadPct": state.SpreadPct,
	}
}

func (b *lambdaBridge) selectProvider(seed any) (string, error) {
	base := b.snapshot()
	if base == nil {
		return "", fmt.Errorf("lambda unavailable")
	}
	provider, err := base.SelectProvider(convertSeed(seed))
	if err != nil {
		return "", fmt.Errorf("select provider: %w", err)
	}
	return provider, nil
}

func (b *lambdaBridge) submitMarketOrder(provider string, side any, quantity string, symbol ...string) error {
	return b.submit(provider, side, quantity, nil, symbol, true)
}

func (b *lambdaBridge) submitOrder(provider string, side any, quantity string, price any, symbol ...string) error {
	return b.submit(provider, side, quantity, price, symbol, false)
}

func (b *lambdaBridge) submit(provider string, side any, quantity string, price any, symbols []string, market bool) error {
	base := b.snapshot()
	if base == nil {
		return fmt.Errorf("lambda unavailable")
	}
	direction, err := parseTradeSide(side)
	if err != nil {
		return err
	}
	if strings.TrimSpace(provider) == "" {
		provider = b.market.Provider
	}
	symbol := b.market.Symbol
	if len(symbols) > 1 {
		return fmt.Errorf("provide one instrument symbol")
	}
	if len(symbols) == 1 {
		symbol = strings.TrimSpace(symbols[0])
		if symbol == "" {
			return fmt.Errorf("instrument symbol required")
		}
	}
	if market {
		err = base.SubmitMarketOrder(b.ctx, b.signal, provider, symbol, direction, quantity)
	} else {
		value, parseErr := parsePriceString(price)
		if parseErr != nil {
			return parseErr
		}
		err = base.SubmitOrder(b.ctx, b.signal, provider, symbol, direction, quantity, value)
	}
	if err != nil {
		return fmt.Errorf("submit order: %w", err)
	}
	return nil
}

func convertSeed(seed any) uint64 {
	switch v := seed.(type) {
	case uint64:
		return v
	case uint32:
		return uint64(v)
	case uint:
		return uint64(v)
	case int64:
		if v < 0 {
			return uint64(-v)
		}
		return uint64(v)
	case int:
		if v < 0 {
			return uint64(-v)
		}
		return uint64(v)
	case int32:
		if v < 0 {
			return uint64(-v)
		}
		return uint64(v)
	case float64:
		if v < 0 {
			return uint64(-v)
		}
		return uint64(v)
	case float32:
		if v < 0 {
			return uint64(-v)
		}
		return uint64(v)
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return monotonicSeed()
		}
		if parsed, err := strconv.ParseUint(trimmed, 10, 64); err == nil {
			return parsed
		}
		if parsedFloat, err := strconv.ParseFloat(trimmed, 64); err == nil {
			if parsedFloat < 0 {
				return uint64(-parsedFloat)
			}
			return uint64(parsedFloat)
		}
		return monotonicSeed()
	default:
		return monotonicSeed()
	}
}

func monotonicSeed() uint64 {
	now := time.Now().UnixNano()
	if now < 0 {
		return uint64(-now)
	}
	return uint64(now)
}

func parseTradeSide(side any) (schema.TradeSide, error) {
	switch v := side.(type) {
	case schema.TradeSide:
		if v == schema.TradeSideBuy || v == schema.TradeSideSell {
			return v, nil
		}
	case string:
		trimmed := strings.ToLower(strings.TrimSpace(v))
		switch trimmed {
		case "buy", "long", "bid":
			return schema.TradeSideBuy, nil
		case "sell", "short", "ask":
			return schema.TradeSideSell, nil
		}
	case float64:
		if v >= 0 {
			return schema.TradeSideBuy, nil
		}
		return schema.TradeSideSell, nil
	case float32:
		if v >= 0 {
			return schema.TradeSideBuy, nil
		}
		return schema.TradeSideSell, nil
	case int:
		if v >= 0 {
			return schema.TradeSideBuy, nil
		}
		return schema.TradeSideSell, nil
	case int64:
		if v >= 0 {
			return schema.TradeSideBuy, nil
		}
		return schema.TradeSideSell, nil
	case int32:
		if v >= 0 {
			return schema.TradeSideBuy, nil
		}
		return schema.TradeSideSell, nil
	case uint, uint32, uint64:
		return schema.TradeSideBuy, nil
	}
	return "", fmt.Errorf("invalid trade side %v", side)
}

func parsePriceString(value any) (*string, error) {
	if value == nil {
		return nil, nil
	}
	switch v := value.(type) {
	case *string:
		if v == nil {
			return nil, nil
		}
		trimmed := strings.TrimSpace(*v)
		if trimmed == "" {
			return nil, nil
		}
		return &trimmed, nil
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return nil, nil
		}
		return &trimmed, nil
	case float64:
		formatted := strconv.FormatFloat(v, 'f', -1, 64)
		return &formatted, nil
	case float32:
		formatted := strconv.FormatFloat(float64(v), 'f', -1, 64)
		return &formatted, nil
	case int:
		formatted := strconv.Itoa(v)
		return &formatted, nil
	case int64:
		formatted := strconv.FormatInt(v, 10)
		return &formatted, nil
	case int32:
		formatted := strconv.FormatInt(int64(v), 10)
		return &formatted, nil
	case uint:
		formatted := strconv.FormatUint(uint64(v), 10)
		return &formatted, nil
	case uint32:
		formatted := strconv.FormatUint(uint64(v), 10)
		return &formatted, nil
	case uint64:
		formatted := strconv.FormatUint(v, 10)
		return &formatted, nil
	default:
		return nil, fmt.Errorf("unsupported price type %T", value)
	}
}

func createHandler(instance *Instance, name string, env any) (*goja.Object, error) {
	value, err := instance.Call("create", env)
	if err != nil {
		instance.Close()
		return nil, fmt.Errorf("js strategy %s: create failed: %w", name, err)
	}
	object, ok := value.(*goja.Object)
	if !ok {
		instance.Close()
		return nil, fmt.Errorf("js strategy %s: create result not object", name)
	}

	return object, nil
}
