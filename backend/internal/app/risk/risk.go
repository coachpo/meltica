// Package risk provides runtime enforcement of trading risk limits and controls.
package risk

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/riskstore"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"golang.org/x/time/rate"

	"github.com/coachpo/meltica/internal/domain/schema"
)

var (
	// ErrKillSwitchEngaged is returned when trading is halted by the kill switch.
	ErrKillSwitchEngaged = errors.New("risk: kill switch engaged")
	// ErrCircuitBreakerOpen is returned while the circuit breaker cooldown is active.
	ErrCircuitBreakerOpen = errors.New("risk: circuit breaker open")
)

// BreachType identifies the category of a risk breach.
type BreachType string

const (
	// BreachTypeRateLimit indicates rate limiting was exceeded.
	BreachTypeRateLimit BreachType = "RATE_LIMIT"
	// BreachTypeOrderType denotes an unsupported order type was requested.
	BreachTypeOrderType BreachType = "ORDER_TYPE"
	// BreachTypeOrderValidation captures general validation failures.
	BreachTypeOrderValidation BreachType = "ORDER_VALIDATION"
	// BreachTypePriceBand signals that price bands were violated.
	BreachTypePriceBand BreachType = "PRICE_BAND"
	// BreachTypePositionLimit represents breaches of position limits.
	BreachTypePositionLimit BreachType = "POSITION_LIMIT"
	// BreachTypeNotionalLimit indicates notional exposure exceeded limits.
	BreachTypeNotionalLimit BreachType = "NOTIONAL_LIMIT"
	// BreachTypeConcurrency denotes concurrency limits were breached.
	BreachTypeConcurrency BreachType = "CONCURRENCY"
	// BreachTypeKillSwitch indicates a manual or automatic kill switch activation.
	BreachTypeKillSwitch BreachType = "KILL_SWITCH"
)

// BreachError captures structured metadata about a risk breach.
type BreachError struct {
	Type               BreachType
	Reason             string
	Details            map[string]string
	KillSwitchEngaged  bool
	CircuitBreakerOpen bool
	Err                error
}

// Error implements the error interface.
func (b *BreachError) Error() string {
	if b == nil {
		return ""
	}
	if b.Err != nil {
		return fmt.Sprintf("%s: %v", b.Reason, b.Err)
	}
	return b.Reason
}

// Unwrap returns the wrapped error.
func (b *BreachError) Unwrap() error {
	if b == nil {
		return nil
	}
	return b.Err
}

func newBreachError(t BreachType, reason string, err error, details map[string]string) *BreachError {
	var copied map[string]string
	if len(details) > 0 {
		copied = make(map[string]string, len(details))
		for k, v := range details {
			copied[k] = v
		}
	}
	return &BreachError{
		Type:               t,
		Reason:             reason,
		Details:            copied,
		KillSwitchEngaged:  false,
		CircuitBreakerOpen: false,
		Err:                err,
	}
}

// CircuitBreaker defines cascading halt behaviour for repeated breaches.
type CircuitBreaker struct {
	Enabled   bool
	Threshold int
	Cooldown  time.Duration
}

// Limits defines shared gateway controls, not per-strategy quotas.
type Limits struct {
	PreTrade            PreTrade
	MaxPositionSize     decimal.Decimal
	MaxNotionalValue    decimal.Decimal
	NotionalCurrency    string
	OrderThrottle       float64
	OrderBurst          int
	MaxConcurrentOrders int
	PriceBandPercent    float64
	AllowedOrderTypes   []schema.OrderType
	KillSwitchEnabled   bool
	MaxRiskBreaches     int
	CircuitBreaker      CircuitBreaker
}

type orderState struct {
	boundaries map[string]string
	conflicts  uint64
	external   string
	confirmed  bool
	signal     schema.Signal
	market     bool
	instance   string
	provider   string
	symbol     string
	side       schema.TradeSide
	quantity   decimal.Decimal
	filled     decimal.Decimal
	limitPx    decimal.Decimal
	generation uint64
}

// Manager enforces risk limits for trading strategies.
type Manager struct {
	limits Limits

	mu            sync.RWMutex
	limiter       *rate.Limiter
	symbolLimiter map[string]*rate.Limiter
	positions     map[string]decimal.Decimal
	notionals     map[string]decimal.Decimal
	marketPrices  map[schema.MarketKey]referencePrice
	orders        map[string]*orderState
	inflight      map[string]int
	allowedTypes  map[string]struct{}
	gate
}

