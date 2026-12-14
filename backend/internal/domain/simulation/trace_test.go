package simulation

import (
	"strconv"
	"testing"

	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/shopspring/decimal"
)

// Report values round at 24 places; internal ledger amounts can have
// considerably more precision than a single input.
func TestReportedAmountRetainsTheDecimalContract(t *testing.T) {
	for _, digits := range []string{"0", "1", "-1", "15", "-15", "499999999999999999999999999995", "-500000000000000000000000000005"} {
		d, err := decimal.NewFromString(digits)
		if err != nil {
			t.Fatal(err)
		}
		for exp := int32(-2 * market.DecimalPlaces); exp <= market.DecimalPlaces; exp++ {
			value := d.Shift(exp)
			want := value.Round(24).String()
			if got := amount(value); got != want {
				t.Fatalf("%se%d: reported %s, expected %s", digits, exp, got, want)
			}
		}
	}
}

func TestTraceMatchesTheLedgerAtEachObservation(t *testing.T) {
	for _, item := range []market.Instrument{spot(), future(false), future(true)} {
		p := parameters()
		p.TakerBPS, p.MakerBPS = "3", "1"
		e := testBook(t, item, p)
		var high, maximumDraw decimal.Decimal
		check := func(kind string, ts int64) {
			t.Helper()
			snapshot := e.Snapshot()
			point := snapshot.Curve[len(snapshot.Curve)-1]
			a := e.Balance()
			if point.Time != ts || point.Kind != kind || point.Equity != a.Equity || point.PNL != a.PNL || point.Realized != a.Realized ||
				point.Position != a.Position || point.Funding != a.Funding || point.Fees != a.Fees {
				t.Fatal("curve and account disagree", item.Key, point, a)
			}
			equity, _, _, _ := e.wallet.valuation(e.r, e.mark)
			high = decimal.Max(high, equity)
			draw := high.Sub(equity).Mul(decimal.NewFromInt(100)).DivRound(high, 24)
			maximumDraw = decimal.Max(maximumDraw, draw)
			if point.Drawdown != draw.String() || snapshot.MaxDrawdown != maximumDraw.String() {
				t.Fatal(point, snapshot.MaxDrawdown)
			}
		}
		tick(t, e, 1000, "100", "2")
		check("market", 1000)
		send(t, e, Intent{Side: "BUY", Quantity: "2", Type: "LIMIT", Price: "100"})
		for n, px := range []string{"99.1", "99.2", "101.1", "96.2"} {
			ts := int64(1001 + n)
			tick(t, e, ts, px, "1")
			check("market", ts)
		}
		if len(e.fills) != 2 || e.Balance().Fees == "0" {
			t.Fatalf("missing split fills: %s", item.Key)
		}
		if item.Model == "future" {
			if err := e.ApplyMark(market.Point{Time: 1005, Sequence: 9, Price: "101.01"}); err != nil {
				t.Fatal(err)
			}
			check("mark", 1005+market.Minute)
			if err := e.ApplyFunding(1006+market.Minute, "0.0007", "101.01"); err != nil {
				t.Fatal(err)
			}
			check("funding", 1006+market.Minute)
		}
	}
}

func BenchmarkValuationTrace(b *testing.B) {
	// Vary the mark with a nonzero inventory. Measure the complete book
	// step and the final independently owned curve, without SQL or a VM.
	for _, item := range []market.Instrument{spot(), future(false), future(true)} {
		b.Run(item.Model+item.ContractType, func(b *testing.B) {
			const count = 8192
			p := parameters()
			p.TakerBPS = "2"
			factory, err := Prepare(item, p)
			if err != nil {
				b.Fatal(err)
			}
			points := make([]market.Point, count)
			for i := range points {
				stamp := int64(i + 1)
				points[i] = market.Point{Time: stamp, Sequence: stamp, Price: strconv.Itoa(98+i%5) + ".3", Quantity: "2"}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				book := factory()
				for i, point := range points {
					if err := book.Step(market.Trades, point, point.Price); err != nil {
						b.Fatal(err)
					}
					if i == 0 {
						if _, err := book.Submit(point.Time, Intent{Side: "BUY", Type: "MARKET", Quantity: "1"}); err != nil {
							b.Fatal(err)
						}
					}
				}
				res := book.Snapshot()
				if len(res.Fills) != 1 || len(res.Curve) != count || res.Curve[count-1].Equity != res.Balance.Equity || res.Balance.Position == "0" {
					b.Fatal("incomplete trace")
				}
			}
		})
	}
}
