package simulation

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/shopspring/decimal"
)

// Engine is owned by a single event loop. There is deliberately no
// provider, account client, clock or network handle in its construction.
type Engine struct {
	bands, notional                     averageWindow
	sequence                            uint64
	notices                             []Notice
	r                                   rules
	wallet                              wallet
	start, peak, drawdown, mark, price  dec
	at, lastFunding, lastPoint, lastSeq int64
	active                              bool
	halted                              string
	orders, open                        []*ticket
	cancels                             []action
	fills                               []Fill
	entries                             []Movement
	curve                               []Sample
}

type ticket struct {
	Order
	size, limit, filled, average, locked, units, reserve dec
	sentSeq                                              uint64
	aggressive                                           bool
}

func (o *ticket) remaining() dec { return o.size.Sub(o.filled) }
func (o *ticket) open() bool     { return o.Completed == 0 }

// A partially filled IOC is about to be canceled in this same matching
// pass. Only orders still entitled to a reservation compete for margin.
func (o *ticket) needsHold() bool {
	return o.open() && o.State != "PENDING" && (o.State != "PARTIAL" || o.TIF != "IOC")
}

// Prepare validates an immutable scenario and returns a fresh book factory.
// The initial cost basis of spot inventory is the first visible mark, not a future closing price.
func Prepare(i market.Instrument, p Parameters) (func() *Engine, error) {
	i = i.Clone()
	r, err := makeRules(i, p)
	if err != nil {
		return nil, err
	}
	cash, ok := market.Decimal(p.Cash)
	base, valid := market.Decimal(p.Base)
	if !ok || !cash.IsPositive() || !valid || base.IsNegative() || i.Model != "spot" && !base.IsZero() {
		return nil, fmt.Errorf("positive starting cash required; only spot accepts nonnegative starting inventory")
	}
	return func() *Engine {
		e := new(Engine)
		e.r = r
		e.bands.window = int64(i.BandMinutes) * market.Minute
		e.notional.window = int64(i.NotionalMinutes) * market.Minute
		e.start, e.peak, e.wallet.cash = cash, cash, cash
		e.wallet.pos = base
		return e
	}, nil
}

// Active indicates that there is a usable reference and the run has not
// reached the maintenance or settlement boundary.
func (e *Engine) Active() bool { return e.active && e.halted == "" }

// Halted distinguishes an economic stop from a temporary feed suspension.
func (e *Engine) Halted() string { return e.halted }

// Submit queues an order without exposing any future observation. Its
// earliest matching point is strictly after the triggering callback.
func (e *Engine) Submit(at int64, intent Intent) (Order, error) {
	if !e.Active() || at < e.at || !e.r.market.TradableAt(at) {
		return Order{}, fmt.Errorf("simulation market is not active")
	}
	o := new(ticket)
	o.Intent = intent
	o.Side, o.Type, o.TIF = strings.ToUpper(o.Side), strings.ToUpper(o.Type), strings.ToUpper(o.TIF)
	if o.TIF == "" {
		o.TIF = "GTC"
		if o.Type == "MARKET" {
			o.TIF = "IOC"
		}
	}
	e.sequence++
	o.sentSeq = e.sequence
	o.ID = fmt.Sprintf("sim-%08d", len(e.orders)+1)
	o.Sent, o.Due, o.State, o.Filled = at, at+e.r.params.OrderLatency, "PENDING", "0"
	e.orders = append(e.orders, o)
	// A callback processed between two delayed prints can submit before a
	// manual instruction already queued in wall time. Keep the working book
	// in arrival order, with request ordinal breaking ties. IDs never move.
	idx := sort.Search(len(e.open), func(n int) bool { return e.open[n].Due > o.Due })
	e.open = slices.Insert(e.open, idx, o)
	return o.Order, nil
}

// Cancel queues a request on the same simulated order transport.
func (e *Engine) Cancel(at int64, id string) error {
	return e.requestCancel(at, id, false)
}

