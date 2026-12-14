package simulation

import (
	"fmt"

	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/shopspring/decimal"
)

// A run has one quote/settlement wallet, one position and no implicit
// borrowing. Free cash excludes order holds and position initial margin.
type wallet struct {
	cash, pos, entry, basis, held, units, fees, funding dec
}

func (a wallet) valuation(r rules, price dec) (equity, unrealized, initial, maintenance dec) {
	equity = a.cash
	if a.pos.IsZero() || !price.IsPositive() {
		return equity, zero, zero, zero
	}
	value := r.value(a.pos.Abs(), price)
	change := r.gain(a.pos, a.basis, value)
	if r.market.Model == "future" {
		return equity.Add(change), change, ledgerDiv(value, r.leverage), value.Mul(r.maintenance)
	}
	return equity.Add(value), change, zero, zero
}

func profitAtMark(equity, start, unrealized dec) (total, realized dec) {
	total = equity.Sub(start)
	return total, total.Sub(unrealized)
}

func (a wallet) balance(r rules, price, start dec) Balance {
	equity, unrealized, initial, maintenance := a.valuation(r, price)
	pnl, realized := profitAtMark(equity, start, unrealized)
	collateral := a.cash
	if r.market.Model == "future" {
		collateral = equity
	}
	return Balance{
		Cash: amount(a.cash), Free: amount(collateral.Sub(a.held).Sub(initial)), Frozen: amount(a.held), Position: amount(a.pos), HeldUnits: amount(a.units),
		Entry: amount(a.entry), Margin: amount(initial), Maintenance: amount(maintenance), Equity: amount(equity), PNL: amount(pnl),
		Realized: amount(realized), Unrealized: amount(unrealized), Fees: amount(a.fees), Funding: amount(a.funding),
	}
}

// futuresHold divides the order into contracts that reduce the net position
// and contracts that need fresh opening margin. Deduct closing capacity
// once, in the same arrival order for the trial and the committed book.
func (a wallet) futuresHold(r rules, o *ticket, price dec) (cash, units dec) {
	qty := o.remaining()
	if (o.Side == "BUY" && a.pos.IsNegative()) || (o.Side == "SELL" && a.pos.IsPositive()) {
		units = minimum(qty, maximum(zero, a.pos.Abs().Sub(a.units)))
	}
	opening := qty.Sub(units)
	cash = ledgerDiv(r.value(opening, price), r.leverage).Add(r.fee(qty, price, maximum(r.taker, r.maker)))
	return cash, units
}

func (a *wallet) reserve(r rules, o *ticket, price, mark dec) string {
	qty := o.remaining()
	var cash, units dec
	worst := maximum(r.taker, r.maker)
	if r.market.Model == "future" {
		cash, units = a.futuresHold(r, o, price)
	} else if o.Side == "SELL" {
		units = qty
		if a.pos.Sub(a.units).LessThan(qty) {
			return "insufficient_units"
		}
	} else {
		cash = r.value(qty, price)
		if r.market.Model == "longOption" {
			cash = cash.Add(r.fee(qty, price, worst))
		}
		// Spot buys pay the scenario fee in the received asset. OKX also
		// checks additional quote headroom on market buys.
		if r.market.Venue == "okx" && o.Type == "MARKET" {
			cash = cash.Mul(decimal.New(105, -2))
		}
	}
	equity, _, margin, _ := a.valuation(r, mark)
	collateral := a.cash
	if r.market.Model == "future" {
		collateral = equity
	}
	// A pure close does not increase exposure. Settle its fee when the
	// position is reduced rather than trapping the account behind initial margin.
	closing := r.market.Model == "future" && units.Equal(qty)
	if !closing && r.cashSign(collateral, a.held.Add(margin).Add(cash)) < 0 {
		return "insufficient_cash"
	}
	o.locked, o.units, o.reserve = cash, units, price
	a.held, a.units = a.held.Add(cash), a.units.Add(units)
	return ""
}

