package lab

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/simulation"
)

// forward is the only consumer of live observations in this package.
// It can see the public archive and this run's book, never the trading bus.
type forward struct {
	run *run
}

var errFinished = errors.New("paper session ended")

func (r *run) paper(ctx context.Context, notify archive.Progress) (archive.Report, error) {
	var empty archive.Report
	item := r.meta.Instrument
	sink := &forward{run: r}
	if item.Category == "perpetual" {
		started := r.meta.Header.Started
		schedule, err := sink.scheduleAfter(ctx, started)
		if err != nil {
			return empty, err
		}
		next := schedule.Next
		if schedule.Previous > started {
			next = schedule.Previous
		}
		r.refs.due = next
	}
	// The phase and execution state belong to the same snapshot. A
	// subscription receipt alone must never expose an active book.
	progress := func(update archive.Report) {
		r.mu.Lock()
		r.meta.Header.FeedState = update.State
		r.mu.Unlock()
		if notify != nil {
			notify(update)
		}
	}
	result, err := r.data.Follow(ctx, item, r.meta.Header.Feed, progress, sink)
	r.mu.Lock()
	r.meta.Header.FeedState = ""
	r.mu.Unlock()
	if errors.Is(err, errFinished) {
		if r.engine.Halted() == "" {
			r.mu.Lock()
			r.meta.Message = "paper observation limit reached"
			r.mu.Unlock()
		}
		return result, nil
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		return result, fmt.Errorf("paper capture: %w", err)
	}
	expired := result.State == "expired" && item.Supports(market.Delivery)
	until := r.now().UnixMilli()
	if expired {
		until = item.Expires - 1
	}
	// The socket has stopped. No further strategy work or fills are allowed.
	// Close out any still-unreported funding and marks even in a quiet tail.
	if r.meta.Header.Observations > 0 && r.engine.Halted() == "" {
		tail, release := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		tailErr := sink.finalizeQuiet(tail, until)
		release()
		if tailErr != nil {
			r.mu.Lock()
			r.meta.Message = fmt.Sprintf("final valuation incomplete: %v", tailErr)
			r.suspend(market.Span{From: r.meta.Header.Last, To: until + 1})
			r.mu.Unlock()
			return result, nil
		}
		if r.engine.Halted() != "" {
			return result, nil
		}
	}
	if expired {
		// Expiry ends trading even if the official index is still pending.
		r.mu.Lock()
		r.paperEnd, r.live = item.Expires, nil
		r.engine.CancelAll(item.Expires, "contract_expired")
		r.meta.Header.State = "settling"
		seen := r.meta.Header.Observations
		r.mu.Unlock()
		if seen == 0 {
			return result, fmt.Errorf("no observations in this interval")
		}
		result.State = "settling"
		if notify != nil {
			notify(result)
		}
		points, fetchErr := sink.references(ctx, market.Delivery, item.Expires, item.Expires+1)
		if fetchErr != nil {
			return result, fmt.Errorf("expired; final settlement unavailable: %w", fetchErr)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if err := r.settle(points[0]); err != nil {
			return result, err
		}
	}
	if err != nil {
		return result, fmt.Errorf("paper capture: %w", err)
	}
	return result, nil
}

func (s *forward) finalizeQuiet(ctx context.Context, until int64) error {
	r := s.run
	r.mu.Lock()
	r.live, r.paperEnd = nil, until+1
	r.mu.Unlock()
	if err := s.refreshMark(ctx, until); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.advanceQuiet(ctx, until); err != nil {
		return err
	}
	return r.applyReferences(ctx, until, false)
}

// A connected but quiet interval can acknowledge, expire or cancel
// simulated orders without supplying liquidity. Freeze that interval
// before closing the book so a delayed trade cannot rewrite those timers.
func (r *run) advanceQuiet(ctx context.Context, until int64) error {
	h := r.meta.Header
	if !r.engine.Active() || h.Last == 0 {
		return nil
	}
	through := until
	stale := until-h.Last > r.meta.Request.Parameters.MaxAge
	if stale {
		through = h.Last + r.meta.Request.Parameters.MaxAge
	}
	if expiry := r.meta.Instrument.Expires; expiry > 0 {
		through = min(through, expiry-1)
	}
	if err := r.applyReferences(ctx, through, false); err != nil {
		return err
	}
	if err := r.advance(ctx, through); err != nil {
		return err
	}
	if stale && r.engine.Halted() == "" {
		r.quietThrough = through
		r.suspend(market.Span{From: h.Last, To: through + 1})
	}
	return nil
}

// Pulse is serialized with Observe. Once the quote expires, finalize
// outstanding timers through its validity boundary. Future marks beyond
// that boundary advance only past the oldest still-eligible trade.
func (s *forward) Pulse(ctx context.Context) error {
	r := s.run
	r.mu.Lock()
	now := r.now().UnixMilli()
	age, last := r.meta.Request.Parameters.MaxAge, r.meta.Header.Last
	if last == 0 || now-last <= age {
		r.mu.Unlock()
		return nil
	}
	through := now - age - 1
	if r.engine.Active() {
		through = max(through, last+age)
	}
	if expiry := r.meta.Instrument.Expires; expiry > 0 {
		through = min(through, expiry-1)
	}
	r.mu.Unlock()
	if err := s.refreshMark(ctx, through); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("paper connection closed: %w", err)
	}
	if err := r.advanceQuiet(ctx, now); err != nil {
		return err
	}
	r.meta.Header.State = "suspended"
	if err := r.applyReferences(ctx, through, false); err != nil {
		return err
	}
	if r.engine.Halted() != "" {
		return errFinished
	}
	return nil
}

