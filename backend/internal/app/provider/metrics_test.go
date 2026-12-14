package provider

import (
	"testing"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/telemetry"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestRoutingAndAliasMetricsExistBeforeAnyEvents(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	sdk := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() {
		if err := sdk.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	table := dispatcher.NewTable()
	table.SetVersion(7)
	manager := &Manager{table: table, states: map[string]*providerState{"demo": {spec: config.ProviderSpec{Name: "demo", Adapter: "binance"}}}}
	r, err := manager.observeRuntime(sdk.Meter("provider.manager"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Unregister(); err != nil {
			t.Error(err)
		}
	}()
	for state := range 2 {
		manager.states["demo"].running = state == 1
		var data metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &data); err != nil {
			t.Fatal(err)
		}
		expected := map[string]int64{"dispatcher.routing.revision": 7, "provider.running": int64(state)}
		for _, sc := range data.ScopeMetrics {
			for _, metric := range sc.Metrics {
				samples := metric.Data.(metricdata.Gauge[int64]).DataPoints
				if metric.Name == "gateway.observed" {
					if len(samples) != 1 || samples[0].Value <= 0 {
						t.Fatal("invalid clock", samples)
					}
					continue
				}
				if len(samples) != 1 || samples[0].Value != expected[metric.Name] {
					t.Fatal(metric.Name, samples)
				}
				attrs := samples[0].Attributes
				env, _ := attrs.Value(telemetry.AttrEnvironment)
				if env.AsString() != telemetry.Environment() {
					t.Fatal("environment filter misses this series", attrs)
				}
				if metric.Name == "provider.running" {
					alias, _ := attrs.Value(telemetry.AttrProvider)
					venue, _ := attrs.Value(attribute.Key("adapter"))
					if alias.AsString() != "demo" || venue.AsString() != "binance" {
						t.Fatal("wrong alias mapping", attrs)
					}
				}
				delete(expected, metric.Name)
			}
		}
		if len(expected) != 0 {
			t.Fatal("missing series", expected)
		}
	}
}

type sampleProvider struct {
	Instance
	total   float64
	session string
}

func (p sampleProvider) SampleBalances(emit func(string, string, float64, float64)) {
	if p.session != "" {
		emit(p.session, "BTC", p.total, p.total-1)
	}
}

func TestBalanceMetricsFollowAccountSessionAndCurrency(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	sdk := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() {
		if err := sdk.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	m := &Manager{table: dispatcher.NewTable(), states: map[string]*providerState{}}
	reg, err := m.observeRuntime(sdk.Meter("provider.manager"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reg.Unregister(); err != nil {
			t.Error(err)
		}
	}()
	start := func(name, session string, n float64) {
		m.states[name] = &providerState{running: true, spec: config.ProviderSpec{Name: name, Adapter: "binance"}, instance: sampleProvider{total: n, session: session}}
	}
	collect := func(want map[string]float64) {
		t.Helper()
		var r metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &r); err != nil {
			t.Fatal(err)
		}
		var clock int64
		observed := map[string]int64{}
		counts := map[string]int{}
		for _, scope := range r.ScopeMetrics {
			for _, measurement := range scope.Metrics {
				switch measurement.Name {
				case "gateway.observed":
					clock = measurement.Data.(metricdata.Gauge[int64]).DataPoints[0].Value
				case "provider.balance.observed":
					for _, point := range measurement.Data.(metricdata.Gauge[int64]).DataPoints {
						session, _ := point.Attributes.Value(attribute.Key("session"))
						observed[session.AsString()] = point.Value
					}
				case "provider.balance.total", "provider.balance.available":
					if measurement.Unit != "{asset}" {
						t.Fatalf("converted balance %s", measurement.Unit)
					}
					for _, point := range measurement.Data.(metricdata.Gauge[float64]).DataPoints {
						name, _ := point.Attributes.Value(telemetry.AttrProvider)
						currency, _ := point.Attributes.Value(telemetry.AttrCurrency)
						session, _ := point.Attributes.Value(attribute.Key("session"))
						value, present := want[session.AsString()]
						if measurement.Name == "provider.balance.available" {
							value--
						}
						if !present || currency.AsString() != "BTC" || point.Value != value || m.states[name.AsString()].instance.(sampleProvider).session != session.AsString() {
							t.Fatal("stale or unexpected observation", point)
						}
						counts[session.AsString()]++
					}
				}
			}
		}
		if clock <= 0 || len(observed) != len(want) {
			t.Fatal(clock, observed)
		}
		for session := range want {
			if observed[session] != clock || counts[session] != 2 {
				t.Fatal("missing or stale observations", session, observed, counts)
			}
		}
	}
	start("first", "a", 3)
	start("second", "b", 5)
	collect(map[string]float64{"a": 3, "b": 5})
	m.states["first"].running = false
	collect(map[string]float64{"b": 5})
	start("first", "", 0)
	collect(map[string]float64{"b": 5})
	start("first", "c", 8)
	collect(map[string]float64{"c": 8, "b": 5})
	delete(m.states, "first")
	delete(m.states, "second")
	collect(nil)
}
