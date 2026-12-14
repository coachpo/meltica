package archive

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/coachpo/meltica/internal/domain/market"
)

// Stream repair can take longer than the heartbeat interval. Keep the
// reader alive while it runs, but never drop a frame to keep trading.
func (a *Archive) session(ctx context.Context, i market.Instrument, feed string, connected func(), pulse func(context.Context) error, accept func(context.Context, market.Point) error) error {
	session, cancel := context.WithCancelCause(ctx)
	queue := make(chan market.Point, 4096)
	ready := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := a.Source.Stream(session, i, feed, func() { close(ready) }, func(point market.Point) error {
			select {
			case queue <- point:
				return nil
			case <-session.Done():
				return context.Cause(session)
			default:
				return errors.New("live buffer full; reconnect and verify interval")
			}
		})
		if err == nil {
			err = errors.New("public stream ended")
		}
		cancel(err)
	}()
	defer func() { cancel(context.Canceled); <-done }()
	var clock <-chan time.Time
	if pulse != nil {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		clock = tick.C
	}
	// Serialize the notification with trade handling. A trade can be
	// ready in the same select; never regress from streaming to listening.
	pending := ready
	announce := func() {
		if pending != nil {
			pending = nil
			connected()
		}
	}
	for {
		select {
		case <-pending:
			if session.Err() != nil {
				return fmt.Errorf("feed ended: %w", context.Cause(session))
			}
			announce()
		case <-session.Done():
			return fmt.Errorf("feed ended: %w", context.Cause(session))
		case <-clock:
			if session.Err() == nil {
				if err := pulse(session); err != nil {
					return err
				}
			}
		case point := <-queue:
			if session.Err() != nil {
				return fmt.Errorf("feed disconnected: %w", context.Cause(session))
			}
			announce()
			if err := accept(session, point); err != nil {
				return err
			}
		}
	}
}

// Repair is complete only when the time coverage and the distinct stored
// sequence IDs agree, never from a transport's advertised row count.
func (a *Archive) repair(ctx context.Context, i market.Instrument, w market.Window, r *Report, progress Progress) error {
	r.Repairs++
	r.State, r.Gaps = "repairing", nil
	report(progress, *r)
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return fmt.Errorf("repair canceled: %w", ctx.Err())
			case <-time.After(time.Duration(attempt) * 500 * time.Millisecond):
			}
		}
		if err := a.fill(ctx, i, w, r, progress); err != nil {
			return err
		}
		if len(r.Gaps) == 0 {
			return nil
		}
	}
	return nil
}

var errRotateRepair = errors.New("yield after a durable history page")

const recorderCheck = 30 * time.Second

func pendingSpan(gaps []market.Span, target market.Span) bool {
	return slices.ContainsFunc(gaps, func(span market.Span) bool {
		return span.From < target.To && span.To > target.From
	})
}

// One worker shares the venue budget. A round gives each independent
// gap in a fixed snapshot a turn, so a busy stream cannot starve old work.
// After one proven time page, an interrupted request can be planned again
// from durable coverage. ID-only pages must keep their transport cursor.
func (a *Archive) backfill(ctx context.Context, i market.Instrument, series market.Series, wake <-chan struct{}, progress Progress) {
	var total Report
	var retry <-chan time.Time
	var after int64
	delay := time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-retry:
		}
		gaps, err := a.Store.Pending(ctx, series)
		total.Message, total.Gaps = "", gaps
		checkAt := time.Now().Add(recorderCheck)
		retrying := false
		rescan := func() bool { return len(wake) != 0 || !time.Now().Before(checkAt) }
		if err == nil && len(gaps) > 0 {
			start := sort.Search(len(gaps), func(n int) bool { return gaps[n].From >= after })
			after = 0
			// Reports share the immutable Pending result. Only the private
			// queue rotates, and a deferred turn is not appended a second time.
			queue := append(slices.Clone(gaps[start:]), gaps[:start]...)
			for n := 0; n < len(queue) && ctx.Err() == nil; n++ {
				if n >= len(gaps) && rescan() {
					break
				}
				gap := queue[n]
				if !pendingSpan(total.Gaps, gap) {
					continue
				}
				total.Repairs++
				progress(total)
				peers := n < len(gaps) && n+1 < len(queue)
				downloadErr := a.download(ctx, i, market.Window{Series: series, Span: gap}, func(scan market.Span, b market.Batch, count int64) error {
					total.observe(b.Points, count)
					progress(total)
					// A fully scanned hole can still be missing an ID. Compare
					// with the HTTP interval, not the larger replay barrier.
					if len(b.Covered) > 0 && (peers || rescan()) && !slices.Contains(b.Covered, scan) {
						return errRotateRepair
					}
					return nil
				})
				if ctx.Err() != nil {
					return
				}
				// Download cursors can be narrower than the replay barrier.
				// Only the durable ledger can retire a queued interval.
				total.Gaps, err = a.Store.Pending(ctx, series)
				if err != nil {
					break
				}
				switch {
				case errors.Is(downloadErr, errRotateRepair):
					if n < len(gaps) && pendingSpan(total.Gaps, gap) {
						queue = append(queue, gap)
					}
				case downloadErr != nil || pendingSpan(total.Gaps, gap):
					if downloadErr != nil {
						total.Message = downloadErr.Error()
					}
					// The retry must not wait behind the rest of a long scan.
					if !retrying {
						checkAt = time.Now().Add(delay)
						retrying = true
					}
				}
			}
			if rescan() {
				after = gaps[len(gaps)-1].To
			}
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			total.Message = err.Error()
			total.Gaps = nil
		}
		progress(total)
		switch {
		case len(wake) > 0:
			// The buffered notification will start the next round.
			retry = nil
		case err != nil:
			retry = time.After(delay)
			delay = min(2*time.Minute, delay*2)
		case len(total.Gaps) > 0:
			retry = time.After(time.Until(checkAt))
			if retrying {
				delay = min(2*time.Minute, delay*2)
			} else {
				delay = time.Second
			}
		default:
			// A historical request can reveal a gap during a quiet stream.
			retry = time.After(recorderCheck)
			delay = time.Second
		}
	}
}

