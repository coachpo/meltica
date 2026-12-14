package binance

import (
	"context"
	"fmt"
	"io"
	"log"
	"testing"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/pool"
)

// Measure one snapshot as consumed by the running connection list,
// excluding HTTP encoding. No account, feed, or external catalog is used.
func BenchmarkProviderSummary(b *testing.B) {
	for _, size := range []int{32, 2048} {
		b.Run(fmt.Sprintf("%d", size), func(b *testing.B) {
			list := make([]schema.Instrument, size)
			precision := 4
			for i := range list {
				list[i] = schema.Instrument{Symbol: fmt.Sprintf("ASSET%d-USDT", i), PricePrecision: &precision, QuantityPrecision: &precision, PriceIncrement: "0.0001", QuantityIncrement: "0.0001"}
			}
			feed := &Provider{name: "bench", instruments: provider.NewInstrumentCatalog(list)}
			registry := provider.NewRegistry()
			registry.Register("example", func(context.Context, *pool.PoolManager, map[string]any) (provider.Instance, error) { return feed, nil })
			manager := provider.NewManager(b.Context(), registry, nil, nil, dispatcher.NewTable(), log.New(io.Discard, "", 0))
			b.Cleanup(manager.Wait)
			if _, err := manager.Create(b.Context(), config.ProviderSpec{Name: "bench", Adapter: "example"}, true); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				items := manager.ProviderMetadataSnapshot()
				if len(items) != 1 || items[0].InstrumentCount != size {
					b.Fatal("inconsistent summary")
				}
			}
		})
	}
}
