package risk

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/coachpo/meltica/internal/domain/schema"
)

// ParseLimits validates raw risk-limit fields and returns executable limits.
func ParseLimits(input schema.RiskConfig) (Limits, error) {
	maxPositionSize, err := parsePositiveDecimal("maxPositionSize", input.MaxPositionSize)
	if err != nil {
		return Limits{}, err
	}
	maxNotionalValue, err := parsePositiveDecimal("maxNotionalValue", input.MaxNotionalValue)
	if err != nil {
		return Limits{}, err
	}
	notionalCurrency := strings.TrimSpace(input.NotionalCurrency)
	if notionalCurrency == "" {
		return Limits{}, fmt.Errorf("notionalCurrency required")
	}
	if input.OrderThrottle <= 0 || math.IsNaN(input.OrderThrottle) || math.IsInf(input.OrderThrottle, 0) {
		return Limits{}, fmt.Errorf("orderThrottle must be > 0")
	}
	if input.OrderBurst <= 0 {
		return Limits{}, fmt.Errorf("orderBurst must be > 0")
	}
	if input.MaxConcurrentOrders < 0 {
		return Limits{}, fmt.Errorf("maxConcurrentOrders must be >= 0")
	}
	if input.PriceBandPercent < 0 || math.IsNaN(input.PriceBandPercent) || math.IsInf(input.PriceBandPercent, 0) {
		return Limits{}, fmt.Errorf("priceBandPercent must be >= 0")
	}
	if input.MaxRiskBreaches < 0 {
		return Limits{}, fmt.Errorf("maxRiskBreaches must be >= 0")
	}
	if input.CircuitBreaker.Threshold < 0 {
		return Limits{}, fmt.Errorf("circuitBreaker.threshold must be >= 0")
	}

	cooldown, err := parseCircuitBreakerCooldown(input.CircuitBreaker)
	if err != nil {
		return Limits{}, err
	}

	if input.CircuitBreaker.Enabled && input.CircuitBreaker.Threshold == 0 {
		return Limits{}, fmt.Errorf("circuitBreaker.threshold must be > 0 when enabled")
	}
	allowed := parseAllowedOrderTypes(input.AllowedOrderTypes)
	if len(input.AllowedOrderTypes) > 0 && len(allowed) == 0 {
		return Limits{}, fmt.Errorf("allowedOrderTypes cannot contain only empty values")
	}

	pre, err := parsePreTrade(input.PreTrade)
	if err != nil {
		return Limits{}, err
	}
	return Limits{
		PreTrade:            pre,
		MaxPositionSize:     maxPositionSize,
		MaxNotionalValue:    maxNotionalValue,
		NotionalCurrency:    notionalCurrency,
		OrderThrottle:       input.OrderThrottle,
		OrderBurst:          input.OrderBurst,
		MaxConcurrentOrders: input.MaxConcurrentOrders,
		PriceBandPercent:    input.PriceBandPercent,
		AllowedOrderTypes:   allowed,
		KillSwitchEnabled:   input.KillSwitchEnabled,
		MaxRiskBreaches:     input.MaxRiskBreaches,
		CircuitBreaker: CircuitBreaker{
			Enabled:   input.CircuitBreaker.Enabled,
			Threshold: input.CircuitBreaker.Threshold,
			Cooldown:  cooldown,
		},
	}, nil
}

func parsePositiveDecimal(field, value string) (decimal.Decimal, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return decimal.Zero, fmt.Errorf("%s required", field)
	}
	parsed, err := decimal.NewFromString(trimmed)
	if err != nil {
		return decimal.Zero, fmt.Errorf("%s must be a valid decimal number: %w", field, err)
	}
	if parsed.Exponent() < -16383 || parsed.Exponent() > 131071 {
		return decimal.Zero, fmt.Errorf("%s outside numeric precision", field)
	}
	if parsed.Cmp(decimal.Zero) <= 0 {
		return decimal.Zero, fmt.Errorf("%s must be greater than 0", field)
	}
	return parsed, nil
}

func parseCircuitBreakerCooldown(input schema.CircuitBreakerConfig) (time.Duration, error) {
	trimmed := strings.TrimSpace(input.Cooldown)
	if input.Enabled && trimmed == "" {
		return 0, fmt.Errorf("circuitBreaker.cooldown required when enabled")
	}
	if trimmed == "" {
		return 0, nil
	}
	parsed, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("circuitBreaker.cooldown must be a valid duration: %w", err)
	}
	if parsed < 0 || input.Enabled && parsed == 0 {
		return 0, fmt.Errorf("circuitBreaker.cooldown must be positive when enabled and never negative")
	}
	return parsed, nil
}

func parseAllowedOrderTypes(types []string) []schema.OrderType {
	if len(types) == 0 {
		return nil
	}
	allowed := make([]schema.OrderType, 0, len(types))
	seen := make(map[string]struct{}, len(types))
	for _, raw := range types {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		allowed = append(allowed, schema.OrderType(trimmed))
	}
	if len(allowed) == 0 {
		return nil
	}
	return allowed
}

// Config returns a complete wire representation of the active controls.
func (limits Limits) Config() schema.RiskConfig {
	allowed := make([]string, 0, len(limits.AllowedOrderTypes))
	for _, ot := range limits.AllowedOrderTypes {
		allowed = append(allowed, string(ot))
	}
	cooldown := ""
	if limits.CircuitBreaker.Cooldown > 0 {
		cooldown = limits.CircuitBreaker.Cooldown.String()
	}
	return schema.RiskConfig{
		PreTrade:            limits.PreTrade.config(),
		MaxPositionSize:     limits.MaxPositionSize.String(),
		MaxNotionalValue:    limits.MaxNotionalValue.String(),
		NotionalCurrency:    limits.NotionalCurrency,
		OrderThrottle:       limits.OrderThrottle,
		OrderBurst:          limits.OrderBurst,
		MaxConcurrentOrders: limits.MaxConcurrentOrders,
		PriceBandPercent:    limits.PriceBandPercent,
		AllowedOrderTypes:   allowed,
		KillSwitchEnabled:   limits.KillSwitchEnabled,
		MaxRiskBreaches:     limits.MaxRiskBreaches,
		CircuitBreaker: schema.CircuitBreakerConfig{
			Enabled:   limits.CircuitBreaker.Enabled,
			Threshold: limits.CircuitBreaker.Threshold,
			Cooldown:  cooldown,
		},
	}
}
