package archive_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

func TestMain(m *testing.M) { os.Exit(testpostgres.Run(m)) }

type scripted struct {
	history func(context.Context, market.Window, func(market.Batch) error) error
	stream  func(context.Context, func(market.Point) error) error
	item    market.Instrument
}

func (s *scripted) Families(context.Context, market.Scope) ([]string, error) { return []string{}, nil }
func (s *scripted) Discover(context.Context, market.Scope) ([]market.Instrument, error) {
	return []market.Instrument{s.item}, nil
}
func (s *scripted) Stream(ctx context.Context, _ market.Instrument, _ string, connected func(), emit func(market.Point) error) error {
	connected()
	return s.stream(ctx, emit)
}
func (s *scripted) History(ctx context.Context, _ market.Instrument, w market.Window, emit func(market.Batch) error) error {
	return s.history(ctx, w, emit)
}

type visitor struct {
	log  []string
	stop func()
}

func (v *visitor) Observe(_ context.Context, p market.Point) error {
	v.log = append(v.log, fmt.Sprintf("tick:%d", p.Sequence))
	if p.Sequence == 4 && v.stop != nil {
		v.stop()
	}
	return nil
}
func (v *visitor) Gap(g market.Span) error {
	v.log = append(v.log, fmt.Sprintf("gap:%d-%d", g.From, g.To))
	return nil
}

type cancelOnGap struct {
	visitor
	cancel context.CancelFunc
}

func (v *cancelOnGap) Gap(g market.Span) error {
	v.cancel()
	return v.visitor.Gap(g)
}

func TestReplayStopsBetweenCallbacksAndAtCompletion(t *testing.T) {
	one := market.Point{Time: 12, Sequence: 4}
	first := market.Span{From: 2, To: 4}
	last := market.Span{From: 14, To: 19}
	for _, tc := range []struct {
		name string
		page market.Slice
		want []string
	}{
		{"last print", market.Slice{Items: []market.Point{one}}, []string{"tick:4"}},
		{"print before tail", market.Slice{Items: []market.Point{one}, Gaps: []market.Span{last}}, []string{"tick:4"}},
		{"gap before print", market.Slice{Items: []market.Point{one}, Gaps: []market.Span{first}}, []string{"gap:2-4"}},
		{"gaps without points", market.Slice{Gaps: []market.Span{first, last}}, []string{"gap:2-4"}},
		{"empty", market.Slice{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if len(tc.want) == 0 {
				cancel()
			}
			v := &cancelOnGap{visitor: visitor{stop: cancel}, cancel: cancel}
			err := archive.Replay(ctx, tc.page, v)
			if !errors.Is(err, context.Canceled) || !slices.Equal(v.log, tc.want) {
				t.Fatalf("replay continued or completed after cancellation: %v, %v", v.log, err)
			}
		})
	}
}

