package postgres_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
	json "github.com/goccy/go-json"
)

type counter struct{ n int }

func (c *counter) Gap(market.Span) error                       { return nil }
func (c *counter) Observe(context.Context, market.Point) error { c.n++; return nil }

// BenchmarkArchive uses a /markets/events export when provided. It never
// accesses an exchange or writes into the user's gateway database.
func BenchmarkArchive(b *testing.B) {
	const minute = market.Minute
	var sample market.Slice
	if file := os.Getenv("MELTICA_ARCHIVE_SAMPLE"); file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			b.Fatal(err)
		}
		if err := json.Unmarshal(data, &sample); err != nil {
			b.Fatal(err)
		}
		if (sample.Feed != market.Bars && sample.Feed != market.Trades && sample.Feed != market.Aggregates) || len(sample.Gaps) > 0 || sample.Next != nil || len(sample.Items) == 0 || sample.Validate() != nil {
			b.Fatal("provide a complete 1m, trades or aggTrades export")
		}
	} else {
		sample.Feed = market.Bars
		sample.From, sample.To = minute, 2001*minute
		for n := int64(1); n <= 2000; n++ {
			sample.Items = append(sample.Items, market.Point{Time: n * minute, Sequence: n * minute, Origin: "fixture", Price: "10", Open: "10", High: "11", Low: "9", Quantity: "0.15"})
		}
	}
	ctx := b.Context()
	s := postgres.NewMarketStore(testpostgres.New(b))
	scope := market.Scope{Venue: "isolated", Segment: "BENCH"}
	key := scope.Identity("series")
	if err := s.SaveCatalog(ctx, scope, []market.Instrument{{Scope: scope, NativeID: "series", Key: key, Feeds: []string{sample.Feed}}}, 1); err != nil {
		b.Fatal(err)
	}
	initial, err := s.Inventory(ctx, key)
	if err != nil {
		b.Fatal(err)
	}
	series := market.Series{Key: key, Feed: sample.Feed}
	items := sample.Items
	duration := sample.To - sample.From
	sequenceStep := int64(len(items))
	if sample.Feed == market.Bars {
		sequenceStep = duration
	}
	var writes, reads time.Duration
	var counter counter
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		if iteration != 0 {
			for k := range items {
				items[k].Time += duration
				items[k].Sequence += sequenceStep
			}
		}
		from := sample.From + int64(iteration)*duration
		window := market.Window{Series: series, Span: market.Span{From: from, To: from + duration}}
		start := time.Now()
		for offset := 0; offset < len(items); offset += 1000 {
			end := min(offset+1000, len(items))
			batch := items[offset:end]
			until := window.To
			if end < len(items) {
				until = items[end].Time
			}
			var coverage []market.Span
			if until > from {
				coverage = []market.Span{{From: from, To: until}}
			}
			from = until
			n, err := s.Append(ctx, market.Batch{Series: series, Points: batch, Covered: coverage})
			if err != nil || n != int64(len(batch)) {
				b.Fatalf("wrote %d/%d: %v", n, len(batch), err)
			}
		}
		writes += time.Since(start)
		start = time.Now()
		page, err := s.Read(ctx, window, market.Cursor{}, int32(len(items)))
		if err != nil || len(page.Items) != len(items) || len(page.Gaps) != 0 || page.Next != nil {
			b.Fatalf("read: %v, items: %d, gaps: %v", err, len(page.Items), page.Gaps)
		}
		if err := archive.Replay(ctx, page, &counter); err != nil {
			b.Fatal(err)
		}
		reads += time.Since(start)
	}
	b.StopTimer()
	report, err := s.Inventory(ctx, key)
	if err != nil {
		b.Fatal(err)
	}
	if counter.n != len(items)*b.N {
		b.Fatalf("replayed %d", counter.n)
	}
	b.ReportMetric(float64(counter.n)/writes.Seconds(), "writes/s")
	b.ReportMetric(float64(counter.n)/reads.Seconds(), "replayed/s")
	b.ReportMetric(float64(report.Bytes-initial.Bytes)/float64(counter.n), "disk-B/row")
	b.ReportMetric(float64(report.Bytes-initial.Bytes), "disk-bytes")
	b.ReportMetric(float64(len(items)), "items/op")
}
