package postgres

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

func TestMarketPagesPreserveFilteredCountAfterRetirement(t *testing.T) {
	ctx := t.Context()
	s := NewMarketStore(testpostgres.New(t))
	scope := market.Scope{Venue: "okx", Segment: "SPOT"}
	entries := make([]market.Instrument, 0, 3)
	for _, symbol := range []string{"BTC-USDT", "BTC-EUR", "ETH-USDT"} {
		entries = append(entries, market.Instrument{Scope: scope, NativeID: symbol, Key: scope.Identity(symbol), Category: "spot", Tick: "0.1"})
	}
	if err := s.SaveCatalog(ctx, scope, entries, 100); err != nil {
		t.Fatal(err)
	}
	search := market.Search{Scope: scope, Query: "btc", Limit: 1, Offset: 1}
	page := func(want int64, keys ...string) []market.Instrument {
		t.Helper()
		result, err := s.Search(ctx, search)
		if err != nil || result.Total != want || result.Items == nil || len(result.Items) != len(keys) {
			t.Fatalf("search %+v: want %d %v, got %+v: %v", search, want, keys, result, err)
		}
		for i, key := range keys {
			if result.Items[i].Key != scope.Identity(key) {
				t.Fatalf("item %d: %+v", i, result.Items[i])
			}
		}
		return result.Items
	}
	page(2, "BTC-USDT")
	if err := s.SaveCatalog(ctx, scope, entries[1:], 200); err != nil {
		t.Fatal(err)
	}
	page(1)
	search.Offset = 2147483647
	page(1)
	search.IncludeRetired = true
	page(2)
	search.Offset = 0
	search.Limit = 2
	items := page(2, "BTC-EUR", "BTC-USDT")
	if !items[0].Listed || items[1].Listed || items[0].Observed != 200 || items[1].Observed != 200 {
		t.Fatalf("listing age or state: %+v", items)
	}
	search.Query = "missing"
	page(0)
}

func TestDelistedMarketRetainsTheLastTermsNotTheLastAbsence(t *testing.T) {
	ctx := t.Context()
	s := NewMarketStore(testpostgres.New(t))
	scope := market.Scope{Venue: "okx", Segment: "OPTION", Family: "BTC-USD"}
	item := market.Instrument{Scope: scope, NativeID: "BTC-USD-261212-47500-C", Category: "option", State: "live", Tick: "0.01"}
	item.Key = scope.Identity(item.NativeID)
	save := func(at int64, items ...market.Instrument) {
		t.Helper()
		if err := s.SaveCatalog(ctx, scope, items, at); err != nil {
			t.Fatal(err)
		}
	}
	check := func(at, retained int64, listed bool, tick string) {
		t.Helper()
		detail, err := s.Instrument(ctx, item.Key)
		if err != nil || detail.Observed != at || detail.RetainedTermsAt != retained ||
			detail.Listed != listed || detail.Tick != tick || detail.State != "live" {
			t.Fatalf("want catalog %d, retained %d, listed %t, tick %s: %+v %v", at, retained, listed, tick, detail, err)
		}
		page, err := s.Search(ctx, market.Search{Scope: scope, Limit: 1, IncludeRetired: true})
		if err != nil || !reflect.DeepEqual(page.Items, []market.Instrument{detail}) {
			t.Fatalf("list and detail differ: %+v %v", page, err)
		}
	}
	save(100, item)
	check(100, 0, true, "0.01")
	save(200)
	check(200, 100, false, "0.01")
	save(300)
	save(250, item)
	check(300, 100, false, "0.01")
	item.Tick = "0.02"
	save(400, item)
	check(400, 0, true, "0.02")
	save(500)
	check(500, 400, false, "0.02")

	// Older retired rows lost the sighting time. An absent listing cannot recover it.
	if _, err := s.pool.Exec(ctx, "UPDATE market_instruments SET definition = definition - 'retainedTermsAt' WHERE instrument_key = $1", item.Key); err != nil {
		t.Fatal(err)
	}
	save(600)
	check(600, 0, false, "0.02")
}