func TestInterruptedHistoryResumesAndGapSurvivesReplay(t *testing.T) {
	ctx := t.Context()
	s := &scripted{item: market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", State: "live", Feeds: []string{"1m", "trades"}}}
	store := postgres.NewMarketStore(testpostgres.New(t))
	a := archive.New(store, s)
	if count, err := a.Discover(ctx, s.item.Scope); err != nil || count != 1 {
		t.Fatal(err)
	}
	w := market.Window{Series: market.Series{Key: s.item.Key, Feed: market.Bars}, Span: market.Span{From: 60000, To: 300000}}
	var requests []market.Span
	attempts := map[int64]int{}
	repair := false
	s.history = func(ctx context.Context, window market.Window, emit func(market.Batch) error) error {
		requests = append(requests, window.Span)
		for t := window.From; t < window.To; t += market.Minute {
			if err := ctx.Err(); err != nil {
				return err
			}
			attempts[t]++
			if (t == 120000 && !repair) || (t == 240000 && attempts[t] == 1) {
				continue
			}
			p := market.Point{Sequence: t, Time: t, Price: "2", Quantity: "0", Origin: "fixture", Received: 310000}
			if err := emit(market.Batch{Series: w.Series, Points: []market.Point{p}, Covered: []market.Span{{From: t, To: t + market.Minute}}}); err != nil {
				return err
			}
		}
		return nil
	}
	interrupted, cancel := context.WithCancel(ctx)
	var interim archive.Report
	partial, err := a.Fill(interrupted, w, func(r archive.Report) {
		if r.Written == 1 {
			interim = r
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected interruption: %v", err)
	}
	if interim.Gaps != nil || partial.Written != 1 || !slices.Equal(partial.Gaps, []market.Span{{From: 120000, To: 300000}}) {
		t.Errorf("wrong coverage on cancellation: progress %v stopped %v", interim.Gaps, partial.Gaps)
	}
	report, err := a.Fill(ctx, w, nil)
	if err != nil || report.Written != 2 || report.State != "partial" || len(report.Gaps) != 1 || requests[1].From != 120000 || attempts[60000] != 1 || attempts[240000] != 2 {
		t.Fatalf("resume: %+v %v %v", report, err, requests)
	}
	page, err := store.Read(ctx, w, market.Cursor{}, 8)
	if err != nil {
		t.Fatal(err)
	}
	v := new(visitor)
	if err := archive.Replay(ctx, page, v); err != nil || !slices.Equal(v.log, []string{"tick:60000", "gap:120000-180000", "tick:180000", "tick:240000"}) {
		t.Fatalf("missing interval was hidden: %v %v", err, v.log)
	}
	if page.Items[0].Quantity != "0" || page.Items[0].ReadyAt(market.Bars) != 120000 {
		t.Fatal("zero-volume candle or close time lost")
	}
	repair = true
	report, err = a.Fill(ctx, w, nil)
	if err != nil || report.Written != 1 || len(report.Gaps) != 0 {
		t.Fatalf("repair: %+v %v", report, err)
	}
	report, err = a.Fill(ctx, w, nil)
	if err != nil || report.Written != 0 || report.Pages != 0 {
		t.Fatalf("unnecessary redownload: %+v %v", report, err)
	}

	// A WS jump must backfill the ledger without sending a stale tick into
	// the live strategy. A duplicate frame cannot consume liquidity twice.
	makePoint := func(id int64) market.Point {
		return market.Point{Time: 1000 + id, Sequence: id, Price: "3", Quantity: "1", Origin: "mock"}
	}
	s.history = func(_ context.Context, w market.Window, emit func(market.Batch) error) error {
		if w.From != 1001 || w.To != 1004 {
			t.Fatalf("unexpected repair request %+v", w)
		}
		return emit(market.Batch{Series: w.Series, Points: []market.Point{makePoint(1), makePoint(2), makePoint(3)}, Covered: []market.Span{w.Span}})
	}
	live, stop := context.WithCancel(ctx)
	s.stream = func(ctx context.Context, emit func(market.Point) error) error {
		for _, id := range []int64{1, 1, 3, 4} {
			if err := emit(makePoint(id)); err != nil {
				t.Fatal(err)
			}
		}
		<-ctx.Done()
		return context.Canceled
	}
	v = &visitor{stop: stop}
	i, err := store.Instrument(ctx, w.Key)
	if err != nil {
		t.Fatal(err)
	}
	report, err = a.Follow(live, i, market.Trades, nil, v)
	if !errors.Is(err, context.Canceled) || report.Written != 4 || report.Repairs != 1 || !slices.Equal(v.log, []string{"tick:1", "gap:1001-1004", "tick:3", "tick:4"}) {
		t.Fatalf("live/backfill: %+v %v %s", report, v.log, err)
	}
}

func TestJobsSerializeAndJoin(t *testing.T) {
	jobs := archive.NewJobs(t.Context())
	entered := make(chan struct{})
	work := func(ctx context.Context, update archive.Progress) (archive.Report, error) {
		report := archive.Report{State: "streaming"}
		update(report)
		close(entered)
		<-ctx.Done()
		return report, ctx.Err()
	}
	job, err := jobs.Start("record", market.Window{}, "", archive.Background(work))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("no worker")
	}
	if _, err := jobs.Start("record", job.Window, "", archive.Background(work)); err == nil {
		t.Fatal("duplicate recorder")
	}
	if jobs.Stop("wrong") == nil || jobs.Stop(job.ID) != nil {
		t.Fatal("wrong cancellation target")
	}
	jobs.Close()
	if done := jobs.List()[0]; done.State != "stopped" || done.Finished == 0 {
		t.Fatalf("unjoined worker: %+v", done)
	}
	if _, err := jobs.Start("record", job.Window, "", archive.Background(work)); err == nil {
		t.Fatal("worker after shutdown")
	}
}

func (s *scripted) Quote(context.Context, market.Instrument) (market.Quote, error) {
	return market.Quote{}, nil
}

func TestReconnectRetainsWatermarkAndRefusesStaleHistory(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	i := market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, Key: "okx:SPOT:ONE", NativeID: "ONE", Listed: true, State: "live", Feeds: []string{market.Trades}}
	s := &scripted{item: i}
	store := postgres.NewMarketStore(testpostgres.New(t))
	a := archive.New(store, s)
	if _, err := a.Discover(ctx, i.Scope); err != nil {
		t.Fatal(err)
	}
	series := market.Series{Key: i.Key, Feed: market.Trades}
	point := func(n int64) market.Point {
		return market.Point{Time: 1000 + 10*n, Sequence: n, Price: "1", Quantity: "2"}
	}
	// The initial frame may be partway through its millisecond.
	record, end := context.WithCancel(ctx)
	s.stream = func(ctx context.Context, emit func(market.Point) error) error {
		for _, n := range []int64{10, 11} {
			if err := emit(point(n)); err != nil {
				return err
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}
	r, err := a.Follow(record, i, market.Trades, func(r archive.Report) {
		if r.Written == 2 {
			end()
		}
	}, nil)
	if r.Written != 2 || !errors.Is(err, context.Canceled) {
		t.Fatalf("capture: %+v %v", r, err)
	}
	last, err := store.LastCapture(ctx, series)
	if err != nil || last == nil || last.Sequence != 11 {
		t.Fatalf("lost cursor: %+v %v", last, err)
	}
	win := market.Window{Series: series, Span: market.Span{From: 1100, To: 1111}}
	gaps, err := store.Missing(ctx, win)
	if err != nil || !slices.Equal(gaps, []market.Span{{From: 1100, To: 1101}, {From: 1110, To: 1111}}) {
		t.Fatalf("partial millisecond claimed complete: %v %v", gaps, err)
	}

	// A stale REST response must not certify a WS jump even if the request
	// itself succeeded. The simulation may never receive 13 as a valid tick.
	s.history = func(_ context.Context, w market.Window, emit func(market.Batch) error) error {
		return emit(market.Batch{Series: w.Series, Covered: []market.Span{w.Span}})
	}
	first := make(chan struct{})
	runs := 0
	s.stream = func(ctx context.Context, emit func(market.Point) error) error {
		runs++
		if err := emit(point(11)); err != nil {
			return err
		}
		if runs == 1 {
			select {
			case <-first:
			case <-ctx.Done():
			}
			return errors.New("connection dropped")
		}
		if err := emit(point(10)); err != nil {
			return err
		}
		if err := emit(point(13)); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}
	log := new(visitor)
	r, err = a.Follow(ctx, i, market.Trades, nil, &signallingVisitor{visitor: log, first: first})
	if err == nil || len(r.Gaps) != 1 || r.Reconnects != 1 {
		t.Fatalf("gap not reported: %+v %v", r, err)
	}
	var delivered []string
	for _, entry := range log.log {
		if strings.HasPrefix(entry, "tick:") {
			delivered = append(delivered, entry)
		}
	}
	if !slices.Equal(delivered, []string{"tick:11"}) {
		t.Fatalf("unverified or duplicate trade: %v", delivered)
	}
	win.From, win.To = 1110, 1131
	gaps, err = store.Missing(ctx, win)
	if err != nil || !slices.Equal(gaps, []market.Span{win.Span}) {
		t.Fatalf("false coverage %v %v", gaps, err)
	}
	s.history = func(_ context.Context, w market.Window, emit func(market.Batch) error) error {
		return emit(market.Batch{Series: w.Series, Points: []market.Point{point(13), point(13), point(11)}, Covered: []market.Span{w.Span}})
	}
	report, err := a.Fill(ctx, win, nil)
	if err != nil || report.State != "partial" || len(report.Gaps) != 1 {
		t.Fatalf("duplicates erased the known break: %+v %v", report, err)
	}
	s.history = func(_ context.Context, w market.Window, emit func(market.Batch) error) error {
		return emit(market.Batch{Series: w.Series, Points: []market.Point{point(12)}, Covered: []market.Span{w.Span}})
	}
	report, err = a.Fill(ctx, win, nil)
	if err != nil || report.State != "complete" || len(report.Gaps) != 0 {
		t.Fatalf("verified repair left open: %+v %v", report, err)
	}

	// A stalled repair does not block the durable live cursor.
	waiting := make(chan struct{})
	record, finish := context.WithCancel(ctx)
	s.history = func(ctx context.Context, w market.Window, emit func(market.Batch) error) error {
		close(waiting)
		<-ctx.Done()
		return ctx.Err()
	}
	s.stream = func(ctx context.Context, emit func(market.Point) error) error {
		if err := emit(point(17)); err != nil {
			return err
		}
		select {
		case <-waiting:
		case <-ctx.Done():
			return ctx.Err()
		}
		if err := emit(point(18)); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}
	var whileBlocked []market.Span
	r, err = a.Follow(record, i, market.Trades, func(r archive.Report) {
		if r.Latest != nil && r.Latest.Sequence == 18 {
			whileBlocked = slices.Clone(r.Gaps)
			finish()
		}
	}, nil)
	last, readErr := store.LastCapture(ctx, series)
	pending, gapErr := store.Pending(ctx, series)
	if !errors.Is(err, context.Canceled) || readErr != nil || gapErr != nil || len(pending) != 1 || last.Sequence != 18 {
		t.Fatalf("stalled behind backfill: %v %v %v %v", err, readErr, pending, last)
	}
	if !slices.Equal(whileBlocked, pending) || !slices.Equal(r.Gaps, pending) {
		t.Fatalf("repair disappeared before confirmation: during %v final %v pending %v", whileBlocked, r.Gaps, pending)
	}
}

type signallingVisitor struct {
	*visitor
	first chan struct{}
}

func (v *signallingVisitor) Observe(ctx context.Context, p market.Point) error {
	if err := v.visitor.Observe(ctx, p); err != nil {
		return err
	}
	if len(v.log) == 1 {
		close(v.first)
	}
	return nil
}

func (s *scripted) FundingSchedule(context.Context, market.Instrument) (market.FundingSchedule, error) {
	return market.FundingSchedule{}, nil
}

func TestHistoryAndInterruptedRepairVerifyDistinctIDsWithoutReplayingFinishedPages(t *testing.T) {
	ctx := t.Context()
	i := market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", State: "live", Listed: true, Feeds: []string{market.Trades}}
	source := &scripted{item: i}
	store := postgres.NewMarketStore(testpostgres.New(t))
	a := archive.New(store, source)
	if _, err := a.Discover(ctx, i.Scope); err != nil {
		t.Fatal(err)
	}
	series := market.Series{Key: i.Key, Feed: market.Trades}
	w := market.Window{Series: series, Span: market.Span{From: 100, To: 161}}
	point := func(id int64) market.Point {
		return market.Point{Time: id * 10, Sequence: id, Origin: "fixture", Quantity: "1", Price: "100"}
	}
	// A market REST page can itself prove an ID hole even without a socket.
	source.history = func(_ context.Context, w market.Window, emit func(market.Batch) error) error {
		return emit(market.Batch{Series: w.Series, Points: []market.Point{point(16), point(13), point(13), point(10)}, Covered: []market.Span{w.Span}})
	}
	if r, err := a.Fill(ctx, w, nil); err != nil || len(r.Gaps) != 1 || r.State != "partial" {
		t.Fatalf("missing IDs hidden: %+v %v", r, err)
	}
	source.history = func(_ context.Context, w market.Window, emit func(market.Batch) error) error {
		return emit(market.Batch{Series: series, Points: []market.Point{point(11), point(12), point(14), point(15)}, Covered: []market.Span{w.Span}})
	}
	if r, err := a.Fill(ctx, w, nil); err != nil || len(r.Gaps) != 0 {
		t.Fatal(r, err)
	}
	// A simultaneous paper consumer missed two ticks, but the verified
	// archive must not go backwards.
	if _, err := store.Append(ctx, market.Batch{Series: series, Points: []market.Point{point(13)}, Breaks: []market.SequenceBreak{{First: point(10), Last: point(13)}}}); err != nil {
		t.Fatal(err)
	}
	if gaps, err := store.Missing(ctx, w); err != nil || len(gaps) > 0 {
		t.Fatal("paper poisoned the archive", gaps, err)
	}

	w.From, w.To = 160, 221
	if _, err := store.Append(ctx, market.Batch{Series: series, Points: []market.Point{point(22)}, Capture: true, Breaks: []market.SequenceBreak{{First: point(16), Last: point(22)}}}); err != nil {
		t.Fatal(err)
	}
	errStop := errors.New("reader disconnected")
	source.history = func(_ context.Context, req market.Window, emit func(market.Batch) error) error {
		if req.From != 161 {
			t.Fatal("repeated archived prefix", req)
		}
		if err := emit(market.Batch{Series: series, Points: []market.Point{point(22), point(21), point(20)}, Covered: []market.Span{{From: 201, To: 221}}}); err != nil {
			return err
		}
		return errStop
	}
	if r, err := a.Fill(ctx, w, nil); !errors.Is(err, errStop) || !slices.Equal(r.Gaps, []market.Span{w.Span}) {
		t.Errorf("receipt must preserve full unresolved sequence, not HTTP plan: %v %v", r.Gaps, err)
	}
	page, err := store.Read(ctx, w, market.Cursor{}, 10)
	if err != nil || !slices.Equal(page.Gaps, []market.Span{w.Span}) {
		t.Fatalf("partial page lifted integrity barrier: %+v %v", page, err)
	}
	source.history = func(_ context.Context, req market.Window, emit func(market.Batch) error) error {
		if req.From != 161 || req.To != 201 {
			t.Fatal("failed to resume precise incomplete range", req)
		}
		return emit(market.Batch{Series: series, Points: []market.Point{point(20), point(19), point(17)}, Covered: []market.Span{req.Span}})
	}
	if r, err := a.Fill(ctx, w, nil); err != nil || r.State != "partial" {
		t.Fatal(r, err)
	}
	source.history = func(_ context.Context, req market.Window, emit func(market.Batch) error) error {
		if req.From != 170 || req.To != 191 {
			t.Fatal("expected adjacent ID bounds only", req)
		}
		return emit(market.Batch{Series: series, Points: []market.Point{point(18)}, Covered: []market.Span{req.Span}})
	}
	if r, err := a.Fill(ctx, w, nil); err != nil || r.State != "complete" || len(r.Gaps) > 0 {
		t.Fatal(r, err)
	}
}

func TestRecorderRetriesPendingBreaksWithoutAnotherJump(t *testing.T) {
	ctx := t.Context()
	store := postgres.NewMarketStore(testpostgres.New(t))
	i := market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", State: "live", Listed: true, Feeds: []string{market.Trades}}
	source := &scripted{item: i}
	a := archive.New(store, source)
	if _, err := a.Discover(ctx, i.Scope); err != nil {
		t.Fatal(err)
	}
	series := market.Series{Key: i.Key, Feed: market.Trades}
	point := func(id int64) market.Point {
		return market.Point{Time: id * 10, Sequence: id, Origin: "fixture", Quantity: "1", Price: "100"}
	}
	for _, first := range []int64{10, 20} {
		if _, err := store.Append(ctx, market.Batch{Series: series, Points: []market.Point{point(first), point(first + 2)}, Capture: true, Breaks: []market.SequenceBreak{{First: point(first), Last: point(first + 2)}}}); err != nil {
			t.Fatal(err)
		}
	}
	source.stream = func(ctx context.Context, _ func(market.Point) error) error { <-ctx.Done(); return ctx.Err() }
	var calls []int64
	source.history = func(_ context.Context, w market.Window, emit func(market.Batch) error) error {
		calls = append(calls, w.From)
		if len(calls) == 1 {
			return errors.New("temporary public REST failure")
		}
		return emit(market.Batch{Series: w.Series, Points: []market.Point{point(w.From/10 + 1)}, Covered: []market.Span{w.Span}})
	}
	run, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	result, err := a.Follow(run, i, market.Trades, func(r archive.Report) {
		if r.Repairs >= 3 && len(r.Gaps) == 0 {
			cancel()
		}
	}, nil)
	if !errors.Is(err, context.Canceled) || !slices.Equal(calls, []int64{100, 200, 100}) || result.Written != 2 || len(result.Gaps) > 0 {
		t.Fatal(calls, result, err)
	}
}

func TestHistoryAndLiveObservationsMustProveOneContinuousSequence(t *testing.T) {
	ctx := t.Context()
	store := postgres.NewMarketStore(testpostgres.New(t))
	for n, tc := range []struct {
		feed      string
		last      int64
		liveFirst bool
	}{
		{market.Trades, 120, true},
		{market.Trades, 100, true},
		{market.Aggregates, 120, false},
		{market.Aggregates, 100, false},
	} {
		t.Run(fmt.Sprintf("%s-%d", tc.feed, tc.last), func(t *testing.T) {
			scope := market.Scope{Venue: "okx", Segment: "SPOT"}
			if tc.feed == market.Aggregates {
				scope.Venue = "binance"
			}
			symbol := fmt.Sprintf("X%d", n)
			i := market.Instrument{Scope: scope, NativeID: symbol, Key: scope.Identity(symbol), State: "live", Listed: true, Feeds: []string{tc.feed}}
			src := &scripted{item: i}
			a := archive.New(store, src)
			if _, err := a.Discover(ctx, scope); err != nil {
				t.Fatal(err)
			}
			w := market.Window{Series: market.Series{Key: i.Key, Feed: tc.feed}, Span: market.Span{From: 100, To: tc.last + 1}}
			last := market.Point{Time: tc.last, Sequence: 12, Price: "100", Quantity: "1", Origin: "ws"}
			appendLast := func() {
				t.Helper()
				if _, err := store.Append(ctx, market.Batch{Series: w.Series, Points: []market.Point{last}, Capture: true}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.liveFirst {
				appendLast()
			}
			calls := 0
			src.history = func(_ context.Context, req market.Window, emit func(market.Batch) error) error {
				calls++
				if req != w {
					t.Errorf("wrong repair range: %+v", req)
				}
				id := int64(9 + calls)
				point := market.Point{Time: 100 + (tc.last-100)*(id-10)/2, Sequence: id, Price: "100", Quantity: "1", Origin: "rest"}
				return emit(market.Batch{Series: w.Series, Points: []market.Point{point}, Covered: []market.Span{req.Span}})
			}
			r, err := a.Fill(ctx, w, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.liveFirst {
				if r.State != "partial" || !slices.Equal(r.Gaps, []market.Span{w.Span}) {
					t.Errorf("reported complete with #11 missing: %+v", r)
				}
			} else {
				if r.State != "complete" {
					t.Errorf("premature barrier: %+v", r)
				}
				appendLast()
			}
			page, err := store.Read(ctx, w, market.Cursor{}, 10)
			if err != nil || len(page.Items) != 2 || !slices.Equal(page.Gaps, []market.Span{w.Span}) {
				t.Errorf("read hid the merged jump: %+v %v", page, err)
			}
			v := new(visitor)
			if err := archive.Replay(ctx, page, v); err != nil || !slices.Equal(v.log, []string{fmt.Sprintf("gap:100-%d", tc.last+1)}) {
				t.Error("replay crossed unresolved IDs", v.log, err)
			}
			if r, err := a.Fill(ctx, w, nil); err != nil || r.State != "complete" || r.Written != 1 || calls != 2 {
				t.Fatal("skipped #11 repair", r, err, calls)
			}
			page, err = store.Read(ctx, w, market.Cursor{}, 10)
			v = new(visitor)
			if err != nil || archive.Replay(ctx, page, v) != nil || !slices.Equal(v.log, []string{"tick:10", "tick:11", "tick:12"}) || page.Items[2].Origin != "ws" {
				t.Fatal("bad repaired stream", v.log, err)
			}
		})
	}
}

func TestQuietChannelDoesNotPublishAnObservation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		i := market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", Listed: true, State: "live", Feeds: []string{market.Trades}}
		s := &scripted{item: i}
		s.stream = func(ctx context.Context, _ func(market.Point) error) error {
			<-ctx.Done()
			return ctx.Err()
		}
		v := new(visitor)
		var statuses []string
		completed, err := archive.New(nil, s).Follow(ctx, i, market.Trades, func(r archive.Report) {
			statuses = append(statuses, r.State)
			if r.State == "listening" {
				cancel()
			}
		}, v)
		if !errors.Is(err, context.Canceled) || !slices.Equal(statuses, []string{"connecting", "listening"}) || len(v.log) > 0 || completed.Latest != nil || completed.Received != 0 || completed.Written != 0 || completed.Pages != 0 {
			t.Fatalf("quiet stream reported trades: %v %+v %+v %v", statuses, completed, v.log, err)
		}
	})
}

type lostBreak struct {
	market.Store
	committed bool
}

func (s lostBreak) Append(ctx context.Context, b market.Batch) (int64, error) {
	if len(b.Breaks) > 0 {
		if s.committed {
			if _, err := s.Store.Append(ctx, b); err != nil {
				return 0, err
			}
		}
		return 0, errors.New("commit receipt lost")
	}
	return s.Store.Append(ctx, b)
}

func TestPaperStopsWhenTheJumpCannotBeConfirmed(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprintf("committed=%t", committed), func(t *testing.T) {
			store := postgres.NewMarketStore(testpostgres.New(t))
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			i := market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", State: "live", Listed: true, Feeds: []string{market.Trades}}
			src := &scripted{item: i}
			a := archive.New(lostBreak{Store: store, committed: committed}, src)
			if _, err := a.Discover(ctx, i.Scope); err != nil {
				t.Fatal(err)
			}
			src.stream = func(ctx context.Context, emit func(market.Point) error) error {
				for _, id := range []int64{10, 14, 11, 15} {
					if err := emit(market.Point{Sequence: id, Time: id * 10, Price: "10", Quantity: "1"}); err != nil {
						return err
					}
				}
				<-ctx.Done()
				return ctx.Err()
			}
			v := new(visitor)
			r, err := a.Follow(ctx, i, market.Trades, nil, v)
			if err == nil || !strings.Contains(err.Error(), "could not confirm") || r.Gaps != nil || r.Reconnects != 0 || r.Written != 1 || !slices.Equal(v.log, []string{"tick:10", "gap:100-141"}) {
				t.Fatalf("unsafe paper continuation: %v %+v %v", v.log, r, err)
			}
			pending, readErr := store.Pending(ctx, market.Series{Key: i.Key, Feed: market.Trades})
			if readErr != nil || committed && !slices.Equal(pending, []market.Span{{From: 100, To: 141}}) || !committed && len(pending) > 0 {
				t.Fatalf("wrong durable repair: %v %v", pending, readErr)
			}
		})
	}
}

// The first stream dies while its jump is being repaired. The next one
// begins with an older frame whose predecessor was last seen by the strategy.
func TestPaperReconnectKeepsTheUnverifiedWatermark(t *testing.T) {
	for _, mode := range []string{"offline", "other-repair", "new-jump"} {
		t.Run(mode, func(t *testing.T) {
			store := postgres.NewMarketStore(testpostgres.New(t))
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			i := market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", State: "live", Listed: true, Feeds: []string{market.Trades}}
			src := &scripted{item: i}
			offline, fail := context.WithCancel(ctx)
			defer fail()
			if mode == "offline" {
				fail()
			}
			a := archive.New(unreadableCoverage{Store: store, offline: offline}, src)
			if _, err := a.Discover(ctx, i.Scope); err != nil {
				t.Fatal(err)
			}
			series := market.Series{Key: i.Key, Feed: market.Trades}
			point := func(id int64) market.Point {
				return market.Point{Time: 100 + 10*id, Sequence: id, Origin: "fixture", Price: "10", Quantity: "1"}
			}
			recovering := make(chan struct{})
			var latest archive.Report
			var calls, connections int
			src.history = func(ctx context.Context, w market.Window, emit func(market.Batch) error) error {
				calls++
				if calls == 1 {
					if latest.State != "repairing" || latest.Gaps != nil || latest.Latest == nil || latest.Latest.Sequence != 3 || latest.Written != 2 || latest.Received != 2 || latest.Repairs != 1 {
						t.Errorf("repair not visible before history starts: %+v", latest)
					}
					close(recovering)
					<-ctx.Done()
					return ctx.Err()
				}
				// Even a full time scan cannot explain the missing ID.
				return emit(market.Batch{Series: w.Series, Covered: []market.Span{w.Span}})
			}
			src.stream = func(ctx context.Context, emit func(market.Point) error) error {
				connections++
				if connections == 1 {
					for _, id := range []int64{0, 3} {
						if err := emit(point(id)); err != nil {
							return err
						}
					}
					select {
					case <-recovering:
						return errors.New("socket lost while backfilling")
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				if mode == "other-repair" {
					if _, err := store.Append(ctx, market.Batch{Series: series, Points: []market.Point{point(1), point(2)}, Covered: []market.Span{{From: 100, To: 131}}}); err != nil {
						return err
					}
				}
				if err := emit(point(1)); err != nil {
					return err
				}
				next := int64(4)
				if mode == "new-jump" {
					next = 6
				}
				if err := emit(point(next)); err != nil {
					return err
				}
				<-ctx.Done()
				return ctx.Err()
			}
			v := &visitor{stop: cancel}
			r, err := a.Follow(ctx, i, market.Trades, func(status archive.Report) { latest = status }, v)
			var delivered []string
			for _, entry := range v.log {
				if strings.HasPrefix(entry, "tick:") {
					delivered = append(delivered, entry)
				}
			}
			if connections != 2 || r.Reconnects != 1 {
				t.Fatal("did not reconnect once", connections, r, err)
			}
			if mode == "other-repair" {
				if !errors.Is(err, context.Canceled) || calls != 1 || !slices.Equal(delivered, []string{"tick:0", "tick:4"}) || r.Gaps == nil || len(r.Gaps) != 0 {
					t.Fatalf("concurrent recovery missed or replayed as live: %v calls=%d gaps=%v %v", delivered, calls, r.Gaps, err)
				}
				return
			}
			if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || !slices.Equal(delivered, []string{"tick:0"}) {
				t.Errorf("unverified liquidity reached paper run: %v %v", delivered, err)
			}
			if mode == "offline" && (r.Gaps != nil || err == nil || !strings.Contains(err.Error(), "coverage unavailable")) {
				t.Errorf("verification failure lost: %v %v", r.Gaps, err)
			}
			if mode == "new-jump" && !slices.Equal(r.Gaps, []market.Span{{From: 100, To: 161}}) {
				t.Error("earlier barrier lost", r.Gaps)
			}
		})
	}
}

// Fail only the coverage read. Event writes and the resume cursor are real.
type unreadableCoverage struct {
	market.Store
	offline context.Context
}

func (s unreadableCoverage) Missing(ctx context.Context, w market.Window) ([]market.Span, error) {
	if s.offline.Err() != nil {
		return nil, errors.New("coverage unavailable")
	}
	return s.Store.Missing(ctx, w)
}

func (s unreadableCoverage) Pending(ctx context.Context, series market.Series) ([]market.Span, error) {
	if s.offline.Err() != nil {
		return nil, errors.New("pending unavailable")
	}
	return s.Store.Pending(ctx, series)
}

func TestStoppedTaskNeverPublishesEmptyProofWhenFinalReadFails(t *testing.T) {
	store := postgres.NewMarketStore(testpostgres.New(t))
	i := market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", State: "live", Listed: true, Feeds: []string{market.Trades}}
	src := &scripted{item: i}
	ctx := t.Context()
	if _, err := archive.New(store, src).Discover(ctx, i.Scope); err != nil {
		t.Fatal(err)
	}
	w := market.Window{Series: market.Series{Key: i.Key, Feed: market.Trades}, Span: market.Span{From: 1, To: 500}}
	for _, kind := range []string{"history", "record"} {
		t.Run(kind, func(t *testing.T) {
			jobs := archive.NewJobs(ctx)
			defer jobs.Close()
			committed := make(chan struct{})
			src.history = func(ctx context.Context, req market.Window, emit func(market.Batch) error) error {
				if err := emit(market.Batch{Series: w.Series, Points: []market.Point{{Sequence: 1, Time: 10, Price: "1", Quantity: "2"}}, Covered: []market.Span{{From: 1, To: 50}}}); err != nil {
					return err
				}
				close(committed)
				<-ctx.Done()
				return ctx.Err()
			}
			src.stream = func(ctx context.Context, emit func(market.Point) error) error {
				if err := emit(market.Point{Sequence: 2, Time: 60, Price: "1", Quantity: "2"}); err != nil {
					return err
				}
				<-ctx.Done()
				return ctx.Err()
			}
			work := func(ctx context.Context, progress archive.Progress) (archive.Report, error) {
				a := archive.New(unreadableCoverage{Store: store, offline: ctx}, src)
				if kind == "history" {
					return a.Fill(ctx, w, progress)
				}
				ready := false
				return a.Follow(ctx, i, w.Feed, func(r archive.Report) {
					progress(r)
					if !ready && r.Written == 1 && r.Gaps != nil {
						ready = true
						close(committed)
					}
				}, nil)
			}
			job, err := jobs.Start(kind, w, "", archive.Background(work))
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-committed:
			case <-time.After(4 * time.Second):
				t.Fatal("no durable progress", jobs.List())
			}
			if jobs.Stop(job.ID) != nil {
				t.Fatal("not stopped")
			}
			jobs.Close()
			final := jobs.List()[0]
			if final.State != "stopped" || final.Gaps != nil || final.Written != 1 {
				t.Fatalf("misleading receipt: %+v", final)
			}
		})
	}
}

func TestRecorderResumesAnUnscannedMillisecondAfterIDsAreComplete(t *testing.T) {
	ctx := t.Context()
	db := testpostgres.New(t)
	store := postgres.NewMarketStore(db)
	i := market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", State: "live", Listed: true, Feeds: []string{market.Trades}}
	s := &scripted{item: i}
	a := archive.New(store, s)
	if _, err := a.Discover(ctx, i.Scope); err != nil {
		t.Fatal(err)
	}
	w := market.Window{Series: market.Series{Key: i.Key, Feed: market.Trades}, Span: market.Span{From: 100, To: 101}}
	point := func(id int64) market.Point {
		return market.Point{Time: 100, Sequence: id, Price: "1", Quantity: "1", Origin: "ws"}
	}
	if _, err := store.Append(ctx, market.Batch{Series: w.Series, Points: []market.Point{point(10), point(110)}, Capture: true, Breaks: []market.SequenceBreak{{First: point(10), Last: point(110)}}}); err != nil {
		t.Fatal(err)
	}
	interrupted := errors.New("next page unavailable")
	s.history = func(_ context.Context, _ market.Window, emit func(market.Batch) error) error {
		// 100 events all at the lower time boundary. The short page
		// confirming the beginning of that millisecond has not arrived.
		var rows []market.Point
		for id := int64(110); id > 10; id-- {
			rows = append(rows, point(id))
		}
		if err := emit(market.Batch{Series: w.Series, Points: rows}); err != nil {
			return err
		}
		return interrupted
	}
	if _, err := a.Fill(ctx, w, nil); !errors.Is(err, interrupted) {
		t.Fatal(err)
	}
	reopened := postgres.NewMarketStore(db)
	pending, err := reopened.Pending(ctx, w.Series)
	if err != nil || !slices.Equal(pending, []market.Span{w.Span}) {
		t.Fatal("lost the pending time scan before restart", pending, err)
	}
	s.stream = func(ctx context.Context, _ func(market.Point) error) error { <-ctx.Done(); return ctx.Err() }
	s.history = func(_ context.Context, q market.Window, emit func(market.Batch) error) error {
		if q != w {
			return fmt.Errorf("wrong recovery window %+v", q)
		}
		return emit(market.Batch{Series: w.Series, Points: []market.Point{point(10)}, Covered: []market.Span{q.Span}})
	}
	run, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	final, err := archive.New(reopened, s).Follow(run, i, w.Feed, func(r archive.Report) {
		if r.Repairs == 1 && len(r.Gaps) == 0 {
			stop()
		}
	}, nil)
	if !errors.Is(err, context.Canceled) || final.Repairs != 1 || final.Written != 0 || len(final.Gaps) != 0 {
		t.Fatal("did not resume without a new jump", final, err)
	}
	page, err := reopened.Read(ctx, w, market.Cursor{}, 120)
	if err != nil || len(page.Items) != 101 || len(page.Gaps) > 0 {
		t.Fatal(len(page.Items), page.Gaps, err)
	}
}

type firstScan struct {
	market.Store
	checked chan struct{}
}

func (s *firstScan) Pending(ctx context.Context, series market.Series) ([]market.Span, error) {
	result, err := s.Store.Pending(ctx, series)
	select {
	case <-s.checked:
	default:
		close(s.checked)
	}
	return result, err
}

func TestRecorderRepairsAJumpEvidentAtFirstFrame(t *testing.T) {
	ctx := t.Context()
	store := &firstScan{Store: postgres.NewMarketStore(testpostgres.New(t)), checked: make(chan struct{})}
	i := market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", State: "live", Listed: true, Feeds: []string{market.Trades}}
	s := &scripted{item: i}
	a := archive.New(store, s)
	if _, err := a.Discover(ctx, i.Scope); err != nil {
		t.Fatal(err)
	}
	w := market.Window{Series: market.Series{Key: i.Key, Feed: market.Trades}, Span: market.Span{From: 100, To: 101}}
	point := func(id int64) market.Point {
		return market.Point{Time: 100, Sequence: id, Price: "1", Quantity: "1", Origin: "fixture"}
	}
	if _, err := store.Append(ctx, market.Batch{Series: w.Series, Points: []market.Point{point(10)}, Covered: []market.Span{w.Span}}); err != nil {
		t.Fatal(err)
	}
	s.stream = func(ctx context.Context, emit func(market.Point) error) error {
		select {
		case <-store.checked:
		case <-ctx.Done():
			return ctx.Err()
		}
		if err := emit(point(12)); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}
	s.history = func(_ context.Context, q market.Window, emit func(market.Batch) error) error {
		if q != w {
			return fmt.Errorf("wrong recovery window %+v", q)
		}
		return emit(market.Batch{Series: w.Series, Points: []market.Point{point(11)}, Covered: []market.Span{q.Span}})
	}
	run, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	final, err := a.Follow(run, i, w.Feed, func(r archive.Report) {
		if r.Written == 2 && len(r.Gaps) == 0 {
			stop()
		}
	}, nil)
	if !errors.Is(err, context.Canceled) || final.Repairs != 1 || final.Written != 2 || len(final.Gaps) != 0 {
		t.Fatal("recorder never noticed a merged jump", final, err)
	}
}

func TestLaunchCorrelationRetainsOnlyRecentCompletions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		jobs := archive.NewJobs(t.Context())
		defer jobs.Close()
		calls := 0
		immediate := func(context.Context, archive.Progress) (archive.Report, error) {
			calls++
			return archive.Report{}, nil
		}
		ongoing := uuid.NewString()
		active, err := jobs.Start("record", market.Window{}, ongoing, archive.Background(func(ctx context.Context, _ archive.Progress) (archive.Report, error) {
			<-ctx.Done()
			return archive.Report{}, ctx.Err()
		}))
		if err != nil {
			t.Fatal(err)
		}
		id := uuid.NewString()
		first, err := jobs.Start("history", market.Window{}, id, archive.Background(immediate))
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if _, err := jobs.Start("paper", market.Window{}, id, archive.Background(immediate)); err == nil {
			t.Fatal("reused the same launch for a different task")
		}
		if _, err := jobs.Start("history", market.Window{}, ongoing, archive.Background(immediate)); err == nil {
			t.Fatal("reused an active launch")
		}
		if calls != 1 {
			t.Fatal("duplicate worker was started")
		}
		for range 64 {
			if _, err := jobs.Start("history", market.Window{}, uuid.NewString(), archive.Background(immediate)); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		entries := jobs.List()
		if len(entries) != 65 || calls != 65 {
			t.Fatal(len(entries), calls)
		}
		if !slices.ContainsFunc(entries, func(j archive.Job) bool { return j.ID == active.ID && j.LaunchID == ongoing && j.Finished == 0 }) {
			t.Fatal("active task evicted")
		}
		if slices.ContainsFunc(entries, func(j archive.Job) bool { return j.ID == first.ID || j.LaunchID == id }) {
			t.Fatal("oldest completed task was not evicted")
		}
	})
}