// The last candle, settled rate and delivery index can be published after
// their boundary. Wait only for primary data; a missing reference cannot be
// replaced with a trade, an estimate or a future candle.
func (s *forward) references(ctx context.Context, feed string, start, end int64) ([]market.Point, error) {
	item := s.run.meta.Instrument
	w := interval(item.Key, feed, start, end)
	const maximumBackoff = 4 * time.Second
	// Final assessments can trail the boundary by more than a minute.
	// Waiting cannot extend a quote: Observe rechecks age and session.
	retries := 8
	if feed == market.Delivery || feed == market.Funding {
		const maximumWait = 2 * time.Minute
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, maximumWait)
		defer cancel()
		retries += int(maximumWait / maximumBackoff)
	}
	for attempt := 0; attempt < retries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, fmt.Errorf("read %s: %w", feed, ctx.Err())
			case <-time.After(min(time.Duration(1<<min(attempt, 5))*125*time.Millisecond, maximumBackoff)):
			}
		}
		var found []market.Point
		err := s.run.data.Source.History(ctx, item, w, func(batch market.Batch) error {
			if batch.Series != w.Series {
				return errors.New("reference market mismatch")
			}
			for _, p := range batch.Points {
				if !w.Contains(p.Time) {
					return errors.New("reference outside interval")
				}
				found = append(found, p)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", feed, err)
		}
		slices.SortFunc(found, func(a, b market.Point) int { return cmp.Compare(a.Time, b.Time) })
		if !referencesAvailable(found, w) {
			continue
		}
		if _, err := s.run.data.Store.Append(ctx, market.Batch{Series: w.Series, Breaks: nil, Points: found, Covered: []market.Span{w.Span}, Capture: false}); err != nil {
			return nil, fmt.Errorf("archive reference: %w", err)
		}
		return found, nil
	}
	return nil, fmt.Errorf("unconfirmed %s at %d; simulation suspended", feed, start)
}

func referencesAvailable(points []market.Point, w market.Window) bool {
	if len(points) == 0 || points[0].Time != w.From {
		return false
	}
	switch w.Feed {
	case market.Marks:
		if int64(len(points)) != (w.To-w.From)/market.Minute {
			return false
		}
		for k, p := range points {
			if p.Time != w.From+int64(k)*market.Minute {
				return false
			}
		}
	case market.Delivery:
		return len(points) == 1
	case market.Funding:
		// Funding windows run from the old due time through the newly
		// observed last settlement, inclusive. Confirm both endpoints.
		if points[len(points)-1].Time != w.To-1 {
			return false
		}
		for n := 1; n < len(points); n++ {
			if !w.AdjacentFunding(points[n-1].Time, points[n].Time) {
				return false
			}
		}
	}
	return true
}