// CancelReported schedules a request for an order that is open according
// to the reports the strategy has seen. A terminal in the same print can
// beat the cancellation, but is not yet visible to the requesting callback.
func (e *Engine) CancelReported(at int64, id string) error {
	return e.requestCancel(at, id, true)
}

func (e *Engine) requestCancel(at int64, id string, reported bool) error {
	// IDs are the immutable one-based ordinal in this run's order ledger.
	n, err := strconv.Atoi(strings.TrimPrefix(id, "sim-"))
	if err != nil || n < 1 || n > len(e.orders) {
		return fmt.Errorf("order not cancelable in this run")
	}
	o := e.orders[n-1]
	due := at + e.r.params.OrderLatency
	// A manual cancellation can already be queued for a later instant
	// when an earlier strategy acknowledgement is being delivered. Keep
	// both actions; the later one will get a normal terminal rejection.
	if o.ID != id || !e.r.market.TradableAt(at) || (!reported && !o.open()) || (o.CancelAt != 0 && o.CancelAt <= due) || at < o.Sent {
		return fmt.Errorf("order not cancelable in this run")
	}
	e.sequence++
	o.CancelAt = due
	e.cancels = append(e.cancels, action{at: o.CancelAt, seq: e.sequence, ticket: o, kind: "cancel"})
	return nil
}

// OpenOrders returns copies of working orders, including transport in flight.
func (e *Engine) OpenOrders() []Order {
	out := make([]Order, 0, len(e.open))
	for _, o := range e.open {
		if o.open() {
			out = append(out, o.Order)
		}
	}
	return out
}

func (e *Engine) end(o *ticket, at int64, status, reason string) {
	released := e.Active() && e.r.market.Model == "future" && o.units.IsPositive()
	e.wallet.release(o, o.remaining())
	o.Completed, o.State, o.Reason = at, status, reason
	var unbacked []*ticket
	if released {
		unbacked = e.rebalance()
	}
	e.notify(o, at, nil)
	e.movement(at, status, o.ID, "", "", reason)
	for _, other := range unbacked {
		e.end(other, at, "CANCELLED", "insufficient_margin")
	}
}

// CancelAll releases only unfilled quantities. Disconnects, gaps, session
// completion and expiry cannot manufacture a terminal fill.
func (e *Engine) CancelAll(at int64, reason string) {
	e.active = false
	at = max(e.at, at)
	for _, o := range e.open {
		if o.open() {
			e.end(o, max(at, o.Sent), "CANCELLED", reason)
		}
	}
	e.open = nil
	e.cancels = nil
}

// BidAsk estimates the unobserved quote from the last trade and configured
// half-spread. It is not a recorded L2 book.
func (e *Engine) BidAsk() (string, string) {
	if !e.Active() {
		return "", ""
	}
	return amount(e.executionPrice("SELL", false)), amount(e.executionPrice("BUY", false))
}

// QuotePrices uses only this run's frozen tick table and current virtual book.
// Preserve the full price here; BidAsk formats the reporting precision.
func (e *Engine) QuotePrices(reference string, adjustments ...string) (market.PricePair, error) {
	if !e.Active() {
		return market.PricePair{}, fmt.Errorf("simulation market is not active")
	}
	var grid market.QuoteGrid
	grid.Tick, grid.Bands = e.r.market.Tick, e.r.market.TickBands
	if reference == "mid" {
		book, err := grid.Around(e.price, e.r.halfSpread)
		if err != nil {
			return market.PricePair{}, fmt.Errorf("book: %w", err)
		}
		grid.Bid, grid.Ask = book.Buy, book.Sell
	}
	result, err := grid.Prices(reference, adjustments...)
	if err != nil {
		return market.PricePair{}, fmt.Errorf("quote: %w", err)
	}
	return result, nil
}