func normalizeAllowedOrderTypes(types []schema.OrderType) []schema.OrderType {
	if len(types) == 0 {
		return nil
	}
	normalized := make([]schema.OrderType, 0, len(types))
	seen := make(map[string]struct{}, len(types))
	for _, raw := range types {
		trimmed := schema.OrderType(strings.TrimSpace(string(raw)))
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(string(trimmed))
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		normalized = append(normalized, trimmed)
	}
	return normalized
}

// NewManager creates a new risk manager with the given limits.
func NewManager(limits Limits) *Manager {
	m := new(Manager)
	m.pending = make(map[string]riskstore.Projection)
	m.revision = uuid.NewString()
	m.positions = make(map[string]decimal.Decimal)
	m.notionals = make(map[string]decimal.Decimal)
	m.marketPrices = make(map[schema.MarketKey]referencePrice)
	m.orders = make(map[string]*orderState)
	m.inflight = make(map[string]int)
	m.UpdateLimits(limits)
	return m
}

// UpdateLimits replaces the current limits and resets throttling state.
func (m *Manager) UpdateLimits(limits Limits) {
	m.mu.Lock()
	defer m.mu.Unlock()
	limitCopy := limits
	limitCopy.PreTrade.Orders = slices.Clone(limits.PreTrade.Orders)
	if len(limitCopy.AllowedOrderTypes) > 0 {
		limitCopy.AllowedOrderTypes = normalizeAllowedOrderTypes(limits.AllowedOrderTypes)
	}
	if m.limiter != nil && sameLimits(m.limits, limitCopy) {
		return
	}
	if m.limiter != nil {
		// A reviewed resume must not enable an unreviewed policy.
		prior := m.checkpoint()
		prior.Revision = ""
		defer m.commitGateLocked(prior)
	}
	m.generation++
	m.limits = limitCopy
	burst := limitCopy.OrderBurst
	if burst <= 0 {
		burst = 1
	}
	m.limiter = rate.NewLimiter(rate.Limit(limitCopy.OrderThrottle), burst)
	m.symbolLimiter = make(map[string]*rate.Limiter)
	m.allowedTypes = make(map[string]struct{}, len(limitCopy.AllowedOrderTypes))
	for _, ot := range limitCopy.AllowedOrderTypes {
		m.allowedTypes[strings.ToLower(string(ot))] = struct{}{}
	}
}