// A schedule can still show the just-ended period for a few seconds.
// Do not use the forecast or keep matching while the assessment is pending.
func (s *forward) scheduleAfter(ctx context.Context, at int64) (market.FundingSchedule, error) {
	wait, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	for {
		schedule, err := s.run.data.Source.FundingSchedule(wait, s.run.meta.Instrument)
		if err != nil {
			return market.FundingSchedule{}, fmt.Errorf("read funding schedule: %w", err)
		}
		series := market.Series{Key: s.run.meta.Instrument.Key, Feed: market.Funding}
		if !series.AdjacentFunding(schedule.Previous, schedule.Next) {
			return market.FundingSchedule{}, errors.New("funding boundaries unavailable")
		}
		if schedule.Next > at {
			return schedule, nil
		}
		select {
		case <-wait.Done():
			return market.FundingSchedule{}, fmt.Errorf("funding schedule not yet updated: %w", wait.Err())
		case <-time.After(2 * time.Second):
		}
	}
}

func (s *forward) refreshMark(ctx context.Context, t int64) error {
	r := s.run
	i := r.meta.Instrument
	if i.Model != "future" {
		return nil
	}
	closeAt := floorMinute(t)
	start := closeAt - market.Minute
	if r.refs.lastMark.Time != 0 {
		start = r.refs.lastMark.ReadyAt(market.Marks)
	}
	if pending := r.refs.marks; len(pending) > 0 {
		start = pending[len(pending)-1].ReadyAt(market.Marks)
	}
	due := r.refs.due
	if (due == 0 || due > t) && start >= closeAt {
		return nil
	}
	r.mu.Lock()
	r.meta.Header.State = "pricing"
	r.mu.Unlock()
	var err error
	var marks, rates []market.Point
	if start < closeAt {
		marks, err = s.references(ctx, market.Marks, start, closeAt)
		if err != nil {
			return err
		}
	}
	if due > 0 && due <= t {
		wait, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		schedule, scheduleErr := s.scheduleAfter(wait, t)
		if scheduleErr != nil {
			return scheduleErr
		}
		if schedule.Previous < due {
			return errors.New("funding boundaries unavailable")
		}
		// The exchange clock can cross another settlement ahead of the
		// arriving trade. Queue the confirmed interval, but applyReferences
		// releases each rate only when the economic clock reaches it.
		rates, err = s.references(wait, market.Funding, due, schedule.Previous+1)
		if err != nil {
			return err
		}
		due = schedule.Next
	}
	r.refs.marks = append(r.refs.marks, marks...)
	r.refs.rates = append(r.refs.rates, rates...)
	r.refs.due = due
	return nil
}

func (s *forward) Gap(gap market.Span) error {
	r := s.run
	r.mu.Lock()
	defer r.mu.Unlock()
	r.suspend(gap)
	return nil
}

func (r *run) suspend(gap market.Span) {
	if gap.To <= gap.From {
		gap.To = gap.From + 1
	}
	r.live = nil
	if n := len(r.meta.Gaps); n > 0 && (r.gapOpen || r.meta.Gaps[n-1].To >= gap.From) {
		r.meta.Gaps[n-1].To = max(r.meta.Gaps[n-1].To, gap.To)
	} else {
		r.meta.Gaps = append(r.meta.Gaps, gap)
	}
	r.gapOpen = true
	r.engine.CancelAll(max(r.meta.Header.Last, gap.From, r.quietThrough), "data_gap")
	r.meta.Header.State = "suspended"
}