func (e *Engine) executionPrice(side string, slip bool) dec {
	d := e.r.halfSpread
	if slip {
		d = d.Add(e.r.slip)
	}
	if side == "BUY" {
		ask := e.price.Mul(one.Add(d))
		tick, ok := e.r.priceStep(ask)
		if !ok {
			return zero
		}
		return market.RoundUp(ask, tick)
	}
	bid := e.price.Mul(one.Sub(d))
	tick, ok := e.r.priceStep(bid)
	if !ok {
		return zero
	}
	return market.RoundDown(bid, tick)
}

func (o *ticket) crosses(px dec) bool {
	if !px.IsPositive() {
		return false
	}
	if o.Type == "MARKET" {
		return true
	}
	if o.Side == "BUY" {
		return px.LessThanOrEqual(o.limit)
	}
	return px.GreaterThanOrEqual(o.limit)
}

func within(x, minValue, maxValue dec) bool {
	return (!minValue.IsPositive() || x.GreaterThanOrEqual(minValue)) && (!maxValue.IsPositive() || x.LessThanOrEqual(maxValue))
}

func (e *Engine) accept(o *ticket) string {
	r := e.r
	if o.Side != "BUY" && o.Side != "SELL" {
		return "invalid_side"
	}
	switch o.Type {
	case "LIMIT", "POST_ONLY":
		if o.Type == "POST_ONLY" && o.TIF != "GTC" {
			return "invalid_time_in_force"
		}
	case "MARKET":
		if r.market.Model == "longOption" {
			return "unsupported_order_type"
		}
		if o.Price != "" || o.TIF != "IOC" {
			return "invalid_market_order"
		}
	default:
		return "unsupported_order_type"
	}
	if o.TIF != "GTC" && o.TIF != "IOC" && o.TIF != "FOK" {
		return "invalid_time_in_force"
	}
	if o.ExpireAt != 0 && o.ExpireAt <= o.Due {
		return "expiry_before_acceptance"
	}
	if len(r.market.OrderTypes) > 0 {
		kind := o.Type
		if kind == "POST_ONLY" {
			kind = "LIMIT_MAKER"
		}
		if !slices.Contains(r.market.OrderTypes, kind) {
			return "unsupported_order_type"
		}
	}
	var ok bool
	o.size, ok = market.Decimal(o.Quantity)
	if !ok || !o.size.IsPositive() || !within(o.size, r.minQty, r.maxQty) || !o.size.Mod(r.lot).IsZero() {
		return "invalid_lot"
	}
	reserve := e.executionPrice(o.Side, true)
	if o.Type == "MARKET" {
		if !within(o.size, r.marketMin, r.marketMax) || r.marketLot.IsPositive() && !o.size.Mod(r.marketLot).IsZero() {
			return "invalid_market_lot"
		}
	} else {
		o.limit, ok = market.Decimal(o.Price)
		tick, inside := r.priceStep(o.limit)
		if !ok || !o.limit.IsPositive() || !within(o.limit, r.minPrice, r.maxPrice) || !inside || !o.limit.Mod(tick).IsZero() {
			return "invalid_tick"
		}
		reserve = o.limit
	}
	best := e.executionPrice(o.Side, false)
	if !best.IsPositive() || !reserve.IsPositive() {
		return "no_quote"
	}
	o.aggressive = o.crosses(best)
	if o.Type == "POST_ONLY" && o.aggressive {
		return "post_only_would_cross"
	}
	if reason := e.filters(o, reserve); reason != "" {
		return reason
	}
	return e.wallet.reserve(r, o, reserve, e.mark)
}

// A later cancellation must never finance an earlier acceptance. Merge all
// transport and timer events first, using request order to break time ties.
type action struct {
	at     int64
	seq    uint64
	ticket *ticket
	kind   string
}