func TestLateFramesContributeToReceiptsWithoutMovingTheLiveCursor(t *testing.T) {
	for _, mode := range []string{"record", "paper"} {
		t.Run(mode, func(t *testing.T) {
			store := postgres.NewMarketStore(testpostgres.New(t))
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			i := market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", State: "live", Listed: true, Feeds: []string{market.Trades}}
			src := &scripted{item: i}
			a := archive.New(store, src)
			if _, err := a.Discover(ctx, i.Scope); err != nil {
				t.Fatal(err)
			}
			src.stream = func(ctx context.Context, emit func(market.Point) error) error {
				for _, id := range []int64{3, 2, 2, 3, 4} {
					if err := emit(market.Point{Sequence: id, Time: id * 10, Price: "1", Quantity: "2"}); err != nil {
						return err
					}
				}
				<-ctx.Done()
				return ctx.Err()
			}
			log := &visitor{stop: cancel}
			var consumer archive.Visitor
			if mode == "paper" {
				consumer = log
			}
			var regressed bool
			r, err := a.Follow(ctx, i, market.Trades, func(r archive.Report) {
				if r.Latest == nil {
					return
				}
				if r.Latest.Sequence < 3 {
					regressed = true
				}
				if r.Latest.Sequence == 4 && consumer == nil {
					cancel()
				}
			}, consumer)
			if !errors.Is(err, context.Canceled) || regressed || r.Latest == nil || r.Latest.Sequence != 4 || r.Received != 5 || r.Written != 3 || r.Pages != 5 {
				t.Errorf("receipt mismatch: %+v regressed=%t err=%v", r, regressed, err)
			}
			w := market.Window{Series: market.Series{Key: i.Key, Feed: market.Trades}, Span: market.Span{From: 20, To: 41}}
			page, err := store.Read(t.Context(), w, market.Cursor{}, 10)
			if err != nil || len(page.Items) != 3 || page.Items[0].Sequence != 2 {
				t.Fatalf("durable frames: %+v %v", page, err)
			}
			last, err := store.LastCapture(t.Context(), w.Series)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "record" {
				if last == nil || last.Sequence != 4 {
					t.Fatalf("cursor=%+v", last)
				}
			} else if last != nil || !slices.Equal(log.log, []string{"tick:3", "tick:4"}) {
				t.Fatalf("paper observed late or repeated liquidity: %v, cursor=%+v", log.log, last)
			}
		})
	}
}