// A live snapshot can extend the unfinished tail to the current
// millisecond, not beyond the end of trading into a settlement wait.
// Project onto the copy so a later valid frame still closes the gap at
// its event time, independent of how often the operator polled.
func (r *run) gapsLocked() []market.Span {
	gaps := append([]market.Span{}, r.meta.Gaps...)
	if r.gapOpen {
		end := r.paperEnd
		if end == 0 {
			end = r.now().UnixMilli() + 1
		}
		if expiry := r.meta.Instrument.Expires; expiry > 0 {
			end = min(end, expiry)
		}
		tail := &gaps[len(gaps)-1]
		tail.To = max(tail.From+1, end)
	}
	return gaps
}

// Observe rejects stale, repeated and out-of-order data at the economic
// boundary even if a transport callback managed to arrive after a delay.
func (s *forward) Observe(ctx context.Context, p market.Point) error {
	r := s.run
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("paper connection ended: %w", err)
	}
	r.mu.Lock()
	if r.late(p) {
		r.mu.Unlock()
		return s.Pulse(ctx)
	}
	valid := r.fresh(p)
	r.mu.Unlock()
	if !valid {
		return nil
	}
	if err := s.refreshMark(ctx, p.Time); err != nil {
		return err
	}
	r.mu.Lock()
	if r.late(p) {
		r.mu.Unlock()
		return s.Pulse(ctx)
	}
	defer r.mu.Unlock()
	h := &r.meta.Header
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("paper connection closed: %w", err)
	}
	if !r.fresh(p) {
		return nil
	}
	if h.Last > 0 && p.Time-h.Last > r.meta.Request.Parameters.MaxAge && h.State != "suspended" {
		if err := r.advanceQuiet(ctx, p.Time); err != nil {
			return err
		}
		if r.engine.Halted() != "" {
			return errFinished
		}
	}
	r.live = ctx
	h.State = "running"
	if err := r.consume(ctx, p); err != nil {
		return err
	}
	if r.engine.Halted() != "" || h.Observations >= maxEvents {
		return errFinished
	}
	return nil
}

// The heartbeat and a delayed next frame may arrive in either order.
// Use exactly the same timer cutoff, never the delayed print's liquidity.
func (r *run) late(p market.Point) bool {
	return r.engine.Active() && p.Time >= r.meta.Header.Last && p.Sequence > r.lastID && r.now().UnixMilli()-p.Time > r.meta.Request.Parameters.MaxAge
}

func (r *run) fresh(p market.Point) bool {
	h := r.meta.Header
	now := r.now().UnixMilli()
	if p.Time <= r.quietThrough {
		return false
	}
	if p.Time <= now && now-p.Time <= r.meta.Request.Parameters.MaxAge && (h.Last == 0 || p.Time >= h.Last && p.Sequence > r.lastID) {
		return true
	}
	if h.State != "suspended" {
		r.suspend(market.Span{From: max(h.Last, p.Time), To: now})
	}
	return false
}

// PaperAction always targets one currently running sandbox. A cancellation
// is never forwarded to an exchange even if an identifier resembles a live ID.
func (s *Service) PaperAction(ctx context.Context, id, orderID string, intent simulation.Intent) (string, error) {
	s.mu.RLock()
	r := s.active[id]
	s.mu.RUnlock()
	if r == nil {
		return "", simulation.ErrNotFound
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("request canceled: %w", err)
	}
	now := r.now().UnixMilli()
	h := r.meta.Header
	if h.Mode != "paper" || h.State != "running" || h.Finished != 0 || r.live == nil || r.live.Err() != nil || r.vm == nil || !r.engine.Active() {
		return "", fmt.Errorf("a running paper session is required")
	}
	if now-h.Last > r.meta.Request.Parameters.MaxAge || !r.meta.Instrument.Live(now) {
		return "", fmt.Errorf("waiting for fresh market data")
	}
	at := max(now, r.vm.Time())
	if orderID != "" {
		if err := r.vm.CancelOrder(at, orderID); err != nil {
			return "", fmt.Errorf("paper session: %w", err)
		}
		return orderID, nil
	}
	order, err := r.vm.QueueOrder(at, intent)
	if err != nil {
		return "", fmt.Errorf("place simulated order: %w", err)
	}
	return order, nil
}