func (e *Engine) activate(at int64) {
	var due []action
	e.cancels = slices.DeleteFunc(e.cancels, func(cancel action) bool {
		if cancel.at > at {
			return false
		}
		due = append(due, cancel)
		return true
	})
	for _, o := range e.open {
		if !o.open() || o.Due > at {
			continue
		}
		if o.State == "PENDING" {
			due = append(due, action{at: o.Due, seq: o.sentSeq, ticket: o, kind: "submit"})
		}
		if o.ExpireAt > o.Due && o.ExpireAt <= at {
			due = append(due, action{at: o.ExpireAt, seq: o.sentSeq, ticket: o, kind: "expire"})
		}
	}
	slices.SortFunc(due, func(a, b action) int {
		if a.at != b.at {
			return cmp.Compare(a.at, b.at)
		}
		return cmp.Compare(a.seq, b.seq)
	})
	for _, event := range due {
		o := event.ticket
		if !o.open() {
			if event.kind == "cancel" {
				e.movement(event.at, "CANCEL_REJECTED", o.ID, "", "", "already_closed")
			}
			continue
		}
		switch event.kind {
		case "submit":
			if reason := e.accept(o); reason != "" {
				e.end(o, o.Due, "REJECTED", reason)
				continue
			}
			o.State, o.Accepted = "ACK", o.Due
			e.notify(o, o.Due, nil)
			e.movement(o.Due, "ACK", o.ID, "", "", "")
			if o.TIF != "GTC" && !o.aggressive {
				e.end(o, o.Due, "CANCELLED", "not_marketable")
			}
		case "cancel":
			e.end(o, event.at, "CANCELLED", "requested")
		case "expire":
			e.end(o, event.at, "EXPIRED", "timer")
		}
	}
	e.prune()
}

// NextAction finds the next instruction time, not the next trade. A VM
// callback may react to an acknowledgement before the following print.
func (e *Engine) NextAction(until int64) (int64, bool) {
	if !e.Active() {
		return 0, false
	}
	next := until + 1
	for _, cancel := range e.cancels {
		next = min(next, cancel.at)
	}
	for _, o := range e.open {
		if !o.open() {
			continue
		}
		if o.State == "PENDING" {
			next = min(next, o.Due)
			continue
		}
		if o.ExpireAt > 0 {
			next = min(next, o.ExpireAt)
		}
	}
	return next, next <= until
}

// Advance processes due instructions without creating a market event or
// consuming liquidity, including a quiet tail of a historical window.
func (e *Engine) Advance(at int64) {
	if e.Active() && at >= e.at {
		e.activate(at)
		e.at = at
	}
}

func (e *Engine) prune() {
	e.open = slices.DeleteFunc(e.open, func(o *ticket) bool { return !o.open() })
}

func (e *Engine) fill(o *ticket, p market.Point, qty, px dec, maker bool) bool {
	next, trial := e.wallet, *o
	if e.r.market.Model == "future" || trial.TIF == "IOC" {
		// No hold survives an immediate remainder cancellation. Futures
		// holds depend on the new net position and are rebuilt below.
		next.release(&trial, trial.remaining())
	} else {
		next.release(&trial, qty)
	}
	kind, rate := "taker", e.r.taker
	if maker {
		kind, rate = "maker", e.r.maker
	}
	fee, asset, ok := e.applyFill(&next, o, qty, px, rate)
	if !ok {
		e.end(o, e.at, "CANCELLED", "insufficient_funds_at_fill")
		return false
	}
	e.wallet, *o = next, trial
	filled := o.filled.Add(qty)
	o.average = e.r.average(o.average, o.filled, px, qty)
	o.filled, o.Filled, o.Average = filled, amount(filled), amount(o.average)
	o.State = "PARTIAL"
	if o.remaining().IsZero() {
		o.Completed, o.State = e.at, "FILLED"
	}
	f := Fill{ID: fmt.Sprintf("fill-%08d", len(e.fills)+1), Time: e.at, Sequence: strconv.FormatInt(p.Sequence, 10), OrderID: o.ID, Side: o.Side, Price: amount(px), Quantity: amount(qty), Liquidity: kind, Fee: amount(fee), FeeAsset: asset}
	e.fills = append(e.fills, f)
	var unbacked []*ticket
	if e.r.market.Model == "future" {
		unbacked = e.rebalance()
	}
	e.notify(o, e.at, &f)
	e.movement(e.at, o.State, o.ID, f.ID, "", "")
	for _, ticket := range unbacked {
		e.end(ticket, e.at, "CANCELLED", "insufficient_margin")
	}
	return true
}