// ReserveOrder validates the request and reserves exposure until a definitive
// report. The caller persists the returned valuation price, including for
// market orders where the venue must not receive a limit price.
func (m *Manager) ReserveOrder(ctx context.Context, req *schema.OrderRequest) (decimal.Decimal, error) {
	if req == nil {
		return decimal.Zero, fmt.Errorf("nil order request")
	}

	if err := m.active(); err != nil {
		return decimal.Zero, err
	}
	global, perSymbol, generation, maxWait := m.limitersFor(req.Provider, req.Symbol)
	if req.GateVersion != 0 && generation != req.GateVersion {
		return decimal.Zero, ErrReservationChanged
	}
	if maxWait > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, maxWait)
		defer cancel()
	}
	if err := global.Wait(ctx); err != nil {
		return decimal.Zero, newBreachError(BreachTypeRateLimit, "order throttle limit exceeded", err, map[string]string{
			"scope": "global",
		})
	}

	if err := perSymbol.Wait(ctx); err != nil {
		return decimal.Zero, newBreachError(BreachTypeRateLimit, "symbol throttle limit exceeded", err, map[string]string{
			"scope":  "symbol",
			"symbol": req.Symbol,
		})
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	defer m.commitGateLocked(m.checkpoint())
	if err := m.activeLocked(time.Now()); err != nil {
		return decimal.Zero, err
	}

	if err := ctx.Err(); err != nil {
		return decimal.Zero, newBreachError(BreachTypeRateLimit, "order throttle wait interrupted", err, nil)
	}
	if m.generation != generation {
		return decimal.Zero, ErrReservationChanged
	}
	if err := m.enforceOrderTypeLocked(req.OrderType); err != nil {
		m.recordRiskBreachLocked(err)
		return decimal.Zero, err
	}

	if _, exists := m.orders[req.ClientOrderID]; req.ClientOrderID == "" || exists {
		return decimal.Zero, newBreachError(BreachTypeOrderValidation, "missing or duplicate client order ID", nil, nil)
	}
	if req.Side != schema.TradeSideBuy && req.Side != schema.TradeSideSell {
		return decimal.Zero, newBreachError(BreachTypeOrderValidation, "invalid trade side", nil, nil)
	}
	quantity, valid := funds.Amount(req.Quantity)
	if !valid || !quantity.IsPositive() {
		breach := newBreachError(BreachTypeOrderValidation, "invalid order quantity", nil, map[string]string{
			"quantity": req.Quantity,
		})
		m.recordRiskBreachLocked(breach)
		return decimal.Zero, breach
	}

	if err := ageBound("signal", time.Now(), req.Signal.At, m.limits.PreTrade.MaxSignalAge); err != nil {
		return decimal.Zero, err
	}
	price, err := m.resolveOrderPriceLocked(req)
	if err != nil {
		m.recordRiskBreachLocked(err)
		return decimal.Zero, err
	}

	if err := m.exposureLocked(req.ClientOrderID, req.Provider, req.Symbol, req.Side, quantity, price); err != nil {
		m.recordRiskBreachLocked(err)
		return decimal.Zero, err
	}

	if err := m.enforceConcurrencyLocked(req.Symbol); err != nil {
		m.recordRiskBreachLocked(err)
		return decimal.Zero, err
	}

	m.orders[req.ClientOrderID] = &orderState{
		boundaries: nil, conflicts: 0,
		external: "", confirmed: false, signal: req.Signal, market: req.OrderType == schema.OrderTypeMarket,
		instance: req.ConsumerID,
		provider: req.Provider,
		symbol:   req.Symbol,
		side:     req.Side,
		quantity: quantity,
		filled:   decimal.Zero,
		limitPx:  price, generation: m.generation,
	}
	return price, nil
}

func (m *Manager) exposureLocked(clientID, provider, symbol string, side schema.TradeSide, quantity, price decimal.Decimal) error {
	key := schema.MarketKey{Provider: provider, Symbol: symbol}
	if err := m.limits.PreTrade.orderLimit(key, quantity, quantity.Mul(price)); err != nil {
		return err
	}

	// Same-side orders can fill together. Opposite orders may never fill,
	// so they cannot offset the outstanding exposure.
	projected := m.positions[symbol].Add(signedQuantity(side, quantity))
	reserved := projected.Mul(price)
	for id, open := range m.orders {
		if id != clientID && open.symbol == symbol && open.side == side {
			remaining := signedQuantity(open.side, open.quantity.Sub(open.filled))
			projected = projected.Add(remaining)
			reserved = reserved.Add(remaining.Mul(open.limitPx))
		}
	}

	if m.limits.MaxPositionSize.GreaterThan(decimal.Zero) {
		if projected.Abs().GreaterThan(m.limits.MaxPositionSize) {
			breach := newBreachError(BreachTypePositionLimit, "projected position exceeds maximum", nil, map[string]string{
				"projectedPosition": projected.Abs().String(),
				"maxPosition":       m.limits.MaxPositionSize.String(),
			})
			return breach
		}
	}

	notional := decimal.Max(projected.Abs().Mul(price), reserved.Abs())
	if m.limits.MaxNotionalValue.GreaterThan(decimal.Zero) && notional.GreaterThan(m.limits.MaxNotionalValue) {
		breach := newBreachError(BreachTypeNotionalLimit, "projected notional exceeds maximum", nil, map[string]string{
			"projectedNotional": notional.String(),
			"maxNotional":       m.limits.MaxNotionalValue.String(),
		})
		return breach
	}

	return nil
}

type referencePrice struct {
	price  decimal.Decimal
	signal schema.Signal
}

// ObserveMarketPrice takes a provider-scoped mark before fanout. Replayed
// events cannot overwrite a more recent valuation.
func (m *Manager) ObserveMarketPrice(market schema.MarketKey, price decimal.Decimal, signal schema.Signal) {
	if price.LessThanOrEqual(decimal.Zero) {
		return
	}
	m.mu.Lock()
	if !signal.At.Before(m.marketPrices[market].signal.At) {
		m.marketPrices[market] = referencePrice{price: price, signal: signal}
	}
	m.mu.Unlock()
}

