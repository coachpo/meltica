package binance

import (
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/schema"
	"go.opentelemetry.io/otel/attribute"

	"github.com/shopspring/decimal"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestPrivateBalanceSamplesExcludeInvalidAndDisconnectedCurrencies(t *testing.T) {
	p := newTestProvider(t)
	p.balanceSession = "connection-a"
	p.balances["BTC"] = balanceSnapshot{updatedAt: time.Now(), free: decimal.NewFromInt(2), locked: decimal.NewFromInt(1)}
	p.balances["ETH"] = balanceSnapshot{updatedAt: time.Now(), invalid: true}
	got := 0
	sample := func(session, currency string, total, available float64) {
		if session != "connection-a" || currency != "BTC" || total != 3 || available != 2 {
			t.Fatal(session, currency, total, available)
		}
		got++
	}
	p.SampleBalances(sample)
	p.publisher.Streams.Account(true)
	p.SampleBalances(sample)
	p.publisher.Streams.Account(false)
	p.SampleBalances(sample)
	if got != 1 {
		t.Fatal("stale or missing balance readings", got)
	}
}

func TestConfiguredStreamsAreNotActiveConnections(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	sdk := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() {
		if err := sdk.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	meter := sdk.Meter("adapter.binance")
	m := newStreamManager(t.Context(), "", nil, nil, "trade", "demo")
	m.metrics.connected, _ = meter.Int64Gauge("connected")
	m.metrics.subscriptions, _ = meter.Int64Gauge("desired")
	m.metrics.recordConnected(t.Context(), false)
	if err := m.subscribe([]string{"btcusdt@trade", "btcusdt@trade"}); err != nil {
		t.Fatal(err)
	}
	check := func(want int64) {
		t.Helper()
		var data metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &data); err != nil {
			t.Fatal(err)
		}
		expected := map[string]int64{"connected": 0, "desired": want}
		for _, sc := range data.ScopeMetrics {
			for _, metric := range sc.Metrics {
				samples := metric.Data.(metricdata.Gauge[int64]).DataPoints
				if len(samples) != 1 || samples[0].Value != expected[metric.Name] {
					t.Fatal(metric.Name, samples)
				}
				delete(expected, metric.Name)
			}
		}
		if len(expected) > 0 {
			t.Fatal(expected)
		}
	}
	check(1)
	m.stop()
	check(0)
}

func TestSparseRejectionsHaveAnInitializedDenominator(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() {
		if err := mp.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	meter := mp.Meter("adapter.binance")
	counts := &providerMetrics{provider: "test", environment: "sample"}
	counts.ordersReceived, _ = meter.Int64Counter("fine")
	counts.initReports(meter)
	check := func(want map[string]int64) {
		t.Helper()
		var data metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &data); err != nil {
			t.Fatal(err)
		}
		for _, scope := range data.ScopeMetrics {
			for _, m := range scope.Metrics {
				if m.Name != "provider.binance.reports" {
					continue
				}
				for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
					tag, _ := point.Attributes.Value(attribute.Key("outcome"))
					amount, present := want[tag.AsString()]
					if !present || amount != point.Value {
						t.Fatal(point)
					}
					delete(want, tag.AsString())
				}
			}
		}
		if len(want) != 0 {
			t.Fatal("missing counters", want)
		}
	}
	check(map[string]int64{"rejected": 0, "expired": 0, "other": 0})
	counts.recordOrder(t.Context(), "A", schema.TradeSideBuy, schema.OrderTypeMarket, "", schema.ExecReportStateACK)
	counts.recordOrder(t.Context(), "B", schema.TradeSideSell, schema.OrderTypeLimit, "GTC", schema.ExecReportStateREJECTED)
	check(map[string]int64{"rejected": 1, "expired": 0, "other": 1})
}
