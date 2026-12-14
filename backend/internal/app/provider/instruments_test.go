package provider

import (
	"context"
	"testing"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/pool"
)

func TestInstrumentCatalogProtectsBothSidesOfPublication(t *testing.T) {
	var none InstrumentCatalog
	if none.List() == nil || none.PriceIncrement("A") != "" {
		t.Fatal("unpublished catalog")
	}
	precision := 3
	input := []schema.Instrument{
		{Symbol: "Z", PriceIncrement: "1"},
		{Symbol: "A", PriceIncrement: "0.001", PricePrecision: &precision},
		{Symbol: "Z", PriceIncrement: "5"},
	}
	catalog := NewInstrumentCatalog(input)
	input[1].Symbol = "changed"
	precision = 17
	visible := catalog.List()
	if len(visible) != 2 || visible[0].Symbol != "A" || visible[1].Symbol != "Z" || *visible[0].PricePrecision != 3 {
		t.Fatal("bad order or aliased input", visible)
	}
	*visible[0].PricePrecision = 12
	visible[0].PriceIncrement = "100"
	if catalog.PriceIncrement("A") != "0.001" || catalog.PriceIncrement("Z") != "5" || catalog.PriceIncrement("a") != "" || *catalog.List()[0].PricePrecision != 3 {
		t.Fatal("caller mutated the provider catalog")
	}
}

type rotatingFeed struct {
	*testProviderInstance
	current InstrumentCatalog
}

func (f *rotatingFeed) Catalog() InstrumentCatalog { return f.current }

func TestCatalogGenerationAndCachedDetail(t *testing.T) {
	feed := &rotatingFeed{testProviderInstance: &testProviderInstance{name: "paper"}, current: NewInstrumentCatalog([]schema.Instrument{{Symbol: "A"}})}
	reg := NewRegistry()
	reg.Register("first", func(context.Context, *pool.PoolManager, map[string]any) (Instance, error) { return feed, nil })
	m := NewManager(t.Context(), reg, nil, nil, nil, nil)
	t.Cleanup(m.Wait)
	started, err := m.Create(t.Context(), config.ProviderSpec{Name: "paper", Adapter: "first"}, true)
	if err != nil || started.InstrumentRevision == "" || len(started.Instruments) != 1 || started.Instruments[0].Symbol != "A" {
		t.Fatal("start", err, started)
	}
	feed.current = NewInstrumentCatalog([]schema.Instrument{{Symbol: "B"}})
	summary := m.ProviderMetadataSnapshot()[0]
	if summary.Revision != started.Revision || summary.InstrumentRevision == started.InstrumentRevision || summary.InstrumentCount != 1 {
		t.Fatal("same-size update invisible", summary)
	}
	detail, _ := m.ProviderMetadataFor("paper")
	if detail.InstrumentRevision != summary.InstrumentRevision || detail.Instruments[0].Symbol != "B" {
		t.Fatal(detail)
	}
	stopped, err := m.StopProvider("paper")
	if err != nil || stopped.InstrumentRevision != summary.InstrumentRevision || stopped.InstrumentCount != 1 {
		t.Fatal("lost cache", stopped, err)
	}
	stopped.Instruments[0].Symbol = "caller"
	feed.current = NewInstrumentCatalog([]schema.Instrument{{Symbol: "C"}})
	cold, _ := m.ProviderMetadataFor("paper")
	offline := m.ProviderMetadataSnapshot()[0]
	if offline.InstrumentCount != 0 || offline.InstrumentRevision != summary.InstrumentRevision || cold.InstrumentRevision != summary.InstrumentRevision || cold.Instruments[0].Symbol != "B" || cold.Running {
		t.Fatal("misleading offline catalog", offline, cold)
	}
	changed, err := m.UpdateSettings(t.Context(), config.ProviderSpec{Name: "paper", Adapter: "second"})
	if err != nil || changed.Revision == started.Revision || changed.InstrumentRevision != "" || len(changed.Instruments) != 0 || changed.Instruments == nil {
		t.Fatal("old venue still attached", changed, err)
	}
}
