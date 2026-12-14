// Package runtime manages lambda lifecycle orchestration and strategy execution.
package runtime

import (
	"context"
	"fmt"
	"strings"

	venue "github.com/coachpo/meltica/internal/domain/spot"

	"github.com/coachpo/meltica/internal/app/spot"

	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/domain/schema"
)

func parseRiskConfig(cfg schema.RiskConfig) (risk.Limits, error) {
	limits, err := risk.ParseLimits(cfg)
	if err != nil {
		return risk.Limits{}, fmt.Errorf("parse risk config: %w", err)
	}
	return limits, nil
}

// RiskSnapshot reports configured limits alongside current halt state.
func (m *Manager) RiskSnapshot() (schema.RiskConfig, risk.State) { return m.riskManager.Snapshot() }

// RiskLimits returns the currently applied risk limits.
func (m *Manager) RiskLimits() risk.Limits {
	return m.riskManager.Limits()
}

// UpdateRiskLimits applies new risk limits across strategy instances.
func (m *Manager) UpdateRiskLimits(limits risk.Limits) {
	m.riskManager.UpdateLimits(limits)
	if m.logger != nil {
		allowed := "none"
		if len(limits.AllowedOrderTypes) > 0 {
			names := make([]string, 0, len(limits.AllowedOrderTypes))
			for _, ot := range limits.AllowedOrderTypes {
				names = append(names, string(ot))
			}
			allowed = strings.Join(names, ",")
		}
		m.logger.Printf(
			"risk limits applied: throttle=%.2f burst=%d maxPosition=%s maxNotional=%s concurrent=%d killSwitch=%t priceBand=%.2f allowedTypes=%s circuitBreaker(enabled=%t threshold=%d cooldown=%s)",
			limits.OrderThrottle,
			limits.OrderBurst,
			limits.MaxPositionSize.String(),
			limits.MaxNotionalValue.String(),
			limits.MaxConcurrentOrders,
			limits.KillSwitchEnabled,
			limits.PriceBandPercent,
			allowed,
			limits.CircuitBreaker.Enabled,
			limits.CircuitBreaker.Threshold,
			limits.CircuitBreaker.Cooldown,
		)
	}
}

// ApplyRiskConfig converts the supplied risk configuration into limits and applies them.
func (m *Manager) ApplyRiskConfig(cfg schema.RiskConfig) (risk.Limits, error) {
	limits, err := parseRiskConfig(cfg)
	if err != nil {
		return risk.Limits{}, fmt.Errorf("parse risk config: %w", err)
	}
	m.UpdateRiskLimits(limits)
	return limits, nil
}

// HaltOrders blocks new real gateway orders without canceling venue orders.
func (m *Manager) HaltOrders() (risk.State, error) {
	state, err := m.riskManager.HaltOrders()
	if err != nil {
		return state, fmt.Errorf("halt orders: %w", err)
	}
	return state, nil
}

// ResumeOrders clears the exact latch last reviewed by the operator.
func (m *Manager) ResumeOrders(revision string) (risk.State, error) {
	state, err := m.riskManager.ResumeOrders(revision)
	if err != nil {
		return state, fmt.Errorf("resume orders: %w", err)
	}
	return state, nil
}

// ReconcileOrders reads verified order status without starting a provider.
func (m *Manager) ReconcileOrders(ctx context.Context, name string, reviewed venue.Venue) (spot.Result, error) {
	result, err := m.spot.Reconcile(ctx, name, reviewed)
	if err != nil {
		return result, fmt.Errorf("reconcile orders: %w", err)
	}
	return result, nil
}
