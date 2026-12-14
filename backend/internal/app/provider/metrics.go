package provider

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/coachpo/meltica/internal/infra/telemetry"
)

// Sample all currencies and the gateway clock together. An exporter can
// retain old observations after an alias is removed or reused. Only data
// carrying the same collection timestamp are part of the current snapshot.
type balanceSampler interface {
	SampleBalances(func(session, currency string, total, available float64))
}

type balanceGauges struct {
	sampled, clock   metric.Int64ObservableGauge
	total, available metric.Float64ObservableGauge
}

func (b *balanceGauges) init(meter metric.Meter) error {
	var err error
	b.clock, err = meter.Int64ObservableGauge("gateway.observed", metric.WithDescription("Gateway collection time in Unix milliseconds"), metric.WithUnit("ms"))
	if err != nil {
		return fmt.Errorf("gateway sample clock: %w", err)
	}
	b.sampled, err = meter.Int64ObservableGauge("provider.balance.observed", metric.WithDescription("Balance collection time, not exchange event time"), metric.WithUnit("ms"))
	if err != nil {
		return fmt.Errorf("balance sample clock: %w", err)
	}
	b.total, err = meter.Float64ObservableGauge("provider.balance.total", metric.WithDescription("Total balance in units of the reported asset"), metric.WithUnit("{asset}"))
	if err != nil {
		return fmt.Errorf("total balance metric: %w", err)
	}
	b.available, err = meter.Float64ObservableGauge("provider.balance.available", metric.WithDescription("Free balance in units of the reported asset"), metric.WithUnit("{asset}"))
	if err != nil {
		return fmt.Errorf("available balance metric: %w", err)
	}
	return nil
}

// The table belongs to the whole gateway, not to an individual
// dispatcher. A configured alias may identify any supported adapter.
func (m *Manager) observeRuntime(meter metric.Meter) (metric.Registration, error) {
	revision, err := meter.Int64ObservableGauge("dispatcher.routing.revision",
		metric.WithDescription("Current routing table revision counter"), metric.WithUnit("{version}"))
	if err != nil {
		return nil, fmt.Errorf("routing revision metric: %w", err)
	}
	running, err := meter.Int64ObservableGauge("provider.running",
		metric.WithDescription("Provider runtime state, not trading permission"), metric.WithUnit("{provider}"))
	if err != nil {
		return nil, fmt.Errorf("provider state metric: %w", err)
	}
	var balances balanceGauges
	if err := balances.init(meter); err != nil {
		return nil, err
	}
	env := telemetry.Environment()
	environment := telemetry.AttrEnvironment.String(env)
	registration, err := meter.RegisterCallback(func(_ context.Context, observer metric.Observer) error {
		now := time.Now().UnixMilli()
		observer.ObserveInt64(balances.clock, now, metric.WithAttributes(environment))
		observer.ObserveInt64(revision, m.table.Version(), metric.WithAttributes(environment))
		m.mu.RLock()
		defer m.mu.RUnlock()
		for alias, s := range m.states {
			var active int64
			if s.running {
				active = 1
				if source, ok := s.instance.(balanceSampler); ok {
					source.SampleBalances(func(session, currency string, total, available float64) {
						attrs := metric.WithAttributes(append(telemetry.BalanceAttributes(env, alias, currency), attribute.String("adapter", s.spec.Adapter), attribute.String("session", session))...)
						observer.ObserveInt64(balances.sampled, now, attrs)
						observer.ObserveFloat64(balances.total, total, attrs)
						observer.ObserveFloat64(balances.available, available, attrs)
					})
				}
			}
			observer.ObserveInt64(running, active, metric.WithAttributes(environment, telemetry.AttrProvider.String(alias), attribute.String("adapter", s.spec.Adapter)))
		}
		return nil
	}, revision, running, balances.sampled, balances.clock, balances.total, balances.available)
	if err != nil {
		return nil, fmt.Errorf("watch runtime: %w", err)
	}
	return registration, nil
}
