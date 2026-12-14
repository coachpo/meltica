package simulation

import "github.com/coachpo/meltica/internal/domain/market"

// averageWindow is causal. It cannot consult the execution print before
// accepting the order. Candle inputs contribute their close and volume;
// incomplete warm-up and an unavailable venue reference are estimates.
type averageWindow struct {
	window       int64
	rows         []weighted
	value, units dec
}
type weighted struct {
	time         int64
	value, units dec
}

func (a *averageWindow) prune(at int64) {
	for len(a.rows) > 0 && a.rows[0].time <= at-a.window {
		row := a.rows[0]
		a.value = a.value.Sub(row.value)
		a.units = a.units.Sub(row.units)
		a.rows = a.rows[1:]
	}
}
func (a *averageWindow) observe(at int64, price, qty dec) {
	if a.window == 0 {
		return
	}
	a.prune(at)
	if qty.IsZero() {
		return
	}
	value := price.Mul(qty)
	a.value = a.value.Add(value)
	a.units = a.units.Add(qty)
	a.rows = append(a.rows, weighted{time: at, value: value, units: qty})
}
func (a *averageWindow) reference(at int64, last dec) dec {
	a.prune(at)
	if a.units.IsZero() {
		return last
	}
	return div(a.value, a.units)
}

func (e *Engine) filters(o *ticket, reserve dec) string {
	r := e.r
	i := r.market
	if i.MaxOrders > 0 {
		working := 0
		for _, t := range e.open {
			if t.open() && t.Accepted > 0 {
				working++
			}
		}
		if working >= i.MaxOrders {
			return "too_many_orders"
		}
	}
	if o.Type != "MARKET" {
		avg := e.bands.reference(o.Due, e.price)
		lower, upper := r.bidLower, r.bidUpper
		if o.Side == "SELL" {
			lower, upper = r.askLower, r.askUpper
		}
		if !within(o.limit, avg.Mul(lower), avg.Mul(upper)) {
			return "price_band"
		}
	}
	minValue, maxValue := r.minValue, r.maxValue
	px := reserve
	if o.Type == "MARKET" && i.Venue == market.Binance {
		minValue, maxValue = r.minMarketValue, r.maxMarketValue
		px = e.notional.reference(o.Due, e.price)
	}
	value := r.value(o.size, px)
	if !within(value, minValue, maxValue) {
		return "invalid_notional"
	}
	if i.Venue != market.OKX {
		return ""
	}
	// maxMktSz for OKX spot is denominated in USDT, not base units.
	if o.Type == "MARKET" && i.Quote == "USDT" && r.usdtLimit.IsPositive() && value.GreaterThan(r.usdtLimit) {
		return "invalid_notional"
	}
	// For USD caps, only apply comparable terms. Use nominal parity for
	// USDT as a scenario assumption, never a made-up FX rate for other assets.
	capUSD := r.limitAmount
	if o.Type == "MARKET" {
		capUSD = r.marketAmount
	}
	if !capUSD.IsPositive() || i.Model == "longOption" || i.Quote != "USD" && i.Quote != "USDT" {
		return ""
	}
	if i.Model == "future" && i.ContractType == "inverse" {
		value = o.size.Mul(r.unit)
	}
	if value.GreaterThan(capUSD) {
		return "invalid_notional"
	}
	return ""
}