// Capture commits new live frames independently of slower REST repairs.
// A subsequent process can resume pending work from the same ledger.
func (a *Archive) record(ctx context.Context, i market.Instrument, feed string, progress Progress) (Report, error) {
	series := market.Series{Key: i.Key, Feed: feed}
	repairCtx, cancel := context.WithCancel(ctx)
	wake := make(chan struct{}, 1)
	notify := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	var mu sync.Mutex
	var live, backfill Report
	// Pending can return before LastCapture. Its report must already have
	// a transport phase even if restoring the durable cursor is blocked.
	live.State = "connecting"
	report(progress, live)
	merge := func() Report {
		result := live
		result.Repairs = backfill.Repairs
		result.Received += backfill.Received
		result.Written += backfill.Written
		result.Pages += backfill.Pages
		result.Gaps = backfill.Gaps
		if result.Message == "" {
			result.Message = backfill.Message
		}
		return result
	}
	update := func(dest *Report, value Report) {
		mu.Lock()
		defer mu.Unlock()
		*dest = value
		report(progress, merge())
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.backfill(repairCtx, i, series, wake, func(r Report) { update(&backfill, r) })
	}()
	notify()
	completed, err := a.follow(ctx, i, feed, func(r Report) { update(&live, r) }, nil, notify)
	cancel()
	<-done
	live = completed
	// A stop can race the last committed frame or interrupt REST before
	// the worker publishes its next snapshot. Re-read the durable work.
	final, release := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer release()
	if pending, checkErr := a.Store.Pending(final, series); checkErr == nil {
		backfill.Gaps = pending
	} else {
		backfill.Message = checkErr.Error()
		backfill.Gaps = nil
	}
	return merge(), err
}

// Follow reconnects the public stream. A visitor sees a gap before any
// post-disconnect tick, never historical backfill as fresh liquidity.
func (a *Archive) Follow(ctx context.Context, i market.Instrument, feed string, progress Progress, consumer Visitor) (Report, error) {
	var r Report
	r.State = "connecting"
	r.Gaps = []market.Span{}
	if !i.Live(time.Now().UnixMilli()) || !i.Supports(feed) || (feed != market.Trades && feed != market.Aggregates) {
		return r, fmt.Errorf("choose a live trade feed")
	}
	if i.Expires > 0 {
		life, cancel := context.WithDeadline(ctx, time.UnixMilli(i.Expires))
		defer cancel()
		ctx = life
	}
	if consumer == nil {
		return a.record(ctx, i, feed, progress)
	}
	return a.follow(ctx, i, feed, progress, consumer, nil)
}

