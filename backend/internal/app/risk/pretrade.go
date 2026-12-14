package risk

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/shopspring/decimal"
)

// PreTrade contains only optional operator-selected extra bounds. No
// defaults are inferred from instrument filters or another venue's units.
type PreTrade struct {
	MaxSignalAge, MaxPriceAge, MaxBalanceAge, MaxThrottleWait time.Duration
	Orders                                                    []OrderLimit
}

// OrderLimit is scoped to an exact provider alias and canonical instrument.
type OrderLimit struct {
	Market                   schema.MarketKey
	MaxQuantity, MaxNotional decimal.Decimal
}

func parsePreTrade(raw schema.PreTradeConfig) (PreTrade, error) {
	var p PreTrade
	for _, field := range []struct {
		name, raw string
		into      *time.Duration
	}{
		{"maxSignalAge", raw.MaxSignalAge, &p.MaxSignalAge},
		{"maxPriceAge", raw.MaxPriceAge, &p.MaxPriceAge},
		{"maxBalanceAge", raw.MaxBalanceAge, &p.MaxBalanceAge},
		{"maxThrottleWait", raw.MaxThrottleWait, &p.MaxThrottleWait},
	} {
		value := strings.TrimSpace(field.raw)
		if value == "" {
			continue
		}
		d, err := time.ParseDuration(value)
		if err != nil || d <= 0 {
			return p, fmt.Errorf("preTrade.%s must be empty or a positive duration", field.name)
		}
		*field.into = d
	}
	for i, c := range raw.Orders {
		var limit OrderLimit
		limit.Market = schema.MarketKey{Provider: strings.TrimSpace(c.Provider), Symbol: strings.ToUpper(strings.TrimSpace(c.Symbol))}
		if limit.Market.Provider == "" || limit.Market.Provider == "." || limit.Market.Provider == ".." || strings.Contains(limit.Market.Provider, "/") || limit.Market.Symbol == "" {
			return p, fmt.Errorf("preTrade.orders[%d]: provider and symbol required", i)
		}
		if slices.ContainsFunc(p.Orders, func(other OrderLimit) bool { return other.Market == limit.Market }) {
			return p, fmt.Errorf("preTrade.orders[%d]: duplicate provider and symbol", i)
		}
		var err error
		if strings.TrimSpace(c.MaxQuantity) != "" {
			limit.MaxQuantity, err = parsePositiveDecimal("maxQuantity", c.MaxQuantity)
			if err != nil {
				return p, fmt.Errorf("preTrade.orders[%d]: %w", i, err)
			}
		}
		if strings.TrimSpace(c.MaxNotional) != "" {
			limit.MaxNotional, err = parsePositiveDecimal("maxNotional", c.MaxNotional)
			if err != nil {
				return p, fmt.Errorf("preTrade.orders[%d]: %w", i, err)
			}
		}
		if !limit.MaxQuantity.IsPositive() && !limit.MaxNotional.IsPositive() {
			return p, fmt.Errorf("preTrade.orders[%d]: maxQuantity or maxNotional required", i)
		}
		p.Orders = append(p.Orders, limit)
	}
	return p, nil
}

func (p PreTrade) config() schema.PreTradeConfig {
	duration := func(d time.Duration) string {
		if d > 0 {
			return d.String()
		}
		return ""
	}
	value := func(d decimal.Decimal) string {
		if d.IsPositive() {
			return d.String()
		}
		return ""
	}
	out := schema.PreTradeConfig{
		MaxSignalAge: duration(p.MaxSignalAge), MaxPriceAge: duration(p.MaxPriceAge),
		MaxBalanceAge: duration(p.MaxBalanceAge), MaxThrottleWait: duration(p.MaxThrottleWait),
		Orders: make([]schema.OrderLimitConfig, 0, len(p.Orders)),
	}
	for _, cap := range p.Orders {
		out.Orders = append(out.Orders, schema.OrderLimitConfig{
			Provider: cap.Market.Provider, Symbol: cap.Market.Symbol, MaxQuantity: value(cap.MaxQuantity), MaxNotional: value(cap.MaxNotional),
		})
	}
	return out
}