type delayedCapture struct {
	market.Store
	checked chan struct{}
}

func (s delayedCapture) LastCapture(ctx context.Context, _ market.Series) (*market.Point, error) {
	select {
	case <-s.checked:
		return nil, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (delayedCapture) Pending(context.Context, market.Series) ([]market.Span, error) {
	return []market.Span{}, nil
}

func TestRecorderPublishesAStateWhileRestoringTheCapture(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		store := delayedCapture{checked: make(chan struct{})}
		i := market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", Listed: true, State: "live", Feeds: []string{market.Trades}}
		s := &scripted{item: i}
		s.stream = func(ctx context.Context, _ func(market.Point) error) error { <-ctx.Done(); return ctx.Err() }
		var statuses []string
		_, err := archive.New(store, s).Follow(ctx, i, market.Trades, func(r archive.Report) {
			statuses = append(statuses, r.State)
			// A completed backlog read can race the durable cursor.
			if r.Gaps != nil {
				select {
				case <-store.checked:
				default:
					close(store.checked)
				}
			}
			if r.State == "listening" {
				cancel()
			}
		}, nil)
		if !errors.Is(err, context.Canceled) || len(statuses) < 2 || statuses[0] != "connecting" || slices.Contains(statuses, "") || statuses[len(statuses)-1] != "listening" {
			t.Fatalf("recorder phases with blocked cursor: %q, %v", statuses, err)
		}
	})
}

