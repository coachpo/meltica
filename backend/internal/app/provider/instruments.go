package provider

import (
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/coachpo/meltica/internal/domain/schema"
)

// InstrumentCatalog is an immutable view of one successful catalog refresh.
// Its zero value is an empty, unpublished catalog. Copying a view is cheap;
// only a caller requesting the instrument rows needs a detached slice.
type InstrumentCatalog struct {
	revision string
	rows     []schema.Instrument
	index    map[string]int
}

// NewInstrumentCatalog takes a private copy. If the feed repeats a
// canonical symbol, its last description wins as in the routing map.
func NewInstrumentCatalog(items []schema.Instrument) InstrumentCatalog {
	index := make(map[string]int, len(items))
	rows := make([]schema.Instrument, 0, len(items))
	for _, item := range items {
		copyOf := schema.CloneInstrument(item)
		if prior, ok := index[item.Symbol]; ok {
			rows[prior] = copyOf
		} else {
			index[item.Symbol] = len(rows)
			rows = append(rows, copyOf)
		}
	}
	slices.SortFunc(rows, func(a, b schema.Instrument) int { return strings.Compare(a.Symbol, b.Symbol) })
	for n := range rows {
		index[rows[n].Symbol] = n
	}
	return InstrumentCatalog{revision: uuid.NewString(), rows: rows, index: index}
}

// List returns detached records sorted by canonical symbol.
func (c InstrumentCatalog) List() []schema.Instrument {
	if len(c.rows) == 0 {
		return []schema.Instrument{}
	}
	return schema.CloneInstruments(c.rows)
}

// PriceIncrement reads the exact canonical symbol. An absent instrument
// has no known price grid.
func (c InstrumentCatalog) PriceIncrement(symbol string) string {
	if n, ok := c.index[symbol]; ok {
		return c.rows[n].PriceIncrement
	}
	return ""
}