func ageBound(name string, now, at time.Time, maximum time.Duration) error {
	if maximum <= 0 {
		return nil
	}
	if at.IsZero() || at.After(now) {
		return newBreachError(BreachTypeOrderValidation, name+" time unavailable", nil, nil)
	}
	if now.Sub(at) > maximum {
		return newBreachError(BreachTypeOrderValidation, name+" expired", nil, map[string]string{"maxAge": maximum.String()})
	}
	return nil
}

// CheckQuoteTime applies the existing optional reference lifetime to the
// book underlying a script's midpoint, not the timestamp of a later trade.
func (m *Manager) CheckQuoteTime(at time.Time) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return ageBound("book price", time.Now(), at, m.limits.PreTrade.MaxPriceAge)
}

func (p PreTrade) orderLimit(market schema.MarketKey, quantity, notional decimal.Decimal) error {
	for _, bound := range p.Orders {
		if bound.Market != market {
			continue
		}
		if bound.MaxQuantity.IsPositive() && quantity.GreaterThan(bound.MaxQuantity) {
			return newBreachError(BreachTypeOrderValidation, "order quantity exceeds maximum", nil, map[string]string{"quantity": quantity.String(), "maxQuantity": bound.MaxQuantity.String()})
		}
		if bound.MaxNotional.IsPositive() && notional.GreaterThan(bound.MaxNotional) {
			return newBreachError(BreachTypeNotionalLimit, "order notional exceeds maximum", nil, map[string]string{"notional": notional.String(), "maxNotional": bound.MaxNotional.String()})
		}
		break
	}
	return nil
}

// SpotDecision carries a monotonically increasing valuation. An increase
// must be durably acknowledged and checked again before sending.
type SpotDecision struct {
	Reference   schema.Signal
	IncreasedTo string
}

// CheckSpot revalidates the current reservation at the live send boundary.
// A market order uses the higher of its mark and the observed executable
// valuation for the notional checks. Neither is a guaranteed fill price.
func (m *Manager) CheckSpot(ctx context.Context, id string, marketValue decimal.Decimal, balanceAt, quoteAt time.Time) (SpotDecision, error) {
	var none SpotDecision
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkDispatchLocked(ctx, id); err != nil {
		return none, err
	}
	o := m.orders[id]
	key := schema.MarketKey{Provider: o.provider, Symbol: o.symbol}
	mark := m.marketPrices[key]
	if !mark.price.IsPositive() {
		return none, missingPrice(key)
	}
	now := time.Now()
	if err := ageBound("reference price", now, mark.signal.At, m.limits.PreTrade.MaxPriceAge); err != nil {
		return none, err
	}
	if err := ageBound("account balance", now, balanceAt, m.limits.PreTrade.MaxBalanceAge); err != nil {
		return none, err
	}
	if o.market || !quoteAt.IsZero() {
		if err := ageBound("venue price", now, quoteAt, m.limits.PreTrade.MaxPriceAge); err != nil {
			return none, err
		}
	}
	defer m.commitGateLocked(m.checkpoint())
	price := o.limitPx
	if o.market {
		if !marketValue.IsPositive() {
			return none, missingPrice(key)
		}
		price = decimal.Max(price, marketValue, mark.price)
	} else if _, err := m.bandLocked(key, mark.price, o.limitPx); err != nil {
		m.recordRiskBreachLocked(err)
		return none, err
	}
	if err := m.exposureLocked(id, o.provider, o.symbol, o.side, o.quantity, price); err != nil {
		m.recordRiskBreachLocked(err)
		return none, err
	}
	if price.GreaterThan(o.limitPx) {
		o.limitPx = price
		return SpotDecision{Reference: mark.signal, IncreasedTo: price.String()}, nil
	}
	return SpotDecision{Reference: mark.signal, IncreasedTo: ""}, nil
}

// Reference returns the feed token for the current independent valuation.
func (m *Manager) Reference(key schema.MarketKey) schema.Signal {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.marketPrices[key].signal
}