// A stream can discover a new, small break while an older repair is still
// fetching many pages. Resuming the old job is safe only once a page has
// committed time coverage, not just some of a timestamp's IDs.
func TestRecorderSharesHistoryWithNewAndRecoveredGaps(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("arrives-while-busy=%t", late), func(t *testing.T) {
			ctx := t.Context()
			store := postgres.NewMarketStore(testpostgres.New(t))
			scope := market.Scope{Venue: market.Binance, Segment: "SPOT"}
			item := market.Instrument{Scope: scope, Key: scope.Identity("X"), NativeID: "X", State: "TRADING", Listed: true, Feeds: []string{market.Aggregates}}
			src := &scripted{item: item}
			a := archive.New(store, src)
			if _, err := a.Discover(ctx, scope); err != nil {
				t.Fatal(err)
			}
			series := market.Series{Key: item.Key, Feed: market.Aggregates}
			point := func(id int64) market.Point {
				at := map[int64]int64{1: 100, 2: 100, 3: 110, 4: 130, 5: 150, 6: 200, 7: 210, 8: 220}[id]
				return market.Point{Time: at, Sequence: id, Origin: "fixture", Price: "100", Quantity: "1"}
			}
			oldGap := market.Span{From: 100, To: 151}
			newGap := market.Span{From: 200, To: 221}
			rest := market.Span{From: 120, To: 151}
			initial := market.Batch{Series: series, Capture: true, Points: []market.Point{point(1), point(5), point(6)}, Breaks: []market.SequenceBreak{{First: point(1), Last: point(5)}}}
			if !late {
				initial.Points = append(initial.Points, point(8))
				initial.Breaks = append(initial.Breaks, market.SequenceBreak{First: point(6), Last: point(8)})
			}
			if _, err := store.Append(ctx, initial); err != nil {
				t.Fatal(err)
			}
			run, stop := context.WithTimeout(ctx, 6*time.Second)
			defer stop()
			started, arrived := make(chan struct{}), make(chan struct{})
			src.stream = func(ctx context.Context, emit func(market.Point) error) error {
				if late {
					select {
					case <-started:
					case <-ctx.Done():
						return ctx.Err()
					}
					if err := emit(point(8)); err != nil {
						return err
					}
				}
				<-ctx.Done()
				return ctx.Err()
			}
			var calls []market.Span
			src.history = func(ctx context.Context, w market.Window, emit func(market.Batch) error) error {
				calls = append(calls, w.Span)
				switch w.Span {
				case oldGap:
					if len(calls) != 1 {
						stop()
						return errors.New("restarted before a resumable time boundary")
					}
					close(started)
					if late {
						select {
						case <-arrived:
						case <-ctx.Done():
							return ctx.Err()
						}
					}
					if err := emit(market.Batch{Series: series, Points: []market.Point{point(1), point(2)}}); err != nil {
						return err
					}
					if err := emit(market.Batch{Series: series, Points: []market.Point{point(3)}, Covered: []market.Span{{From: 100, To: 120}}}); err != nil {
						return err
					}
					// Taking another old page before the waiting repair would
					// leave the new interval blocked for the entire backlog.
					stop()
					return errors.New("another old page requested before serving the waiting gap")
				case newGap:
					return emit(market.Batch{Series: series, Points: []market.Point{point(7)}, Covered: []market.Span{newGap}})
				case rest:
					gaps, err := store.Pending(ctx, series)
					if err != nil || !slices.Equal(gaps, []market.Span{oldGap}) {
						t.Errorf("incorrect remaining barrier: %+v %v", gaps, err)
					}
					return emit(market.Batch{Series: series, Points: []market.Point{point(4)}, Covered: []market.Span{rest}})
				default:
					stop()
					return fmt.Errorf("unexpected repair %+v", w)
				}
			}
			notified := false
			wantWrites := int64(4)
			if late {
				wantWrites++
			}
			final, err := a.Follow(run, item, series.Feed, func(r archive.Report) {
				if late && !notified && r.Latest != nil && r.Latest.Sequence == 8 {
					notified = true
					close(arrived)
				}
				if r.Gaps != nil && len(r.Gaps) == 0 && r.Written == wantWrites {
					stop()
				}
			}, nil)
			if !errors.Is(err, context.Canceled) || !slices.Equal(calls, []market.Span{oldGap, newGap, rest}) || final.Written != wantWrites || final.Received != wantWrites+1 || final.Repairs != len(calls) || len(final.Gaps) != 0 || final.Gaps == nil || final.Message != "" {
				t.Fatalf("queued repairs: requests=%+v report=%+v err=%v", calls, final, err)
			}
			last, err := store.LastCapture(ctx, series)
			if err != nil || last == nil || last.Sequence != 8 || late && (final.Latest == nil || final.Latest.Sequence != 8) || !late && final.Latest != nil {
				t.Fatalf("history changed the live high water mark: %+v %+v %v", last, final.Latest, err)
			}
		})
	}
}