// Invalidate discards a one-sided or malformed price without discarding
// newer independent observations from a different feed.
func (m *Manager) Invalidate(key schema.MarketKey, source schema.Signal) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current := m.marketPrices[key]
	if current.signal.Feed == source.Feed && (source.At.UnixMilli() <= 0 || !source.At.Before(current.signal.At)) {
		delete(m.marketPrices, key)
	}
}

// ReleaseOrder cancels an unsubmitted or definitively rejected reservation.
func (m *Manager) ReleaseOrder(clientID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.pending[clientID]; exists {
		defer m.commitGateLocked(m.checkpoint())
		delete(m.pending, clientID)
	}
	if order, ok := m.orders[clientID]; ok {
		m.releaseOrderLocked(order.symbol)
		delete(m.orders, clientID)
	}
}

// HandleExecution accounts only reports belonging to this instance and venue.
// The return value indicates whether the reservation matched.
func (m *Manager) HandleExecution(instance, provider, symbol string, payload schema.ExecReportPayload) bool {
	return m.project(instance, provider, symbol, payload, false)
}

// ConfirmLookup is only for matching authenticated REST order queries.
// Outbox redelivery of an older ACK cannot validate a dirty restart.
func (m *Manager) ConfirmLookup(instance, provider, symbol string, payload schema.ExecReportPayload) bool {
	return m.project(instance, provider, symbol, payload, true)
}

func (m *Manager) project(instance, provider, symbol string, payload schema.ExecReportPayload, lookup bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	defer m.commitGateLocked(m.checkpoint())
	order, ok := m.orders[payload.ClientOrderID]
	if !ok || (instance != "" && order.instance != instance) || order.provider != provider || order.symbol != symbol {
		return false
	}

	filled := order.filled
	if payload.FilledQuantity != "" {
		value, err := decimal.NewFromString(payload.FilledQuantity)
		if err != nil || value.LessThan(order.filled) {
			return false
		}
		filled = value
	} else if payload.State == schema.ExecReportStatePARTIAL || payload.State == schema.ExecReportStateFILLED {
		return false
	}
	if payload.State.Terminal() && filled.LessThan(m.pending[payload.ClientOrderID].Quantity) {
		return false
	}
	if filled.GreaterThan(order.quantity) || payload.State == schema.ExecReportStateFILLED && !filled.Equal(order.quantity) {
		return false
	}
	if delta := filled.Sub(order.filled); delta.IsPositive() {
		price := order.limitPx
		if avg, err := decimal.NewFromString(payload.AvgFillPrice); err == nil && avg.IsPositive() {
			price = avg
		}
		m.applyFillLocked(order.symbol, order.side, delta, price)
		order.filled = filled
		if !payload.State.Terminal() && payload.AvgFillPrice != "" {
			// A later failed BEGIN cannot read the row. Preserve all prior
			// verified prices, even when a lookup collapsed several fills.
			proofs, ok := orderstore.MergeFills(order.boundaries, payload)
			if ok {
				maps.Copy(proofs, m.pending[payload.ClientOrderID].Boundaries)
				order.boundaries = proofs
			}
		}
	}

	if payload.ExchangeOrderID != "" {
		order.external = payload.ExchangeOrderID
	}
	order.confirmed = true
	// A duplicate ACK cannot clear a failed projection for a later
	// partial or terminal report.
	pending := m.pending[payload.ClientOrderID]
	if payload.State.Terminal() || (lookup || !pending.NeedsLookup) && !pending.Terminal && filled.GreaterThanOrEqual(pending.Quantity) && (payload.State == schema.ExecReportStateACK || payload.State == schema.ExecReportStatePARTIAL) {
		delete(m.pending, payload.ClientOrderID)
	}
	if payload.State.Terminal() {
		m.releaseOrderLocked(order.symbol)
		delete(m.orders, payload.ClientOrderID)
	}

	if payload.State == schema.ExecReportStateREJECTED && (m.limits.KillSwitchEnabled || m.limits.CircuitBreaker.Enabled) {
		reason := "order rejected"
		if payload.RejectReason != nil {
			reason = fmt.Sprintf("order rejected: %s", *payload.RejectReason)
		}
		m.recordRiskBreachLocked(errors.New(reason))
	}
	return true
}

