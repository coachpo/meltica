package schema

import (
	"bytes"
	"fmt"

	json "github.com/goccy/go-json"
)

// CircuitBreakerConfig describes cascading halt behaviour for repeated risk breaches.
type CircuitBreakerConfig struct {
	Enabled   bool   `yaml:"enabled" json:"enabled"`
	Threshold int    `yaml:"threshold" json:"threshold"`
	Cooldown  string `yaml:"cooldown" json:"cooldown"`
}

// PreTradeConfig is opt-in. Durations use Go duration syntax; an empty
// duration or decimal disables that one extra bound, never venue checks.
type PreTradeConfig struct {
	MaxSignalAge    string             `yaml:"maxSignalAge" json:"maxSignalAge"`
	MaxPriceAge     string             `yaml:"maxPriceAge" json:"maxPriceAge"`
	MaxBalanceAge   string             `yaml:"maxBalanceAge" json:"maxBalanceAge"`
	MaxThrottleWait string             `yaml:"maxThrottleWait" json:"maxThrottleWait"`
	Orders          []OrderLimitConfig `yaml:"orders" json:"orders"`
}

// OrderLimitConfig caps a single order in base and native quote units.
type OrderLimitConfig struct {
	Provider    string `yaml:"provider" json:"provider"`
	Symbol      string `yaml:"symbol" json:"symbol"`
	MaxQuantity string `yaml:"maxQuantity" json:"maxQuantity"`
	MaxNotional string `yaml:"maxNotional" json:"maxNotional"`
}

// RiskConfig defines the gateway-wide risk parameters.
type RiskConfig struct {
	PreTrade            PreTradeConfig       `yaml:"preTrade" json:"preTrade"`
	MaxPositionSize     string               `yaml:"maxPositionSize" json:"maxPositionSize"`
	MaxNotionalValue    string               `yaml:"maxNotionalValue" json:"maxNotionalValue"`
	NotionalCurrency    string               `yaml:"notionalCurrency" json:"notionalCurrency"`
	OrderThrottle       float64              `yaml:"orderThrottle" json:"orderThrottle"`
	OrderBurst          int                  `yaml:"orderBurst" json:"orderBurst"`
	MaxConcurrentOrders int                  `yaml:"maxConcurrentOrders" json:"maxConcurrentOrders"`
	PriceBandPercent    float64              `yaml:"priceBandPercent" json:"priceBandPercent"`
	AllowedOrderTypes   []string             `yaml:"allowedOrderTypes" json:"allowedOrderTypes"`
	KillSwitchEnabled   bool                 `yaml:"killSwitchEnabled" json:"killSwitchEnabled"`
	MaxRiskBreaches     int                  `yaml:"maxRiskBreaches" json:"maxRiskBreaches"`
	CircuitBreaker      CircuitBreakerConfig `yaml:"circuitBreaker" json:"circuitBreaker"`
}

// UnmarshalJSON requires a full replacement. Missing false/zero fields must
// never silently disable controls during a PUT or a context restore.
func (cfg *RiskConfig) UnmarshalJSON(data []byte) error {
	fields, err := riskFields(data, "risk", "maxPositionSize", "maxNotionalValue", "notionalCurrency", "orderThrottle", "orderBurst", "maxConcurrentOrders", "priceBandPercent", "allowedOrderTypes", "killSwitchEnabled", "maxRiskBreaches", "circuitBreaker", "preTrade")
	if err != nil {
		return err
	}
	if _, err := riskFields(fields["circuitBreaker"], "circuitBreaker", "enabled", "threshold", "cooldown"); err != nil {
		return err
	}
	pre, err := riskFields(fields["preTrade"], "preTrade", "maxSignalAge", "maxPriceAge", "maxThrottleWait", "maxBalanceAge", "orders")
	if err != nil {
		return err
	}
	var orders []json.RawMessage
	if err := json.Unmarshal(pre["orders"], &orders); err != nil {
		return fmt.Errorf("preTrade.orders: %w", err)
	}
	for i, raw := range orders {
		if _, err := riskFields(raw, fmt.Sprintf("preTrade.orders[%d]", i), "provider", "symbol", "maxQuantity", "maxNotional"); err != nil {
			return err
		}
	}
	type wire RiskConfig
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode((*wire)(cfg)); err != nil {
		return fmt.Errorf("decode risk: %w", err)
	}
	return nil
}

func riskFields(data []byte, name string, keys ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, fmt.Errorf("%s must be an object: %w", name, err)
	}
	for _, key := range keys {
		if raw := fields[key]; len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
			return nil, fmt.Errorf("%s.%s required", name, key)
		}
	}
	if len(fields) != len(keys) {
		return nil, fmt.Errorf("%s has unknown fields", name)
	}
	return fields, nil
}
