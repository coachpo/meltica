package lab

import (
	"context"
	"fmt"
	"time"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/domain/market"
)

// references is owned by a run. Only marks whose close is no later than
// the current event may be applied. Raw observations never reach JS as a list.
type references struct {
	marks    []market.Point
	rates    []market.Point
	expiry   *market.Point
	lastMark market.Point
	due      int64
}

func interval(key, feed string, from, to int64) market.Window {
	return market.Window{Series: market.Series{Key: key, Feed: feed}, Span: market.Span{From: from, To: to}}
}

func (r *run) load(ctx context.Context, w market.Window) (market.Slice, error) {
	page, err := r.data.Store.Read(ctx, w, market.Cursor{Time: 0, Sequence: 0}, maxEvents)
	if err != nil {
		return page, fmt.Errorf("read %s: %w", w.Feed, err)
	}
	if page.Next != nil {
		return page, fmt.Errorf("more than %d observations: narrow the time range", maxEvents)
	}
	if len(page.Gaps) > 0 {
		return page, fmt.Errorf("archive contains unverified %s intervals; backfill before running", w.Feed)
	}
	return page, nil
}

func floorMinute(t int64) int64 { return t / market.Minute * market.Minute }

func (r *run) loadReferences(ctx context.Context, w market.Window) ([]market.Span, error) {
	i := r.meta.Instrument
	if i.Model == "future" {
		start := floorMinute(w.From)
		end := floorMinute(w.To)
		if w.Feed != market.Bars {
			end = floorMinute(w.To - 1)
			start -= market.Minute
		}
		page, err := r.load(ctx, interval(w.Key, market.Marks, start, end))
		if err != nil {
			return page.Gaps, err
		}
		r.refs.marks = page.Items
		if i.Category == "perpetual" {
			through := w.To
			// A bar is indexed at open but executed at close. The final
			// close at To must see funding first, just as on a longer run.
			if w.Feed == market.Bars {
				through++
			}
			rates, err := r.load(ctx, interval(w.Key, market.Funding, w.From, through))
			if err != nil {
				return rates.Gaps, err
			}
			r.refs.rates = rates.Items
		}
	}
	if i.Supports(market.Delivery) && w.To == i.Expires {
		delivery, err := r.load(ctx, interval(w.Key, market.Delivery, i.Expires, i.Expires+1))
		if err != nil {
			return delivery.Gaps, err
		}
		if len(delivery.Items) != 1 {
			return nil, fmt.Errorf("final exchange settlement value required")
		}
		r.refs.expiry = &delivery.Items[0]
	}
	return nil, nil
}