// Limits returns a copy of the currently enforced limits.
func (m *Manager) Limits() Limits {
	m.mu.RLock()
	defer m.mu.RUnlock()
	limitCopy := m.limits
	limitCopy.PreTrade.Orders = slices.Clone(m.limits.PreTrade.Orders)
	if len(limitCopy.AllowedOrderTypes) > 0 {
		limitCopy.AllowedOrderTypes = append([]schema.OrderType(nil), limitCopy.AllowedOrderTypes...)
	}
	return limitCopy
}

func (m *Manager) limitersFor(provider, symbol string) (*rate.Limiter, *rate.Limiter, uint64, time.Duration) {
	key := provider + "::" + symbol
	m.mu.Lock()
	defer m.mu.Unlock()
	lim, ok := m.symbolLimiter[key]
	if !ok {
		burst := m.limits.OrderBurst
		if burst <= 0 {
			burst = 1
		}
		lim = rate.NewLimiter(rate.Limit(m.limits.OrderThrottle), burst)
		m.symbolLimiter[key] = lim
	}
	return m.limiter, lim, m.generation, m.limits.PreTrade.MaxThrottleWait
}

func (m *Manager) enforceOrderTypeLocked(orderType schema.OrderType) error {
	if len(m.allowedTypes) == 0 {
		return nil
	}
	if _, ok := m.allowedTypes[strings.ToLower(string(orderType))]; ok {
		return nil
	}
	return newBreachError(BreachTypeOrderType, fmt.Sprintf("order type %s not allowed", orderType), nil, map[string]string{
		"orderType": string(orderType),
	})
}

func (m *Manager) resolveOrderPriceLocked(req *schema.OrderRequest) (decimal.Decimal, error) {
	key := schema.MarketKey{Provider: req.Provider, Symbol: req.Symbol}
	reference := m.marketPrices[key].price
	if err := ageBound("reference price", time.Now(), m.marketPrices[key].signal.At, m.limits.PreTrade.MaxPriceAge); err != nil {
		return decimal.Zero, err
	}
	if req.Price == nil {
		if strings.EqualFold(string(req.OrderType), string(schema.OrderTypeLimit)) {
			return decimal.Zero, newBreachError(BreachTypeOrderValidation, "limit order requires price", nil, nil)
		}
		if !reference.IsPositive() {
			return decimal.Zero, missingPrice(key)
		}
		return reference, nil
	}
	price, valid := funds.Amount(*req.Price)
	if !valid || !price.IsPositive() {
		return decimal.Zero, newBreachError(BreachTypeOrderValidation, "order price must be positive", nil, nil)
	}
	return m.bandLocked(key, reference, price)
}

func (m *Manager) bandLocked(key schema.MarketKey, reference, price decimal.Decimal) (decimal.Decimal, error) {
	if m.limits.PriceBandPercent <= 0 {
		return price, nil
	}
	// A proposed price is not an independent reference for its own band.
	if !reference.IsPositive() {
		return decimal.Zero, missingPrice(key)
	}
	delta := reference.Mul(decimal.NewFromFloat(m.limits.PriceBandPercent).Shift(-2))
	upper, lower := reference.Add(delta), reference.Sub(delta)
	if price.GreaterThan(upper) || price.LessThan(lower) {
		return decimal.Zero, newBreachError(BreachTypePriceBand, "price outside allowable band", nil, map[string]string{
			"price":       price.String(),
			"bandLower":   lower.String(),
			"bandUpper":   upper.String(),
			"symbol":      key.Symbol,
			"bandPercent": fmt.Sprintf("%.4f", m.limits.PriceBandPercent),
		})
	}
	return price, nil
}

func missingPrice(market schema.MarketKey) error {
	return newBreachError(BreachTypeOrderValidation, "market price unavailable", nil, map[string]string{"symbol": market.Symbol, "provider": market.Provider})
}