func TestIncompleteStoredDeliveryTermsRemainBrowsableButNotExecutable(t *testing.T) {
	ctx := t.Context()
	s := NewMarketStore(testpostgres.New(t))
	scope := market.Scope{Venue: market.OKX, Segment: "FUTURES"}
	item := market.Instrument{Scope: scope, Key: scope.Identity("X"), NativeID: "X", Category: "future", Model: "future",
		State: "live", Feeds: []string{market.Bars, market.Marks, market.Trades, market.Delivery}}
	if err := s.SaveCatalog(ctx, scope, []market.Instrument{item}, 100); err != nil {
		t.Fatal(err)
	}
	for _, listed := range []bool{true, false} {
		if !listed {
			if err := s.SaveCatalog(ctx, scope, nil, 200); err != nil {
				t.Fatal(err)
			}
		}
		entry, err := s.Instrument(ctx, item.Key)
		if err != nil || entry.Listed != listed || entry.Model != "quotes" ||
			!slices.Equal(entry.Feeds, []string{market.Bars, market.Marks, market.Trades}) {
			t.Fatalf("unsafe cached market: %+v %v", entry, err)
		}
		page, err := s.Search(ctx, market.Search{Scope: scope, Limit: 1, IncludeRetired: true})
		if err != nil || !reflect.DeepEqual(page.Items, []market.Instrument{entry}) {
			t.Fatalf("inconsistent cached listing: %+v %v", page, err)
		}
	}
}

