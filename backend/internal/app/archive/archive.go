// Package archive owns resume, integrity and replay of public market feeds.
package archive

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/coachpo/meltica/internal/domain/market"
)

// Source cannot sign orders, transfer funds or access a private account.
type Source interface {
	FundingSchedule(context.Context, market.Instrument) (market.FundingSchedule, error)
	Quote(context.Context, market.Instrument) (market.Quote, error)
	Families(context.Context, market.Scope) ([]string, error)
	Discover(context.Context, market.Scope) ([]market.Instrument, error)
	History(context.Context, market.Instrument, market.Window, func(market.Batch) error) error
	// Stream reports when the channel opens, at most once per connection.
	// Only the second callback supplies trade observations.
	Stream(context.Context, market.Instrument, string, func(), func(market.Point) error) error
}

// Archive connects public transport to one local history store.
type Archive struct {
	catalog sync.Mutex
	Store   market.Store
	Source  Source
}

// New binds one shared public client to its local store.
func New(store market.Store, source Source) *Archive {
	a := new(Archive)
	a.Store, a.Source = store, source
	return a
}

// Discover commits only a complete successful catalog response.
func (a *Archive) Discover(ctx context.Context, scope market.Scope) (int, error) {
	// A slow older response must not relist a retired instrument.
	a.catalog.Lock()
	defer a.catalog.Unlock()
	at := time.Now().UnixMilli()
	items, err := a.Source.Discover(ctx, scope)
	if err != nil {
		return 0, fmt.Errorf("read public catalog: %w", err)
	}
	if err := a.Store.SaveCatalog(ctx, scope, items, at); err != nil {
		return 0, fmt.Errorf("store public catalog: %w", err)
	}
	return len(items), nil
}

// Report is cumulative for a single operation. A nil Gaps means coverage
// has not been verified. History checks the full window, recorders report
// the most recent snapshot of outstanding repairs.
type Report struct {
	State      string        `json:"state"`
	Received   int64         `json:"received"`
	Written    int64         `json:"written"`
	Pages      int           `json:"pages"`
	Reconnects int           `json:"reconnects"`
	Repairs    int           `json:"repairs"`
	Gaps       []market.Span `json:"gaps"`
	Latest     *market.Point `json:"latest,omitempty"`
	Message    string        `json:"message,omitempty"`
}

func (r *Report) observe(points []market.Point, count int64) {
	r.Received += int64(len(points))
	r.Written += count
	r.Pages++
	winner := r.Latest
	for i := range points {
		p := &points[i]
		if winner == nil || p.Time > winner.Time || p.Time == winner.Time && p.Sequence > winner.Sequence {
			winner = p
		}
	}
	if winner != r.Latest {
		// One immutable copy per update, independent of the page's backing array.
		last := *winner
		r.Latest = &last
	}
}

// Progress receives immutable snapshots of phase and durable data changes.
type Progress func(Report)

func report(progress Progress, r Report) {
	if progress != nil {
		progress(r)
	}
}

// Fill downloads only intervals that have not yet been committed. For
// candles, retry isolated missing rows once; never invent a flat candle.
func (a *Archive) Fill(ctx context.Context, w market.Window, progress Progress) (Report, error) {
	var r Report
	r.State = "downloading"
	if err := w.Validate(); err != nil {
		return r, fmt.Errorf("invalid history window: %w", err)
	}
	i, err := a.Store.Instrument(ctx, w.Key)
	if err != nil {
		return r, fmt.Errorf("archive market: %w", err)
	}
	if !i.Supports(w.Feed) {
		return r, fmt.Errorf("instrument does not support feed %s", w.Feed)
	}
	if w.Feed == market.Delivery && !w.Contains(i.Expires) {
		return r, errors.New("include the contract expiry in the delivery window")
	}
	if err := a.fill(ctx, i, w, &r, progress); err != nil {
		return r, err
	}
	if len(r.Gaps) > 0 && (w.Feed == market.Bars || w.Feed == market.Marks) && r.Written > 0 {
		r.Repairs++
		if err := a.fill(ctx, i, w, &r, progress); err != nil {
			return r, err
		}
	}
	r.State = "complete"
	if len(r.Gaps) > 0 {
		r.State = "partial"
	}
	report(progress, r)
	return r, nil
}

func (a *Archive) fill(ctx context.Context, i market.Instrument, w market.Window, r *Report, progress Progress) error {
	// A download plan can be narrower or wider than the replay barrier.
	// Don't expose it as a coverage snapshot while pages are committing.
	r.Gaps = nil
	downloadErr := a.download(ctx, i, w, func(_ market.Span, batch market.Batch, count int64) error {
		r.observe(batch.Points, count)
		report(progress, *r)
		return nil
	})
	gaps, checkErr := a.Store.Missing(ctx, w)
	if checkErr != nil && ctx.Err() != nil {
		// A stop must not resume network activity. Only the local, durable
		// ledger can tell us which pages committed before cancellation.
		final, release := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer release()
		gaps, checkErr = a.Store.Missing(final, w)
	}
	if checkErr == nil {
		r.Gaps = gaps
	}
	if downloadErr != nil {
		return downloadErr
	}
	if ctx.Err() != nil {
		return fmt.Errorf("download stopped: %w", ctx.Err())
	}
	if checkErr != nil {
		return fmt.Errorf("verify coverage: %w", checkErr)
	}
	return nil
}