func (m *Manager) enforceConcurrencyLocked(symbol string) error {
	if m.limits.MaxConcurrentOrders <= 0 {
		m.inflight[symbol]++
		return nil
	}
	current := m.inflight[symbol]
	if current >= m.limits.MaxConcurrentOrders {
		return newBreachError(BreachTypeConcurrency, "max concurrent orders exceeded", nil, map[string]string{
			"current": fmt.Sprintf("%d", current),
			"max":     fmt.Sprintf("%d", m.limits.MaxConcurrentOrders),
			"symbol":  symbol,
		})
	}
	m.inflight[symbol] = current + 1
	return nil
}

func (m *Manager) releaseOrderLocked(symbol string) {
	if current := m.inflight[symbol]; current > 0 {
		m.inflight[symbol] = current - 1
	}
}

func (m *Manager) applyFillLocked(symbol string, side schema.TradeSide, fillQty, fillPrice decimal.Decimal) {
	if fillQty.LessThanOrEqual(decimal.Zero) {
		return
	}
	change := signedQuantity(side, fillQty)
	position := m.positions[symbol]
	position = position.Add(change)
	m.positions[symbol] = position
	notional := position.Abs().Mul(fillPrice)
	m.notionals[symbol] = notional
	if m.limits.MaxPositionSize.GreaterThan(decimal.Zero) && position.Abs().GreaterThan(m.limits.MaxPositionSize) {
		breach := newBreachError(BreachTypePositionLimit, "post-fill position exceeds maximum", nil, map[string]string{
			"position":    position.Abs().String(),
			"maxPosition": m.limits.MaxPositionSize.String(),
			"symbol":      symbol,
		})
		m.recordRiskBreachLocked(breach)
		if m.limits.KillSwitchEnabled {
			m.engageKillSwitchLocked(breach.Error())
		}
	}
	if m.limits.MaxNotionalValue.GreaterThan(decimal.Zero) && notional.GreaterThan(m.limits.MaxNotionalValue) {
		breach := newBreachError(BreachTypeNotionalLimit, "post-fill notional exceeds maximum", nil, map[string]string{
			"notional":    notional.String(),
			"maxNotional": m.limits.MaxNotionalValue.String(),
			"symbol":      symbol,
		})
		m.recordRiskBreachLocked(breach)
		if m.limits.KillSwitchEnabled {
			m.engageKillSwitchLocked(breach.Error())
		}
	}
}

func (m *Manager) recordRiskBreachLocked(err error) {
	if err == nil {
		return
	}
	now := time.Now()
	if m.latch == "" && !m.cooldownUntil.IsZero() && !now.Before(m.cooldownUntil) {
		m.failureCount = 0
		m.cooldownUntil = time.Time{}
		m.killReason = ""
	}
	m.failureCount++
	var breach *BreachError
	if errors.As(err, &breach) {
		if breach != nil && len(breach.Details) == 0 {
			breach.Details = make(map[string]string)
		}
	}
	reason := err.Error()
	if m.limits.KillSwitchEnabled && m.limits.MaxRiskBreaches > 0 && m.failureCount >= m.limits.MaxRiskBreaches {
		m.engageKillSwitchLocked(fmt.Sprintf("risk breach threshold reached: %s", reason))
	}
	if cb := m.limits.CircuitBreaker; m.latch == "" && cb.Enabled && cb.Threshold > 0 && m.failureCount >= cb.Threshold {
		m.killReason = fmt.Sprintf("circuit breaker threshold reached: %s", reason)
		m.cooldownUntil = now.Add(cb.Cooldown)
	}
	if breach != nil {
		breach.KillSwitchEngaged = m.latch != ""
		breach.CircuitBreakerOpen = m.latch == "" && time.Now().Before(m.cooldownUntil)
	}
}

func (m *Manager) engageKillSwitchLocked(reason string) {
	if m.latch == "" {
		m.latch = "automatic"
	}
	m.killReason = reason
	m.cooldownUntil = time.Time{}
}

func signedQuantity(side schema.TradeSide, qty decimal.Decimal) decimal.Decimal {
	switch side {
	case schema.TradeSideSell:
		return qty.Neg()
	case schema.TradeSideBuy:
		return qty
	default:
		return qty
	}
}

// Identical settings are not a change of authorization policy.
func sameLimits(a, b Limits) bool { return reflect.DeepEqual(a, b) }