func (r *run) backtest(ctx context.Context, notify archive.Progress) (archive.Report, error) {
	var progress archive.Report
	w := r.meta.Request.Window
	i := r.meta.Instrument
	if i.Expires > 0 && w.To > i.Expires {
		return progress, fmt.Errorf("end the run at or before expiry")
	}
	data, err := r.load(ctx, w)
	if err != nil {
		progress.Gaps = data.Gaps
		return progress, err
	}
	if len(data.Items) == 0 || i.Expires > 0 && data.Items[0].ReadyAt(w.Feed) >= i.Expires {
		return progress, fmt.Errorf("no observations in this interval")
	}
	gaps, err := r.loadReferences(ctx, w)
	if err != nil {
		progress.Gaps = gaps
		return progress, err
	}
	// A full minute bar already samples its coincident mark. Only
	// print-driven histories need separate points between observations.
	samples := len(data.Items) + len(r.refs.rates)
	if w.Feed != market.Bars {
		samples += len(r.refs.marks)
	}
	if r.refs.expiry != nil {
		samples++
	}
	r.mu.Lock()
	r.engine.ReserveSamples(samples)
	r.mu.Unlock()
	progress.State = "running"
	for idx := range data.Items {
		if err := ctx.Err(); err != nil {
			return progress, fmt.Errorf("backtest stopped: %w", err)
		}
		p := &data.Items[idx]
		if i.Expires > 0 && p.ReadyAt(w.Feed) >= i.Expires {
			break
		}
		r.mu.Lock()
		previous := r.meta.Header.Observations
		err := r.consume(ctx, *p)
		consumed := previous != r.meta.Header.Observations
		active := r.engine.Active()
		r.mu.Unlock()
		if err != nil {
			return progress, err
		}
		if consumed {
			progress.Latest = p
			progress.Received++
		}
		if !active {
			break
		}
		if progress.Received%500 == 0 && notify != nil {
			notify(progress)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.engine.Active() {
		if err := r.applyReferences(ctx, w.To-1, false); err != nil {
			return progress, err
		}
		if err := r.advance(ctx, w.To-1); err != nil {
			return progress, err
		}
		if r.refs.expiry != nil && r.engine.Active() {
			if err := r.settle(*r.refs.expiry); err != nil {
				return progress, err
			}
		}
	}
	return progress, nil
}

func (r *run) mark(t int64) (string, error) {
	if r.meta.Instrument.Model != "future" {
		return "", nil
	}
	mark := r.refs.lastMark
	if mark.ReadyAt(market.Marks) != floorMinute(t) {
		return "", fmt.Errorf("missing completed mark at %d", t)
	}
	return mark.Price, nil
}

// Advance mark closes, realized funding and trades in that order. A mark
// coincident with an economic event is sampled by that event. Between
// prints it still contributes to drawdown and maintenance checks.
func (r *run) applyReferences(ctx context.Context, until int64, trade bool) error {
	refs := &r.refs
	for r.engine.Halted() == "" {
		nextMark, nextRate := until+1, until+1
		if len(refs.marks) > 0 {
			nextMark = refs.marks[0].ReadyAt(market.Marks)
		}
		if len(refs.rates) > 0 {
			nextRate = refs.rates[0].Time
		}
		if min(nextMark, nextRate) > until {
			break
		}
		if err := r.advance(ctx, min(nextMark, nextRate)); err != nil {
			return err
		}
		if nextMark <= nextRate {
			p := refs.marks[0]
			refs.marks = refs.marks[1:]
			if err := r.hashPoint(market.Marks, p); err != nil {
				return err
			}
			refs.lastMark = p
			if r.meta.Header.Observations > 0 && nextMark != nextRate && (!trade || nextMark < until) {
				if err := r.engine.ApplyMark(p); err != nil {
					return fmt.Errorf("apply mark: %w", err)
				}
			}
			continue
		}
		p := refs.rates[0]
		refs.rates = refs.rates[1:]
		if err := r.hashPoint(market.Funding, p); err != nil {
			return err
		}
		r.meta.References = append(r.meta.References, p)
		if r.meta.Header.Observations == 0 {
			continue
		}
		mark, err := r.mark(p.Time)
		if err != nil {
			return err
		}
		if err := r.engine.ApplyFunding(p.Time, p.Price, mark); err != nil {
			return fmt.Errorf("apply funding: %w", err)
		}
	}
	return nil
}

func (r *run) settle(p market.Point) error {
	if err := r.hashPoint(market.Delivery, p); err != nil {
		return err
	}
	if err := r.engine.Settle(p.Time, p.Price); err != nil {
		return fmt.Errorf("apply settlement: %w", err)
	}
	r.meta.References = append(r.meta.References, p)
	return nil
}

// consume is the only market-to-strategy boundary in either mode.
func (r *run) consume(ctx context.Context, p market.Point) error {
	h := &r.meta.Header
	at := p.ReadyAt(h.Feed)
	if err := r.applyReferences(ctx, at, true); err != nil {
		return err
	}
	if r.engine.Halted() != "" {
		return nil
	}
	if err := r.advance(ctx, at); err != nil {
		return err
	}
	mark, err := r.mark(at)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("connection ended: %w", err)
	}
	if h.Mode == "paper" && r.now().UnixMilli()-at > r.meta.Request.Parameters.MaxAge {
		r.suspend(market.Span{From: max(h.Last, at), To: r.now().UnixMilli()})
		return nil
	}
	if err := r.hashPoint(h.Feed, p); err != nil {
		return err
	}
	if err := r.engine.Step(h.Feed, p, mark); err != nil {
		return fmt.Errorf("simulation at %d: %w", at, err)
	}
	if r.gapOpen {
		tail := &r.meta.Gaps[len(r.meta.Gaps)-1]
		tail.To = max(tail.From+1, at)
		r.gapOpen = false
	}
	h.Observations++
	if h.First == 0 {
		h.First = at
	}
	h.Last = at
	r.lastID = p.Sequence
	if !r.engine.Active() {
		return nil
	}
	visible := at + r.meta.Request.Parameters.DataLatency
	if h.Mode == "paper" {
		visible = max(visible, r.now().UnixMilli())
	}
	if !r.meta.Instrument.TradableAt(max(visible, r.vm.Time())) {
		return nil
	}
	return r.callback(ctx, func() error { return r.vm.Observe(p, h.Feed, visible) })
}

func (r *run) advance(ctx context.Context, until int64) error {
	if r.paperEnd != 0 {
		r.engine.Advance(until)
		return nil
	}
	for batch := 0; ; batch++ {
		at, ok := r.engine.NextAction(until)
		if !ok {
			return nil
		}
		if batch >= 10000 {
			return fmt.Errorf("strategy emitted too many consecutive actions without a new observation")
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("advance stopped: %w", err)
		}
		r.engine.Advance(at)
		visible := at + r.meta.Request.Parameters.DataLatency
		if !r.meta.Instrument.TradableAt(max(visible, r.vm.Time())) {
			continue
		}
		if err := r.callback(ctx, func() error { return r.vm.Notices(visible) }); err != nil {
			return err
		}
	}
}

// Limit individual callbacks without making wall time visible to JS.
func (r *run) callback(ctx context.Context, fn func() error) error {
	guard := time.AfterFunc(js.InitializationTimeout, r.vm.Close)
	err := fn()
	if !guard.Stop() || ctx.Err() != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("market callback stopped: %w", ctx.Err())
		}
		return fmt.Errorf("simulation callback timed out")
	}
	if err != nil {
		return fmt.Errorf("strategy callback: %w", err)
	}
	return nil
}