func TestMarketArchiveCursorCoverageAndConflicts(t *testing.T) {
	ctx := t.Context()
	s := NewMarketStore(testpostgres.New(t))
	a := market.Scope{Venue: "okx", Segment: "SPOT"}
	b := market.Scope{Venue: "okx", Segment: "MARGIN"}
	for _, scope := range []market.Scope{a, b} {
		item := market.Instrument{Scope: scope, NativeID: "BTC-USDT", Key: scope.Identity("BTC-USDT"), Category: "spot", Tick: "0.1", Feeds: []string{market.Trades}}
		if err := s.SaveCatalog(ctx, scope, []market.Instrument{item}, 100); err != nil {
			t.Fatal(err)
		}
	}
	key := a.Identity("BTC-USDT")
	listed, err := s.Search(ctx, market.Search{Query: "btc", Limit: 10})
	if err != nil || listed.Total != 2 || listed.Items[1].Key != key || listed.Items[1].Tick != "0.1" {
		t.Fatalf("catalog: %+v %v", listed, err)
	}
	if _, err := s.Instrument(ctx, "missing"); !errors.Is(err, market.ErrUnknown) {
		t.Fatal(err)
	}
	w := market.Window{Series: market.Series{Key: key, Feed: market.Trades}, Span: market.Span{From: 100, To: 400}}
	read := func(after market.Cursor) market.Slice {
		t.Helper()
		page, err := s.Read(ctx, w, after, 2)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	if p := read(market.Cursor{}); len(p.Items) > 0 || !slices.Equal(p.Gaps, []market.Span{w.Span}) {
		t.Fatalf("uncovered range: %+v", p)
	}
	pts := []market.Point{
		{Time: 100, Sequence: 9007199254740993, Origin: "ws", Received: 120, Price: "10", Quantity: "0.5", Side: "buy"},
		{Time: 100, Sequence: 9007199254740994, Origin: "ws", Received: 121, Price: "11", Quantity: "0.1", Side: "buy"},
		{Time: 300, Sequence: 9007199254740996, Origin: "ws", Received: 320, Price: "11", Quantity: "0.4", Side: "sell"},
	}
	batch := market.Batch{Series: w.Series, Points: []market.Point{pts[2], pts[1], pts[0], pts[0]}, Covered: []market.Span{{From: 100, To: 200}, {From: 300, To: 400}}}
	if count, err := s.Append(ctx, batch); err != nil || count != 3 {
		t.Fatalf("append: %d %v", count, err)
	}
	if count, err := s.Append(ctx, batch); err != nil || count != 0 {
		t.Fatalf("duplicate: %d %v", count, err)
	}
	head := read(market.Cursor{})
	if !reflect.DeepEqual(head.Items, pts[:2]) || head.Next == nil || !slices.Equal(head.Gaps, []market.Span{{From: 200, To: 300}}) {
		t.Fatalf("head: %+v", head)
	}
	rest := read(*head.Next)
	if !reflect.DeepEqual(rest.Items, pts[2:]) || rest.Next != nil {
		t.Fatalf("resume: %+v", rest)
	}
	lost := market.Point{Time: 203, Sequence: 9007199254740995, Price: "12", Origin: "rest"}
	backfill := market.Batch{Series: w.Series, Points: []market.Point{lost, pts[0]}, Covered: head.Gaps}
	backfill.Points[1].Price = "99"
	if _, err := s.Append(ctx, backfill); !errors.Is(err, market.ErrConflict) {
		t.Fatalf("unreported conflict: %v", err)
	}
	if p := read(*head.Next); !reflect.DeepEqual(p, rest) {
		t.Fatalf("failed transaction visible: %+v", p)
	}
	backfill.Points[1] = pts[0]
	backfill.Points[1].Origin = "rest"
	backfill.Points[1].Received = 555
	if count, err := s.Append(ctx, backfill); err != nil || count != 1 {
		t.Fatalf("repair: %d %v", count, err)
	}
	if p := read(market.Cursor{}); len(p.Gaps) > 0 || !p.Items[0].Equal(pts[0]) || p.Items[0].Origin != "ws" {
		t.Fatalf("first origin lost: %+v", p)
	}
	w.Key = b.Identity("BTC-USDT")
	if p := read(market.Cursor{}); len(p.Items) > 0 || len(p.Gaps) != 1 {
		t.Fatal("cross-market leak")
	}
	if err := s.SaveCatalog(ctx, a, nil, 123); err != nil {
		t.Fatal(err)
	}
	if item, err := s.Instrument(ctx, key); err != nil || item.Listed || item.Key != key {
		t.Fatal("retired market metadata lost")
	}
	report, err := s.Inventory(ctx, "")
	if err != nil || report.Bytes == 0 || len(report.Series) != 1 || report.Series[0].Count != 4 || report.Series[0].Last != 300 {
		t.Fatalf("inventory: %+v %v", report, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.Append(canceled, batch); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestSeparateDownloadBoundariesAndPaperHoles(t *testing.T) {
	ctx := t.Context()
	s := NewMarketStore(testpostgres.New(t))
	scope := market.Scope{Venue: "okx", Segment: "SPOT"}
	i := market.Instrument{Scope: scope, NativeID: "X", Key: scope.Identity("X"), Feeds: []string{market.Trades}}
	if err := s.SaveCatalog(ctx, scope, []market.Instrument{i}, 1); err != nil {
		t.Fatal(err)
	}
	series := market.Series{Key: i.Key, Feed: market.Trades}
	point := func(id int64) market.Point {
		return market.Point{Time: id * 10, Sequence: id, Origin: "fixture", Quantity: "1", Price: "100"}
	}
	appendPage := func(from, to int64, ids ...int64) {
		t.Helper()
		batch := market.Batch{Series: series, Covered: []market.Span{{From: from, To: to}}}
		for _, id := range ids {
			batch.Points = append(batch.Points, point(id))
		}
		if _, err := s.Append(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	assertGaps := func(from, to int64, want ...market.Span) {
		t.Helper()
		gaps, err := s.Missing(ctx, market.Window{Series: series, Span: market.Span{From: from, To: to}})
		if err != nil || !slices.Equal(gaps, want) {
			t.Fatalf("gaps: %v, want %v (%v)", gaps, want, err)
		}
	}
	appendPage(100, 120, 10, 11)
	appendPage(120, 141, 13, 14)
	assertGaps(100, 141, market.Span{From: 110, To: 131})
	appendPage(110, 131, 12)
	assertGaps(100, 141)
	// An empty REST page joins two previously separate windows.
	appendPage(160, 170, 16)
	appendPage(141, 160)
	assertGaps(100, 170, market.Span{From: 140, To: 161})
	appendPage(140, 161, 15)
	assertGaps(100, 170)
	appendPage(170, 200, 17, 18, 19, 20)
	if _, err := s.Append(ctx, market.Batch{Series: series, Points: []market.Point{point(20)}, Breaks: []market.SequenceBreak{{First: point(16), Last: point(20)}}}); err != nil {
		t.Fatal(err)
	}
	assertGaps(100, 201, market.Span{From: 200, To: 201})
}

func fundingFixture(t *testing.T) (*MarketStore, market.Series) {
	t.Helper()
	ctx := t.Context()
	store := NewMarketStore(testpostgres.New(t))
	scope := market.Scope{Venue: market.OKX, Segment: "SWAP"}
	i := market.Instrument{Scope: scope, NativeID: "X-Y-SWAP", Key: scope.Identity("X-Y-SWAP"), Model: "future", Category: "perpetual", Feeds: []string{market.Funding}}
	if err := store.SaveCatalog(ctx, scope, []market.Instrument{i}, 1); err != nil {
		t.Fatal(err)
	}
	return store, market.Series{Key: i.Key, Feed: market.Funding}
}

func TestScannedFundingWindowIsNotProofOfSettlement(t *testing.T) {
	ctx := t.Context()
	store, series := fundingFixture(t)
	const eight = int64(8 * 60 * 60 * 1000)
	win := market.Window{Series: series, Span: market.Span{From: eight - 3000, To: 3 * eight}}
	// The exchange can return success before its new funding result is published.
	if _, err := store.Append(ctx, market.Batch{Series: win.Series, Covered: []market.Span{win.Span}}); err != nil {
		t.Fatal(err)
	}
	check := func(want ...market.Span) {
		t.Helper()
		p, err := store.Read(ctx, win, market.Cursor{}, 20)
		if err != nil || !slices.Equal(p.Gaps, want) {
			t.Fatal("read", p.Gaps, want, err)
		}
		d, err := store.Downloads(ctx, win)
		if err != nil || !slices.Equal(d, want) {
			t.Fatal("repair", d, want, err)
		}
	}
	first, second := market.Span{From: eight, To: eight + 1}, market.Span{From: 2 * eight, To: 2*eight + 1}
	check(first, second)
	for n, when := range []int64{2 * eight, eight} {
		if _, err := store.Append(ctx, market.Batch{Series: win.Series, Points: []market.Point{{Time: when, Sequence: when, Price: "0", Origin: "fixture", Received: when + 5000}}}); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			check(first)
		}
	}
	check()
	win.From = 1
	win.To = eight
	check(market.Span{From: 1, To: eight - 3000})
}

func TestFundingCadenceRequiresTheIntermediateUTCSlotEvenOnASeparatePage(t *testing.T) {
	ctx := t.Context()
	store, series := fundingFixture(t)
	const hour = 60 * market.Minute
	window := market.Window{Series: series, Span: market.Span{From: 2 * hour, To: 8*hour + 1}}
	point := func(h int64) market.Point {
		return market.Point{Time: h * hour, Sequence: h * hour, Price: "0", Origin: "fixture", Received: h*hour + 1000}
	}
	appendRates := func(w market.Span, points ...market.Point) {
		t.Helper()
		if _, err := store.Append(ctx, market.Batch{Series: window.Series, Points: points, Covered: []market.Span{w}}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(w market.Window, want ...market.Span) {
		t.Helper()
		p, err := store.Read(ctx, w, market.Cursor{}, 20)
		if err != nil || !slices.Equal(p.Gaps, want) {
			t.Errorf("query: got %v want %v: %v", p.Gaps, want, err)
		}
		g, err := store.Downloads(ctx, w)
		if err != nil || !slices.Equal(g, want) {
			t.Errorf("download: got %v want %v: %v", g, want, err)
		}
	}
	four := market.Span{From: 4 * hour, To: 4*hour + 1}
	appendRates(market.Span{From: 2 * hour, To: 3 * hour}, point(2))
	appendRates(market.Span{From: 3 * hour, To: window.To}, point(8))
	check(window, four)
	narrow := window
	narrow.Span = four
	check(narrow, four)
	appendRates(four, point(4))
	check(window)
	// Once the 05:00 assessment is found, the 06:00 assessment
	// also needs independent evidence, even outside the first page.
	appendRates(market.Span{From: 5 * hour, To: 5*hour + 1}, point(5))
	six := market.Span{From: 6 * hour, To: 6*hour + 1}
	check(window, six)
	appendRates(six, point(6))
	check(window)
}

func TestFundingCadenceDetectsConsecutiveMissesInsideANarrowRead(t *testing.T) {
	ctx := t.Context()
	store, series := fundingFixture(t)
	const hour = 60 * market.Minute
	w := market.Window{Series: series, Span: market.Span{From: hour, To: 8*hour + 1}}
	point := func(h int64) market.Point {
		return market.Point{Time: h * hour, Sequence: h * hour, Price: "0", Origin: "fixture", Received: h*hour + 1000}
	}
	if _, err := store.Append(ctx, market.Batch{Series: w.Series, Points: []market.Point{point(1), point(8)}, Covered: []market.Span{w.Span}}); err != nil {
		t.Fatal(err)
	}
	two := market.Span{From: 2 * hour, To: 2*hour + 1}
	four := market.Span{From: 4 * hour, To: 4*hour + 1}
	check := func(want ...market.Span) {
		t.Helper()
		p, err := store.Read(ctx, w, market.Cursor{}, 20)
		if err != nil || !slices.Equal(p.Gaps, want) {
			t.Errorf("got %v want %v: %v", p.Gaps, want, err)
		}
	}
	check(two, four)
	w.Span = market.Span{From: 3 * hour, To: 5 * hour}
	check(four)
	if _, err := store.Append(ctx, market.Batch{Series: w.Series, Points: []market.Point{point(4)}}); err != nil {
		t.Fatal(err)
	}
	check()
	w.From = hour
	check(two)
}

func TestCompleteIDsDoNotInvalidateScannedPrefixOrDropThePendingTail(t *testing.T) {
	ctx := t.Context()
	s := NewMarketStore(testpostgres.New(t))
	i := market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, NativeID: "P", Key: "okx:SPOT:P", Feeds: []string{market.Trades}}
	if err := s.SaveCatalog(ctx, i.Scope, []market.Instrument{i}, 1); err != nil {
		t.Fatal(err)
	}
	w := market.Window{Series: market.Series{Key: i.Key, Feed: market.Trades}, Span: market.Span{From: 100, To: 121}}
	p := func(n int64) market.Point {
		return market.Point{Time: n * 10, Sequence: n, Price: "1", Origin: "fixture", Quantity: "1"}
	}
	for _, b := range []market.Batch{
		{Series: w.Series, Points: []market.Point{p(10), p(12)}, Breaks: []market.SequenceBreak{{First: p(10), Last: p(12)}}, Capture: true},
		{Series: w.Series, Points: []market.Point{p(11)}, Covered: []market.Span{{From: 100, To: 120}}},
	} {
		if _, err := s.Append(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	gaps, err := s.Missing(ctx, w)
	pending, pErr := s.Pending(ctx, w.Series)
	want := []market.Span{{From: 120, To: 121}}
	if err != nil || pErr != nil || !slices.Equal(gaps, want) || !slices.Equal(pending, want) {
		t.Fatal("wrong time barrier", gaps, pending, err, pErr)
	}
}

func TestRangeReadRetainsExactColumnsAcrossPageBoundaries(t *testing.T) {
	ctx := t.Context()
	s := NewMarketStore(testpostgres.New(t))
	scope := market.Scope{Venue: "binance", Segment: "SPOT"}
	key := scope.Identity("XTEST")
	if err := s.SaveCatalog(ctx, scope, []market.Instrument{{Scope: scope, NativeID: "XTEST", Key: key, Feeds: []string{market.Aggregates, market.Bars}}}, 1); err != nil {
		t.Fatal(err)
	}
	w := market.Window{Series: market.Series{Key: key, Feed: market.Aggregates}, Span: market.Span{From: 1, To: 301}}
	points := make([]market.Point, 1001)
	for n := range points {
		id := 9007199254740993 + int64(n)
		points[n] = market.Point{Time: int64(1 + n/4), Sequence: id, Received: int64(2000 + n), Origin: "fixture", Price: "100.0000000000000000001", Quantity: "0.001", Side: "sell", FirstID: strconv.FormatInt(id*2, 10), LastID: strconv.FormatInt(id*2+1, 10)}
	}
	if n, err := s.Append(ctx, market.Batch{Series: w.Series, Points: points, Covered: []market.Span{w.Span}}); err != nil || n != int64(len(points)) {
		t.Fatal(n, err)
	}
	var after market.Cursor
	for offset := 0; offset < len(points); {
		end := min(len(points), offset+257)
		page, err := s.Read(ctx, w, after, 257)
		if err != nil || !slices.Equal(page.Items, points[offset:end]) || len(page.Gaps) != 0 {
			t.Fatal("range mismatch", err, offset, len(page.Items), page.Gaps)
		}
		after = points[end-1].Cursor()
		if end < len(points) && (page.Next == nil || *page.Next != after) || end == len(points) && page.Next != nil {
			t.Fatal("wrong continuation", offset, page.Next)
		}
		offset = end
	}
	empty, err := s.Read(ctx, w, after, 1)
	if err != nil || empty.Items == nil || len(empty.Items) > 0 || empty.Next != nil {
		t.Fatal("end cursor", empty, err)
	}
	w.Feed = market.Bars
	w.Span = market.Span{From: market.Minute, To: 3 * market.Minute}
	candle := market.Point{Time: market.Minute, Sequence: market.Minute, Origin: "fixture", Received: 120012, Open: "10.01", High: "10.35", Low: "9.21", Price: "10.07", Quantity: "0"}
	if _, err := s.Append(ctx, market.Batch{Series: w.Series, Points: []market.Point{candle}, Covered: []market.Span{{From: market.Minute, To: 2 * market.Minute}}}); err != nil {
		t.Fatal(err)
	}
	page, err := s.Read(ctx, w, market.Cursor{}, 250000)
	if err != nil || !slices.Equal(page.Items, []market.Point{candle}) || !slices.Equal(page.Gaps, []market.Span{{From: 2 * market.Minute, To: 3 * market.Minute}}) {
		t.Fatal(page, err)
	}
}

func TestMergedTradeOrderRejectsReversedTimeWithoutPoisoningRepairs(t *testing.T) {
	ctx := t.Context()
	store := NewMarketStore(testpostgres.New(t))
	for _, tc := range []struct {
		venue, feed string
	}{{"okx", market.Trades}, {"binance", market.Aggregates}} {
		t.Run(tc.feed, func(t *testing.T) {
			scope := market.Scope{Venue: tc.venue, Segment: "SPOT"}
			item := market.Instrument{Scope: scope, NativeID: "X", Key: scope.Identity("X"), Feeds: []string{tc.feed}}
			if err := store.SaveCatalog(ctx, scope, []market.Instrument{item}, 1); err != nil {
				t.Fatal(err)
			}
			s := market.Series{Key: item.Key, Feed: tc.feed}
			put := func(id, at, until int64, capture bool) error {
				b := market.Batch{Series: s, Points: []market.Point{{Sequence: id, Time: at, Price: "1", Quantity: "1"}}, Capture: capture}
				if until > 0 {
					b.Covered = []market.Span{{From: at, To: until}}
				}
				_, err := store.Append(ctx, b)
				return err
			}
			if err := put(10, 100, 110, true); err != nil {
				t.Fatal(err)
			}
			if err := put(8, 110, 121, false); !errors.Is(err, market.ErrSequence) {
				t.Error("accepted a later timestamp with a lower sequence")
			}
			if err := put(12, 95, 100, true); !errors.Is(err, market.ErrSequence) {
				t.Error("advanced live cursor to an earlier timestamp")
			}
			last, err := store.LastCapture(ctx, s)
			if err != nil || last == nil || last.Sequence != 10 {
				t.Errorf("cursor changed: %+v %v", last, err)
			}
			w := market.Window{Series: s, Span: market.Span{From: 95, To: 121}}
			page, err := store.Read(ctx, w, market.Cursor{}, 10)
			if err != nil || len(page.Items) != 1 || !slices.Equal(page.Gaps, []market.Span{{From: 95, To: 100}, {From: 110, To: 121}}) {
				t.Errorf("invalid batch or its coverage persisted: %+v %v", page, err)
			}
			if err := put(15, 200, 201, false); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Append(ctx, market.Batch{Series: s, Covered: []market.Span{{From: 110, To: 200}}}); err != nil {
				t.Fatal(err)
			}
			if err := put(11, 180, 0, false); err != nil {
				t.Fatal(err)
			}
			if err := put(14, 120, 0, false); !errors.Is(err, market.ErrSequence) {
				t.Error("accepted a reversed sequence inside a scanned break")
			}
			w.From, w.To = 100, 201
			plan, err := store.Downloads(ctx, w)
			if err != nil || !slices.Equal(plan, []market.Span{{From: 180, To: 201}}) {
				t.Fatalf("repair plan: %v %v", plan, err)
			}
			for _, id := range []int64{14, 13, 12} {
				if err := put(id, 180, 0, false); err != nil {
					t.Fatal("valid same-ms late trade", err)
				}
			}
			page, err = store.Read(ctx, w, market.Cursor{}, 10)
			if err != nil || len(page.Gaps) > 0 || len(page.Items) != 6 {
				t.Fatalf("unrepaired: %+v %v", page, err)
			}
			for j, p := range page.Items {
				if p.Sequence != int64(10+j) {
					t.Fatal("bad order after recovery", page.Items)
				}
			}
		})
	}
}