// Closing capacity is a property of the net position. A fill can change
// the opening portion of other working orders, not just its own remainder.
func (e *Engine) rebalance() []*ticket {
	e.wallet.held, e.wallet.units = zero, zero
	var unbacked []*ticket
	for _, o := range e.open {
		if !o.needsHold() {
			continue
		}
		o.locked, o.units = zero, zero
		if e.wallet.reserve(e.r, o, o.reserve, e.mark) != "" {
			unbacked = append(unbacked, o)
		}
	}
	return unbacked
}

// Resting orders of the same side compete on price, then arrival.
// A single trade gives no external queue depth or reliable precedence
// between marketable and resting interest, so preserve those arrival slots.
func (e *Engine) matchingQueue() []*ticket {
	if len(e.open) < 2 {
		return e.open
	}
	queue := slices.Clone(e.open)
	for _, side := range []string{"BUY", "SELL"} {
		var makers []*ticket
		isResting := func(o *ticket) bool { return o.Side == side && !o.aggressive && o.TIF == "GTC" && o.Accepted > 0 }
		for _, o := range queue {
			if isResting(o) {
				makers = append(makers, o)
			}
		}
		if len(makers) < 2 {
			continue
		}
		slices.SortStableFunc(makers, func(a, b *ticket) int {
			if side == "BUY" {
				return b.limit.Cmp(a.limit)
			}
			return a.limit.Cmp(b.limit)
		})
		for n, o := range queue {
			if isResting(o) {
				queue[n], makers = makers[0], makers[1:]
			}
		}
	}
	return queue
}

func (e *Engine) match(p market.Point, size dec) {
	capacity := market.RoundDown(size.Mul(e.r.participation), e.r.lot)
	// The single observed print is one shared budget. Never allocate its
	// full volume independently to every order in the simulated account.
	for _, o := range e.matchingQueue() {
		if !o.open() || o.State == "PENDING" {
			continue
		}
		available := capacity
		px := e.executionPrice(o.Side, true)
		maker := !o.aggressive && o.TIF == "GTC"
		if maker {
			px = o.limit
			if !o.crosses(e.price) || strings.EqualFold(o.Side, p.Side) {
				available = zero
			}
		} else if !o.crosses(px) {
			available = zero
		}
		qty := minimum(o.remaining(), available)
		if o.TIF == "FOK" && qty.LessThan(o.remaining()) {
			e.end(o, e.at, "CANCELLED", "fill_or_kill")
			continue
		}
		if qty.IsPositive() && e.fill(o, p, qty, px, maker) {
			capacity = capacity.Sub(qty)
			e.checkMaintenance()
			if !e.Active() {
				return
			}
		}
		if o.open() && o.TIF == "IOC" {
			e.end(o, e.at, "CANCELLED", "immediate_or_cancel")
		}
		o.aggressive = false
	}
	e.prune()
}