// The page callback runs only after observations, sequence breaks and
// coverage have committed together. A recorder may yield at that point.
type committedPage func(scan market.Span, batch market.Batch, written int64) error

func (a *Archive) download(ctx context.Context, i market.Instrument, w market.Window, committed committedPage) error {
	gaps, err := a.Store.Downloads(ctx, w)
	if err != nil {
		return fmt.Errorf("lookup gaps: %w", err)
	}
	for _, gap := range gaps {
		if w.Feed == market.Delivery && !gap.Contains(i.Expires) {
			if _, err := a.Store.Append(ctx, market.Batch{Series: w.Series, Capture: false, Breaks: nil, Points: nil, Covered: []market.Span{gap}}); err != nil {
				return fmt.Errorf("record outside expiry: %w", err)
			}
			continue
		}
		var edges pageEdges
		err := a.Source.History(ctx, i, market.Window{Series: w.Series, Span: gap}, func(batch market.Batch) error {
			if batch.Series != w.Series || batch.Capture {
				return fmt.Errorf("history feed changed during read")
			}
			for _, p := range batch.Points {
				if !gap.Contains(p.Time) {
					return fmt.Errorf("observation outside requested time range")
				}
			}
			if w.Feed == market.Trades || w.Feed == market.Aggregates {
				batch.Breaks = edges.observe(batch.Points)
			}
			count, err := a.Store.Append(ctx, batch)
			if err != nil {
				return fmt.Errorf("commit archive page: %w", err)
			}
			return committed(gap, batch, count)
		})
		if err != nil {
			return fmt.Errorf("download %s: %w", w.Feed, err)
		}
	}
	return nil
}

// REST pages can arrive newest-first or oldest-first. Compare both their
// inner sequence and the facing edges of consecutive pages. Repeated IDs
// are verified by the store and never count as additional coverage.
type pageEdges struct{ first, last market.Point }

// Both public page directions can be traversed without copying all
// observation fields. Only unordered input needs a sorted private copy.
func (edges *pageEdges) observe(points []market.Point) []market.SequenceBreak {
	if len(points) == 0 {
		return nil
	}
	first, last, step := 0, len(points)-1, 1
	if points[first].Sequence > points[last].Sequence {
		first, last, step = last, first, -1
	}
	for i := first; i != last; i += step {
		if points[i].Sequence > points[i+step].Sequence {
			points = slices.Clone(points)
			slices.SortFunc(points, func(a, b market.Point) int { return cmp.Compare(a.Sequence, b.Sequence) })
			first, last, step = 0, len(points)-1, 1
			break
		}
	}
	var breaks []market.SequenceBreak
	check := func(a, b *market.Point) {
		if b.Sequence-a.Sequence > 1 {
			breaks = append(breaks, market.SequenceBreak{First: *a, Last: *b})
		}
	}
	if edges.first.Time > 0 {
		check(&edges.last, &points[first])
		check(&points[last], &edges.first)
	}
	for i := first; i != last; i += step {
		check(&points[i], &points[i+step])
	}
	edges.first, edges.last = points[first], points[last]
	return breaks
}

// Visitor receives either an uncovered interval or a point, never a
// fabricated price for a missing period.
type Visitor interface {
	Gap(market.Span) error
	Observe(context.Context, market.Point) error
}

// Replay visits a bounded, chronologically sorted snapshot. No network or
// live dispatcher participates. A point inside an unproved span is excluded.
func Replay(ctx context.Context, page market.Slice, v Visitor) error {
	if page.Next != nil {
		return errors.New("incomplete page: narrow the replay range")
	}
	points, gaps := page.Items, page.Gaps
	var blockedUntil int64
	for {
		// Check between callbacks and before reporting success, even for
		// an empty window or a final gap with no following observation.
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("replay canceled: %w", err)
		}
		if len(gaps) > 0 && (len(points) == 0 || gaps[0].From <= points[0].Time) {
			if err := v.Gap(gaps[0]); err != nil {
				return fmt.Errorf("report gap: %w", err)
			}
			blockedUntil = gaps[0].To
			gaps = gaps[1:]
			continue
		}
		if len(points) == 0 {
			return nil
		}
		point := points[0]
		points = points[1:]
		if point.Time < blockedUntil {
			continue
		}
		if err := v.Observe(ctx, point); err != nil {
			return fmt.Errorf("consume event: %w", err)
		}
	}
}
