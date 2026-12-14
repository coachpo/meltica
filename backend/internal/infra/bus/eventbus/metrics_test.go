package eventbus

import (
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/coachpo/meltica/internal/domain/schema"
)

func TestBlockedDeliveryBelongsToTheEvictedMarket(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	sdk := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() {
		if err := sdk.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	owned, pools := setupTestBus(t)
	defer func() {
		if err := pools.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	bus := owned.(*MemoryBus)
	bus.cfg.BufferSize = 1
	defer bus.Close()
	counter, err := sdk.Meter("eventbus").Int64Counter("eventbus.delivery.blocked")
	if err != nil {
		t.Fatal(err)
	}
	bus.deliveryBlockedCounter = counter
	if _, _, err := bus.Subscribe(t.Context(), schema.EventTypeTrade); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"evicted", "new"} {
		evt, err := pools.BorrowEventInst(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		evt.EventID, evt.Provider, evt.Type, evt.Symbol = id, id, schema.EventTypeTrade, id+"-USD"
		if err := bus.Publish(t.Context(), evt); err != nil {
			t.Fatal(err)
		}
	}
	var r metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &r); err != nil {
		t.Fatal(err)
	}
	for _, scope := range r.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != "eventbus.delivery.blocked" {
				continue
			}
			samples := metric.Data.(metricdata.Sum[int64]).DataPoints
			if len(samples) != 1 || samples[0].Value != 1 {
				t.Fatal(samples)
			}
			for k, want := range map[string]string{"provider": "evicted", "symbol": "evicted-USD", "event.type": "Trade"} {
				got, _ := samples[0].Attributes.Value(attribute.Key(k))
				if got.AsString() != want {
					t.Errorf("%s attributed to %s, expected %s", k, got.AsString(), want)
				}
			}
			return
		}
	}
	t.Fatal("missing blocked-delivery metric")
}