// A slow, successful page must not defer an independent failed span's
// scheduled retry until the entire earlier scan has finished.
type timedRepairs struct {
	market.Store
	first, second market.Span
	last          *market.Point
}

func (s *timedRepairs) LastCapture(context.Context, market.Series) (*market.Point, error) {
	return s.last, nil
}

func (s *timedRepairs) Append(_ context.Context, b market.Batch) (int64, error) {
	if !b.Capture && len(b.Covered) > 0 {
		scan := b.Covered[0]
		switch scan.From {
		case s.first.From:
			s.first.From = scan.To
		case s.second.From:
			s.second.From = scan.To
		}
	}
	return 0, nil
}

func (s *timedRepairs) Pending(context.Context, market.Series) ([]market.Span, error) {
	result := []market.Span{}
	for _, span := range []market.Span{s.first, s.second} {
		if !span.Empty() {
			result = append(result, span)
		}
	}
	return result, nil
}

func (s *timedRepairs) Downloads(_ context.Context, w market.Window) ([]market.Span, error) {
	spans, _ := s.Pending(context.Background(), w.Series)
	for _, gap := range spans {
		if gap.From < w.To && gap.To > w.From {
			return []market.Span{gap}, nil
		}
	}
	return nil, nil
}

func TestRecorderRechecksWhileAScanIsBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithTimeout(t.Context(), time.Minute)
		defer stop()
		store := &timedRepairs{first: market.Span{From: 100, To: 180}, second: market.Span{From: 200, To: 210}}
		i := market.Instrument{Scope: market.Scope{Venue: market.OKX, Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", State: "live", Listed: true, Feeds: []string{market.Trades}}
		src := &scripted{item: i}
		src.stream = func(ctx context.Context, _ func(market.Point) error) error { <-ctx.Done(); return ctx.Err() }
		var retries []int64
		src.history = func(_ context.Context, w market.Window, emit func(market.Batch) error) error {
			if w.From == 200 {
				retries = append(retries, store.first.From)
				if len(retries) == 1 {
					return errors.New("temporary public REST failure")
				}
				return emit(market.Batch{Series: w.Series, Covered: []market.Span{w.Span}})
			}
			for from := w.From; from < w.To; from += 10 {
				time.Sleep(3 * time.Second)
				if err := emit(market.Batch{Series: w.Series, Covered: []market.Span{{From: from, To: from + 10}}}); err != nil {
					return err
				}
			}
			return nil
		}
		out, err := archive.New(store, src).Follow(ctx, i, market.Trades, func(r archive.Report) {
			if r.Gaps != nil && len(r.Gaps) == 0 && r.Pages == 9 {
				stop()
			}
		}, nil)
		if !errors.Is(err, context.Canceled) || len(retries) != 2 || retries[0] >= retries[1] || retries[1] >= 180 || out.Pages != 9 || out.Message != "" {
			t.Fatalf("older scan progress when the second gap ran = %v, want a retry while it still has work; %+v %v", retries, out, err)
		}
	})
}