func (a *wallet) release(o *ticket, qty dec) {
	remaining := o.remaining()
	cash, units := o.locked, o.units
	if qty.LessThan(remaining) && remaining.IsPositive() {
		cash = minimum(o.locked, div(o.locked.Mul(qty), remaining))
		units = minimum(o.units, div(o.units.Mul(qty), remaining))
	}
	o.locked, o.units = o.locked.Sub(cash), o.units.Sub(units)
	a.held, a.units = a.held.Sub(cash), a.units.Sub(units)
}

// reduce releases the original cost proportionally. The last close
// takes the remainder so separate fills cannot strand acquisition cost.
func (a *wallet) reduce(qty dec) dec {
	held := a.pos.Abs()
	basis := a.basis
	if qty.LessThan(held) {
		basis = ledgerDiv(basis.Mul(qty), held)
	} else {
		a.entry = zero
	}
	a.basis = a.basis.Sub(basis)
	return basis
}

// applyFill changes only the tentative wallet. A price gap can exceed the
// reserved cost, so the caller commits only a solvent fill or a reduction.
func (e *Engine) applyFill(a *wallet, filling *ticket, qty, px, rate dec) (fee dec, asset string, ok bool) {
	r, side, mark := e.r, filling.Side, e.mark
	fee = r.fee(qty, px, rate)
	asset = r.asset
	a.fees = a.fees.Add(fee)
	if r.market.Model == "future" {
		change := qty
		if side == "SELL" {
			change = change.Neg()
		}
		next := a.pos.Add(change)
		opening := a.pos.Sign() == change.Sign() || a.pos.IsZero()
		if opening {
			a.entry = r.average(a.entry, a.pos.Abs(), px, qty)
			a.basis = a.basis.Add(r.value(qty, px))
		} else {
			closed := minimum(a.pos.Abs(), qty)
			basis := a.reduce(closed)
			a.cash = a.cash.Add(r.gain(a.pos, basis, r.value(closed, px)))
			if !next.IsZero() && a.pos.Sign() != next.Sign() {
				a.entry = px
				a.basis = r.value(next.Abs(), px)
			}
		}
		old := a.pos
		a.pos = next
		a.cash = a.cash.Sub(fee)
		equity, _, margin, _ := a.valuation(r, mark)
		reducing := !opening && qty.LessThanOrEqual(old.Abs())
		if reducing {
			return fee, asset, true
		}
		// An opposite resting order can now close what was just opened.
		// Reprice all *other* commitments under the trial position before
		// deciding affordability. Rejection must leave their holds intact.
		a.held, a.units = zero, zero
		for _, other := range e.open {
			if other == filling || !other.needsHold() {
				continue
			}
			cash, units := a.futuresHold(r, other, other.reserve)
			a.held, a.units = a.held.Add(cash), a.units.Add(units)
		}
		return fee, asset, r.cashSign(equity, a.held.Add(margin)) >= 0
	}
	value := r.value(qty, px)
	if side == "BUY" {
		a.cash = a.cash.Sub(value)
		if r.market.Model == "spot" {
			fee, asset = qty.Mul(rate), r.market.Base
			qty = qty.Sub(fee)
		} else {
			a.cash = a.cash.Sub(fee)
		}
		a.entry = r.average(a.entry, a.pos, px, qty)
		a.basis = a.basis.Add(r.value(qty, px))
		a.pos = a.pos.Add(qty)
	} else {
		a.cash = a.cash.Add(value).Sub(fee)
		a.reduce(qty)
		a.pos = a.pos.Sub(qty)
	}
	return fee, asset, a.cash.GreaterThanOrEqual(a.held) && a.pos.GreaterThanOrEqual(a.units)
}

func (e *Engine) movement(at int64, kind, id, fillID, delta, reason string) {
	e.entries = append(e.entries, Movement{Time: at, Kind: kind, OrderID: id, FillID: fillID, Amount: delta, Reason: reason, Balance: e.Balance()})
}