func (a *Archive) follow(ctx context.Context, i market.Instrument, feed string, progress Progress, consumer Visitor, wake func()) (Report, error) {
	var r Report
	r.State = "connecting"
	r.Gaps = []market.Span{}
	series := market.Series{Key: i.Key, Feed: feed}
	var previous *market.Point
	// The highest committed live frame and an unverified jump survive
	// reconnection. Neither a late trade nor a stale receipt clears it.
	var pending *market.Window
	if consumer == nil {
		var err error
		previous, err = a.Store.LastCapture(ctx, series)
		if err != nil {
			return r, fmt.Errorf("resume stream: %w", err)
		}
	}
	// The first received millisecond can begin partway through a group of
	// simultaneous trades. Only a historical check can close that boundary.
	var firstMS int64
	if previous != nil {
		firstMS = previous.Time
	}
	delay := time.Second
	for ctx.Err() == nil {
		var fatal error
		report(progress, r)
		var pulse func(context.Context) error
		if sink, ok := consumer.(interface{ Pulse(context.Context) error }); ok {
			pulse = func(session context.Context) error {
				err := sink.Pulse(session)
				if err == nil {
					return nil
				}
				if session.Err() == nil {
					fatal = err
				}
				return fmt.Errorf("feed clock: %w", err)
			}
		}
		connected := func() {
			r.State, r.Message = "listening", ""
			report(progress, r)
		}
		err := a.session(ctx, i, feed, connected, pulse, func(session context.Context, p market.Point) error {
			if !i.TradableAt(p.Time) {
				fatal = errors.New("trade outside listing lifetime")
				return fatal
			}
			if previous != nil && p.Sequence <= previous.Sequence {
				if previous.Sequence == p.Sequence && !previous.Equal(p) {
					return market.ErrConflict
				}
				// Check an older frame against the archive but never redeliver it.
				if p.Sequence < previous.Sequence {
					count, err := a.Store.Append(session, market.Batch{Series: series, Points: []market.Point{p}, Covered: nil, Capture: false, Breaks: nil})
					if err != nil {
						return fmt.Errorf("verify late trade: %w", err)
					}
					r.Written += count
					if consumer == nil && count > 0 {
						wake()
					}
				}
				// Count validated frames, including duplicates. Neither late
				// nor repeated observations advance the live watermark.
				r.Received++
				r.Pages++
				report(progress, r)
				return nil
			}
			if previous != nil && p.Time < previous.Time {
				return fmt.Errorf("stream clock regressed")
			}
			var batch market.Batch
			batch.Series, batch.Points, batch.Capture = series, []market.Point{p}, consumer == nil
			if previous == nil {
				firstMS = p.Time
			} else {
				from := max(previous.Time, firstMS+1)
				if p.Sequence != previous.Sequence+1 {
					if consumer != nil {
						r.Gaps = nil
						if err := consumer.Gap(market.Span{From: previous.Time, To: p.Time + 1}); err != nil {
							fatal = err
							return fatal
						}
					}
					batch.Breaks = []market.SequenceBreak{{First: *previous, Last: p}}
					from = p.Time
					firstMS = p.Time
				}
				if from < p.Time {
					batch.Covered = []market.Span{{From: from, To: p.Time}}
				}
			}
			jumped := len(batch.Breaks) > 0
			count, err := a.Store.Append(session, batch)
			if err != nil {
				if jumped && consumer != nil && ctx.Err() == nil {
					// The endpoints must exist together with the durable break
					// before a later time scan can prove continuity.
					fatal = errors.New("could not confirm the paper stream gap in local storage")
					return fatal
				}
				return fmt.Errorf("store live observation: %w", err)
			}
			if jumped && consumer != nil {
				if pending == nil {
					pending = &market.Window{Series: series, Span: market.Span{From: previous.Time, To: p.Time + 1}}
				} else {
					pending.To = p.Time + 1
				}
			}
			previous = &p
			firstLive := r.Latest == nil
			r.observe(batch.Points, count)
			if consumer == nil && (jumped || firstLive) {
				wake()
			}
			if pending != nil {
				if err := a.repair(session, i, *pending, &r, progress); err != nil {
					if session.Err() != nil {
						return fmt.Errorf("repair interrupted: %w", context.Cause(session))
					}
					fatal = fmt.Errorf("cannot resume paper market: %w", err)
					return fatal
				}
				if r.Gaps == nil || len(r.Gaps) != 0 {
					fatal = errors.New("stream gap could not be verified")
					return fatal
				}
				pending = nil
			}
			r.State, r.Message = "streaming", ""
			report(progress, r)
			delay = time.Second
			if consumer != nil {
				if session.Err() != nil {
					return fmt.Errorf("stale session: %w", session.Err())
				}
				if err := consumer.Observe(session, p); err != nil {
					if session.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
						return fmt.Errorf("observation interrupted: %w", context.Cause(session))
					}
					fatal = err
					return fatal
				}
			}
			return nil
		})
		if fatal != nil {
			return r, fatal
		}
		if ctx.Err() != nil {
			break
		}
		if errors.Is(err, market.ErrConflict) || errors.Is(err, market.ErrSequence) {
			return r, fmt.Errorf("live feed consistency: %w", err)
		}
		if consumer != nil && previous != nil {
			if err := consumer.Gap(market.Span{From: previous.Time, To: max(previous.Time+1, time.Now().UnixMilli())}); err != nil {
				return r, fmt.Errorf("suspend stream: %w", err)
			}
		}
		r.State = "reconnecting"
		r.Reconnects++
		if err != nil {
			r.Message = err.Error()
		}
		report(progress, r)
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
		delay = min(30*time.Second, 2*delay)
	}
	if i.Expires > 0 && time.Now().UnixMilli() >= i.Expires {
		r.State = "expired"
		return r, nil
	}
	return r, fmt.Errorf("stream stopped: %w", ctx.Err())
}