func TestRepeatedLateCopyDoesNotBypassTheRepairDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithTimeout(t.Context(), 4*time.Second)
		defer stop()
		store := &timedRepairs{first: market.Span{From: 100, To: 180}, last: &market.Point{Time: 300, Sequence: 30, Origin: "fixture", Price: "1", Quantity: "1"}}
		i := market.Instrument{Scope: market.Scope{Venue: market.OKX, Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", State: "live", Listed: true, Feeds: []string{market.Trades}}
		src := &scripted{item: i}
		ready := make(chan struct{})
		src.stream = func(ctx context.Context, emit func(market.Point) error) error {
			select {
			case <-ready:
			case <-ctx.Done():
				return ctx.Err()
			}
			time.Sleep(time.Millisecond)
			if err := emit(market.Point{Time: 290, Sequence: 29, Origin: "fixture", Price: "1", Quantity: "1"}); err != nil {
				return err
			}
			<-ctx.Done()
			return ctx.Err()
		}
		var calls []time.Time
		src.history = func(_ context.Context, w market.Window, emit func(market.Batch) error) error {
			calls = append(calls, time.Now())
			if len(calls) == 1 {
				close(ready)
				return errors.New("temporary failure")
			}
			return emit(market.Batch{Series: w.Series, Covered: []market.Span{w.Span}})
		}
		out, err := archive.New(store, src).Follow(ctx, i, market.Trades, func(r archive.Report) {
			if r.Repairs >= 2 && r.Gaps != nil && len(r.Gaps) == 0 {
				stop()
			}
		}, nil)
		if !errors.Is(err, context.Canceled) || len(calls) != 2 || calls[1].Sub(calls[0]) < time.Second || out.Received != 1 || out.Written != 0 {
			t.Fatalf("duplicate rescheduled a failed repair: %v %+v %v", calls, out, err)
		}
	})
}