// ApplyMark values a position during a quiet market. Marks alone never
// supply volume or cause execution callbacks.
func (e *Engine) ApplyMark(p market.Point) error {
	at := p.ReadyAt(market.Marks)
	value, ok := market.Decimal(p.Price)
	if !ok || !value.IsPositive() || e.halted != "" || e.r.market.Model != "future" || at < e.at {
		return fmt.Errorf("invalid mark event")
	}
	e.activate(at)
	e.at, e.mark = at, value
	e.checkMaintenance()
	e.sample("mark", p.Sequence, "", "")
	return nil
}

// ApplyFunding debits longs at a positive realized rate using the last
// published mark. No estimate of the next funding rate enters the book.
func (e *Engine) ApplyFunding(at int64, rate, mark string) error {
	if e.halted != "" || e.r.market.Category != "perpetual" || at <= e.lastFunding || at < e.at {
		return fmt.Errorf("unexpected funding event")
	}
	x, ok := market.Decimal(rate)
	price, valid := market.Decimal(mark)
	if !ok || !valid || !price.IsPositive() {
		return fmt.Errorf("invalid funding rate or mark")
	}
	e.activate(at)
	e.at, e.lastFunding, e.mark = at, at, price
	delta := e.r.value(e.wallet.pos, price).Mul(x).Neg()
	e.wallet.cash = e.wallet.cash.Add(delta)
	e.wallet.funding = e.wallet.funding.Add(delta)
	e.movement(at, "funding", "", "", amount(delta), "")
	e.checkMaintenance()
	e.sample("funding", at, "", "")
	return nil
}

// Settle cancels all remaining orders and cash settles only at the
// instrument's actual expiry, using a final (not estimated) exchange index.
func (e *Engine) Settle(at int64, index string) error {
	if at != e.r.market.Expires || at <= 0 || at < e.at || e.halted != "" || e.r.market.Category != "future" && e.r.market.Category != "option" {
		return fmt.Errorf("unexpected settlement")
	}
	price, ok := market.Decimal(index)
	if !ok || !price.IsPositive() {
		return fmt.Errorf("invalid settlement index")
	}
	e.activate(at - 1)
	e.at = at
	e.CancelAll(at, "contract_expired")
	pos := e.wallet.pos
	delta, fee := zero, zero
	kind := "expired_flat"
	if !pos.IsZero() {
		if e.r.market.Model == "longOption" {
			strike, _ := market.Decimal(e.r.market.Strike)
			intrinsic := price.Sub(strike)
			if e.r.market.Option == "P" {
				intrinsic = intrinsic.Neg()
			}
			// Coin-settled European long option: cash payoff, not the underlying.
			payoff := div(maximum(zero, intrinsic), price)
			delta = e.r.value(pos, payoff)
			fee = e.r.exerciseFee(pos, payoff)
			// Classify before rounding the settlement currency. A positive
			// intrinsic value can be below the 24-place cash precision.
			kind = "exercise"
			if !intrinsic.IsPositive() {
				kind = "expired_otm"
			}
		} else {
			kind = "delivery"
			delta = e.r.gain(pos, e.wallet.basis, e.r.value(pos.Abs(), price))
			fee = e.r.fee(pos.Abs(), price, e.r.settlement)
		}
	}
	e.wallet.cash = e.wallet.cash.Add(delta).Sub(fee)
	e.wallet.fees = e.wallet.fees.Add(fee)
	e.wallet.pos, e.wallet.entry, e.wallet.basis = zero, zero, zero
	e.halted = "settled"
	e.movement(at, kind, "", "", amount(delta.Sub(fee)), "")
	e.sample("settlement", at, "", "")
	return nil
}

// This isolated collateral model stops at the observed maintenance
// threshold. It does not invent an execution price or an insurance payout.
func (e *Engine) checkMaintenance() {
	if e.r.market.Model != "future" || (e.wallet.pos.IsZero() && e.wallet.cash.IsPositive()) || e.halted != "" {
		return
	}
	equity, _, _, need := e.wallet.valuation(e.r, e.mark)
	if e.r.cashSign(equity, need) <= 0 {
		e.halted = "maintenance_breach"
		e.CancelAll(e.at, e.halted)
		e.movement(e.at, "halt", "", "", "", e.halted)
	}
}
