package market

import (
	"testing"
)

func TestQuotePricesFollowActualStepsOnEachSide(t *testing.T) {
	for _, tc := range []struct {
		name      string
		grid      QuoteGrid
		reference string
		offsets   []string
		want      PricePair
	}{
		{"whole tick", QuoteGrid{Tick: "0.1"}, "100", []string{"0.5%", "1"}, PricePair{"100", "99.5", "100.5"}},
		{"binary drift", QuoteGrid{Tick: "0.01", Bid: "99", Ask: "101"}, "mid", []string{"50bps"}, PricePair{"100", "99.5", "100.5"}},
		{"fractional step", QuoteGrid{Tick: "0.25"}, "100.125", nil, PricePair{"100.125", "100", "100.25"}},
		{"tiny level", QuoteGrid{Tick: "0.00001000"}, "0.06123", []string{"0.5%", "2"}, PricePair{"0.06123", "0.06061", "0.06185"}},
		{"beyond float", QuoteGrid{Tick: "0.1"}, "9007199254740993.0000000000001", nil, PricePair{"9007199254740993.0000000000001", "9007199254740993", "9007199254740993.1"}},
		{"smaller than tick", QuoteGrid{Tick: "0.1"}, ".02", nil, PricePair{"0.02", "", "0.1"}},
		{"exercise threshold", QuoteGrid{Tick: "0.0001", Bands: []TickBand{{"0", "0.005", "0.0001"}, {"0.005", "10", "0.0005"}}}, "0.005", []string{"50bps"}, PricePair{"0.005", "0.0049", "0.0055"}},
		{"crossing tier", QuoteGrid{Tick: "0.1", Bands: []TickBand{{"0", "1.1", "0.1"}, {"1.1", "10", "0.25"}}}, "1.09", nil, PricePair{"1.09", "1", "1.25"}},
		{"nearest outward in finer upper tier", QuoteGrid{Tick: "0.05", Bands: []TickBand{{"0", "1.1", "0.4"}, {"1.1", "10", "0.05"}}}, "1.09", nil, PricePair{"1.09", "0.8", "1.1"}},
		{"nearest outward in finer lower tier", QuoteGrid{Tick: "0.05", Bands: []TickBand{{"0", "1.1", "0.05"}, {"1.1", "10", "0.4"}}}, "1.12", nil, PricePair{"1.12", "1.05", "1.2"}},
		{"no upper tier", QuoteGrid{Tick: "0.1", Bands: []TickBand{{"0", "1", "0.1"}}}, "0.99", nil, PricePair{"0.99", "0.9", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.grid.Prices(tc.reference, tc.offsets...)
			if err != nil || got != tc.want {
				t.Fatal(got, tc.want, err)
			}
		})
	}
}

func TestQuoteInputFailuresDoNotInventAPrice(t *testing.T) {
	for _, tick := range []string{"", "0", "NaN", "-0.1", "1e-999999"} {
		if _, err := (QuoteGrid{Tick: tick}).Prices("10"); err == nil {
			t.Errorf("accepted tick %q", tick)
		}
	}
	for _, args := range [][]string{{""}, {"NaN"}, {"mid"}, {"0"}, {"-100"}, {"10", "50"}, {"10", "0.1%", "1.5"}, {"10", "x%"}, {"1", "50bps", "0"}, {"1", "50bps", "2", "more"}} {
		if _, err := (QuoteGrid{Tick: "0.1"}).Prices(args[0], args[1:]...); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	for _, grid := range []QuoteGrid{{Tick: "1", Ask: "3"}, {Tick: "1", Bid: "4", Ask: "3"}, {Tick: "1", Bands: []TickBand{{"0", "1", "1"}}}} {
		if _, err := grid.Prices("mid"); err == nil {
			t.Error(grid)
		}
	}
	if _, err := (QuoteGrid{Tick: "1", Bands: []TickBand{{"0", "1", "1"}}}).Prices("3"); err == nil {
		t.Fatal("minimum masqueraded as an in-band price increment")
	}
}

func TestInconsistentBandsCannotSupplyAnOutwardQuote(t *testing.T) {
	for _, bands := range [][]TickBand{
		{{"0", "2", "0.5"}, {"1", "3", "0.1"}},
		{{"1", "1", "0.01"}, {"1", "2", "0.1"}},
		{{"3", "1", "0.1"}, {"1", "2", "0.1"}},
	} {
		q := QuoteGrid{Tick: "0.1", Bands: bands}
		if pair, err := q.Prices("1.21"); err == nil {
			t.Errorf("ambiguous quotation: %v", pair)
		}
	}
}