func TestRecorderDelayStillReachesTheExistingCeiling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithTimeout(t.Context(), 5*time.Minute)
		defer stop()
		store := &timedRepairs{first: market.Span{From: 100, To: 180}}
		item := market.Instrument{Scope: market.Scope{Venue: market.OKX, Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", State: "live", Listed: true, Feeds: []string{market.Trades}}
		src := &scripted{item: item}
		src.stream = func(ctx context.Context, _ func(market.Point) error) error { <-ctx.Done(); return ctx.Err() }
		previous := time.Now()
		var waits []time.Duration
		src.history = func(_ context.Context, w market.Window, emit func(market.Batch) error) error {
			waits = append(waits, time.Since(previous))
			previous = time.Now()
			if len(waits) < 9 {
				return errors.New("temporary public REST failure")
			}
			return emit(market.Batch{Series: w.Series, Covered: []market.Span{w.Span}})
		}
		out, err := archive.New(store, src).Follow(ctx, item, market.Trades, func(r archive.Report) {
			if r.Gaps != nil && len(r.Gaps) == 0 && r.Pages == 1 {
				stop()
			}
		}, nil)
		if !errors.Is(err, context.Canceled) || len(waits) != 9 || waits[6] != 32*time.Second || waits[7] != 64*time.Second || waits[8] != 2*time.Minute || out.Message != "" {
			t.Fatalf("unexpected recovery times: %v %+v %v", waits, out, err)
		}
	})
}

// The full sequence barrier remains visible even if only a narrower
// interval between adjacent IDs needs another HTTP read.
type narrowRepair struct{ *timedRepairs }

func (s narrowRepair) Downloads(ctx context.Context, w market.Window) ([]market.Span, error) {
	if w.From == 100 {
		return []market.Span{{From: 110, To: 131}}, nil
	}
	return s.timedRepairs.Downloads(ctx, w)
}

func TestRecorderCompletedNarrowScanRespectsBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		store := narrowRepair{&timedRepairs{first: market.Span{From: 100, To: 161}, second: market.Span{From: 200, To: 210}}}
		item := market.Instrument{Scope: market.Scope{Venue: market.OKX, Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", State: "live", Listed: true, Feeds: []string{market.Trades}}
		src := &scripted{item: item}
		src.stream = func(ctx context.Context, _ func(market.Point) error) error { <-ctx.Done(); return ctx.Err() }
		var reads []time.Time
		src.history = func(_ context.Context, w market.Window, emit func(market.Batch) error) error {
			if w.From == 110 {
				reads = append(reads, time.Now())
				if len(reads) == 2 {
					store.first.From = store.first.To
				}
			}
			return emit(market.Batch{Series: w.Series, Covered: []market.Span{w.Span}})
		}
		out, err := archive.New(store, src).Follow(ctx, item, market.Trades, func(r archive.Report) {
			if r.Gaps != nil && len(r.Gaps) == 0 && r.Pages == 3 {
				stop()
			}
		}, nil)
		if !errors.Is(err, context.Canceled) || len(reads) != 2 || reads[1].Sub(reads[0]) < time.Second || out.Repairs != 3 {
			t.Fatalf("completed narrow scan was treated as an interrupted page: %v %+v %v", reads, out, err)
		}
	})
}