// Step consumes one available observation. Minute history is sampled at
// the close; neither the high nor the low tells us a tradable intrabar path.
func (e *Engine) Step(feed string, p market.Point, mark string) error {
	at := p.ReadyAt(feed)
	if e.halted != "" {
		return fmt.Errorf("book halted: %s", e.halted)
	}
	if !e.r.market.Supports(feed) || (feed != market.Bars && feed != market.Trades && feed != market.Aggregates) {
		return fmt.Errorf("unexpected execution feed")
	}
	if !e.r.market.TradableAt(p.Time) || at < e.at || at < e.lastPoint || (at == e.lastPoint && p.Sequence <= e.lastSeq) {
		return fmt.Errorf("expired, duplicate or out-of-order observation")
	}
	price, ok := market.Decimal(p.Price)
	size, qok := market.Decimal(p.Quantity)
	if !ok || !price.IsPositive() || !qok || size.IsNegative() {
		return fmt.Errorf("invalid market observation")
	}
	value := price
	if e.r.market.Model == "future" {
		var valid bool
		value, valid = market.Decimal(mark)
		if !valid || !value.IsPositive() {
			return fmt.Errorf("mark required at this observation")
		}
	}
	if e.lastPoint == 0 {
		e.wallet.entry = zero
		if !e.wallet.pos.IsZero() {
			e.wallet.entry = value
			e.wallet.basis = e.r.value(e.wallet.pos, value)
		}
		e.start = e.wallet.cash.Add(e.wallet.pos.Mul(value))
		e.peak = e.start
	}
	e.activate(at)
	e.at, e.price, e.mark = at, price, value
	e.bands.observe(at, price, size)
	e.notional.observe(at, price, size)
	e.lastPoint, e.lastSeq, e.active = at, p.Sequence, true
	e.checkMaintenance()
	if e.Active() {
		e.match(p, size)
		e.checkMaintenance()
	}
	e.sample("market", p.Sequence, p.Price, p.Quantity)
	return nil
}

// Balance returns exact wallet totals at the latest mark.
func (e *Engine) Balance() Balance { return e.wallet.balance(e.r, e.mark, e.start) }

func (e *Engine) trackDrawdown(equity dec) dec {
	e.peak = maximum(e.peak, equity)
	draw := div(e.peak.Sub(equity).Mul(decimal.NewFromInt(100)), e.peak)
	e.drawdown = maximum(e.drawdown, draw)
	return draw
}

// ReserveSamples sizes the curve for an already loaded history page.
// It does not expose future events to callbacks or snapshots.
func (e *Engine) ReserveSamples(count int) {
	e.curve = slices.Grow(e.curve, count)
}

func (e *Engine) sample(kind string, sequence int64, price, volume string) {
	// Reuse the same unrounded valuation for drawdown and the reported
	// result. A point does not need the full set of formatted wallet fields.
	equity, unrealized, _, _ := e.wallet.valuation(e.r, e.mark)
	pnl, realized := profitAtMark(equity, e.start, unrealized)
	draw := e.trackDrawdown(equity)
	e.curve = append(e.curve, Sample{
		Kind: kind, Time: e.at, Sequence: strconv.FormatInt(sequence, 10), Price: price, Volume: volume,
		Mark: amount(e.mark), Equity: amount(equity), Position: amount(e.wallet.pos),
		PNL: amount(pnl), Realized: amount(realized), Fees: amount(e.wallet.fees),
		Funding: amount(e.wallet.funding), Drawdown: amount(draw),
	})
}

// Snapshot isolates a run result from further account changes.
func (e *Engine) Snapshot() Result {
	orders := make([]Order, 0, len(e.orders))
	for _, o := range e.orders {
		orders = append(orders, o.Order)
	}
	return Result{Currency: e.r.asset, InitialEquity: amount(e.start), Balance: e.Balance(), Halted: e.halted, MaxDrawdown: amount(e.drawdown),
		Orders: orders, Fills: append([]Fill{}, e.fills...), Account: append([]Movement{}, e.entries...), Curve: append([]Sample{}, e.curve...)}
}

func (e *Engine) notify(o *ticket, at int64, f *Fill) {
	e.notices = append(e.notices, Notice{At: at, Order: o.Order, Remaining: amount(o.remaining()), Fill: f, Account: e.Balance(), FreeUnits: amount(e.wallet.pos.Sub(e.wallet.units))})
}

// Drain returns private reports in processing order outside the VM callback.
func (e *Engine) Drain() []Notice {
	notices := e.notices
	e.notices = nil
	return notices
}

// Counts reports activity without copying a potentially long curve.
func (e *Engine) Counts() (int, int) { return len(e.orders), len(e.fills) }

// MaxDrawdown returns the largest peak-to-trough drop as a percentage.
func (e *Engine) MaxDrawdown() string { return amount(e.drawdown) }
