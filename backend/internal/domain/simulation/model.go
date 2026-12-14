// Package simulation models one isolated market and one virtual account.
// No network, private credential, production provider or order store belongs
// here. Both historical and forward runs feed the same deterministic book.
package simulation

import (
	"fmt"
	"time"

	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/shopspring/decimal"
)

// Version changes whenever matching, valuation or scheduling semantics change.
const Version = "event-book/7"

// Parameters are explicit scenarios, not a claim about a user's fee tier,
// available collateral, queue position or end-to-end network latency.
type Parameters struct {
	Cash           string `json:"cash"`
	Base           string `json:"base"`
	MakerBPS       string `json:"makerBps"`
	TakerBPS       string `json:"takerBps"`
	HalfSpreadBPS  string `json:"halfSpreadBps"`
	SlippageBPS    string `json:"slippageBps"`
	Participation  string `json:"participationPct"`
	DataLatency    int64  `json:"dataLatencyMs"`
	OrderLatency   int64  `json:"orderLatencyMs"`
	MaxAge         int64  `json:"maxAgeMs"`
	Leverage       int    `json:"leverage"`
	MaintenanceBPS string `json:"maintenanceBps"`
	SettlementBPS  string `json:"settlementBps"`
}

// Intent uses base units on spot, contracts for derivatives, and native
// premiums for options. ExpireAt models a local cancel timer, not venue GTD.
type Intent struct {
	Side     string `json:"side"`
	Type     string `json:"type"`
	Quantity string `json:"quantity"`
	Price    string `json:"price,omitempty"`
	TIF      string `json:"tif,omitempty"`
	ExpireAt int64  `json:"expireAt,omitempty"`
}

// Order retains every submitted instruction, including local rejections.
type Order struct {
	Intent
	ID        string `json:"id"`
	Sent      int64  `json:"sent"`
	Due       int64  `json:"due"`
	Accepted  int64  `json:"accepted,omitempty"`
	Completed int64  `json:"completed,omitempty"`
	CancelAt  int64  `json:"cancelAt,omitempty"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	Filled    string `json:"filled"`
	Average   string `json:"average,omitempty"`
}

// Fill refers to exactly one order and one observation in its run.
type Fill struct {
	ID        string `json:"id"`
	OrderID   string `json:"orderId"`
	Time      int64  `json:"time"`
	Sequence  string `json:"sequence"`
	Side      string `json:"side"`
	Price     string `json:"price"`
	Quantity  string `json:"quantity"`
	Liquidity string `json:"liquidity"`
	Fee       string `json:"fee"`
	FeeAsset  string `json:"feeAsset"`
}

// Notice is a value copy at each transition. A fill later in the same
// observation must not retroactively change the earlier acknowledgement.
type Notice struct {
	At        int64
	Order     Order
	Remaining string
	Fill      *Fill
	Account   Balance

	FreeUnits string
}

// Balance is in the quote or settlement asset. Position and held units
// are in base units (spot) or contracts. Realized P&L is net of fees.
type Balance struct {
	Cash        string `json:"cash"`
	Free        string `json:"free"`
	Frozen      string `json:"frozen"`
	Position    string `json:"position"`
	HeldUnits   string `json:"heldUnits"`
	Entry       string `json:"entry"`
	Margin      string `json:"margin"`
	Maintenance string `json:"maintenance"`
	Equity      string `json:"equity"`
	PNL         string `json:"pnl"`
	Realized    string `json:"realized"`
	Unrealized  string `json:"unrealized"`
	Fees        string `json:"fees"`
	Funding     string `json:"funding"`
}

// Movement records account state immediately after an order transition,
// funding settlement or exercise. No account is inferred from a chart.
type Movement struct {
	Time    int64   `json:"time"`
	Kind    string  `json:"kind"`
	OrderID string  `json:"orderId,omitempty"`
	FillID  string  `json:"fillId,omitempty"`
	Amount  string  `json:"amount,omitempty"`
	Reason  string  `json:"reason,omitempty"`
	Balance Balance `json:"balance"`
}

// Sample aligns price, executed volume, position and net equity by
// availability timestamp and sequence, preserving equal-time events.
type Sample struct {
	Kind     string `json:"kind"`
	Time     int64  `json:"time"`
	Sequence string `json:"sequence"`
	Price    string `json:"price,omitempty"`
	Volume   string `json:"volume,omitempty"`
	Mark     string `json:"mark"`
	Equity   string `json:"equity"`
	Position string `json:"position"`
	PNL      string `json:"pnl"`
	Realized string `json:"realized"`
	Fees     string `json:"fees"`
	Funding  string `json:"funding"`
	Drawdown string `json:"drawdownPct"`
}

// Result is an immutable snapshot. The ledger contains no broker IDs.
type Result struct {
	Orders        []Order    `json:"orders"`
	Fills         []Fill     `json:"fills"`
	Account       []Movement `json:"account"`
	Curve         []Sample   `json:"curve"`
	Balance       Balance    `json:"balance"`
	Currency      string     `json:"currency"`
	InitialEquity string     `json:"initialEquity"`
	MaxDrawdown   string     `json:"maxDrawdownPct"`
	Halted        string     `json:"halted,omitempty"`
}

type dec = decimal.Decimal

var one = decimal.NewFromInt(1)
var zero = decimal.Zero

// Keep an extra input scale through recurring quotients. Only compare
// the aggregate collateral difference at the precision of market inputs;
// per-order rounding could deny a split order but admit the same total.
func ledgerDiv(value, denominator dec) dec {
	return value.DivRound(denominator, 2*market.DecimalPlaces)
}

func (r rules) cashSign(available, required dec) int {
	if r.market.Model != "future" {
		return available.Cmp(required)
	}
	return available.Sub(required).Round(market.DecimalPlaces).Sign()
}

func div(value, denominator dec) dec { return value.DivRound(denominator, 24) }
func minimum(a, b dec) dec           { return decimal.Min(a, b) }
func maximum(a, b dec) dec           { return decimal.Max(a, b) }

// Round only when digits would be discarded. Rescaling every number
// to 24 decimal places allocates a large integer just to trim its zeros.
func amount(x dec) string {
	if x.IsZero() {
		return "0"
	}
	if x.Exponent() < -24 {
		x = x.Round(24)
	}
	return x.String()
}

type rules struct {
	market                                                                            market.Instrument
	params                                                                            Parameters
	asset                                                                             string
	unit, tick, lot, minQty, maxQty, marketLot, marketMin, marketMax                  dec
	bidUpper, bidLower, askUpper, askLower, minMarketValue, maxMarketValue, usdtLimit dec
	minPrice, maxPrice, minValue, maxValue, limitAmount, marketAmount                 dec
	maker, taker, halfSpread, slip, participation, settlement, maintenance, leverage  dec
}

func makeRules(i market.Instrument, p Parameters) (rules, error) {
	var r rules
	r.market, r.params, r.asset = i, p, i.Settle
	if !i.Supports(market.Bars) || i.Key != i.Identity(i.NativeID) || i.NativeID == "" {
		return r, fmt.Errorf("instrument identity required")
	}
	switch i.Model {
	case "spot":
		if i.Category != "spot" || i.Base == "" || i.Quote == "" {
			return r, fmt.Errorf("invalid spot terms")
		}
		r.asset, r.unit = i.Quote, one
	case "future", "longOption":
		face, fok := market.Decimal(i.Face)
		multiplier, mok := market.Decimal(i.Multiplier)
		if (i.Category == "future" || i.Category == "option") && !i.HasSettlementTime() {
			return r, fmt.Errorf("incomplete derivative terms")
		}
		if i.Venue != market.OKX || r.asset == "" || !fok || !mok || !face.IsPositive() || !multiplier.IsPositive() || (i.ContractType != "linear" && i.ContractType != "inverse") {
			return r, fmt.Errorf("incomplete derivative terms")
		}
		r.unit = face.Mul(multiplier)
		if i.Model == "future" && (i.Category != "future" && i.Category != "perpetual" || i.Rule != "normal") {
			return r, fmt.Errorf("unsupported derivative settlement")
		}
		if i.Model == "longOption" {
			strike, ok := market.Decimal(i.Strike)
			if i.ContractType != "inverse" || i.Category != "option" || len(i.TickBands) == 0 || !ok || !strike.IsPositive() || i.Option != "C" && i.Option != "P" {
				return r, fmt.Errorf("unsupported option terms")
			}
		}
	default:
		return r, fmt.Errorf("market data only: execution model unavailable")
	}
	for _, pair := range []struct {
		raw string
		dst *dec
	}{
		{i.Tick, &r.tick}, {i.Step, &r.lot}, {i.Minimum, &r.minQty}, {i.Maximum, &r.maxQty},
		{i.MarketStep, &r.marketLot}, {i.MarketMinimum, &r.marketMin}, {i.MarketMaximum, &r.marketMax},
		{i.MinPrice, &r.minPrice}, {i.MaxPrice, &r.maxPrice}, {i.MinNotional, &r.minValue}, {i.MaxNotional, &r.maxValue},
		{i.MaxLimitUSD, &r.limitAmount}, {i.MaxMarketUSD, &r.marketAmount}, {i.MarketCapUSDT, &r.usdtLimit},
		{i.BidUpper, &r.bidUpper}, {i.BidLower, &r.bidLower}, {i.AskUpper, &r.askUpper}, {i.AskLower, &r.askLower}, {i.MinMarketNotional, &r.minMarketValue}, {i.MaxMarketNotional, &r.maxMarketValue},
	} {
		if pair.raw == "" {
			continue
		}
		x, ok := market.Decimal(pair.raw)
		if !ok || x.IsNegative() {
			return r, fmt.Errorf("invalid instrument constraint")
		}
		*pair.dst = x
	}
	if !r.tick.IsPositive() || !r.lot.IsPositive() || !r.minQty.IsPositive() {
		return r, fmt.Errorf("missing tick or lot constraints")
	}
	for _, pair := range []struct {
		name, raw string
		dst       *dec
	}{
		{"makerBps", p.MakerBPS, &r.maker}, {"takerBps", p.TakerBPS, &r.taker},
		{"halfSpreadBps", p.HalfSpreadBPS, &r.halfSpread}, {"slippageBps", p.SlippageBPS, &r.slip},
		{"settlementBps", p.SettlementBPS, &r.settlement}, {"maintenanceBps", p.MaintenanceBPS, &r.maintenance},
	} {
		x, ok := market.Decimal(pair.raw)
		if !ok || x.IsNegative() || x.GreaterThanOrEqual(decimal.NewFromInt(10000)) {
			return r, fmt.Errorf("%s must be nonnegative and below 10000", pair.name)
		}
		*pair.dst = x.Shift(-4)
	}
	if r.halfSpread.Add(r.slip).GreaterThanOrEqual(one) {
		return r, fmt.Errorf("spread plus slippage must be below 100 percent")
	}
	pct, ok := market.Decimal(p.Participation)
	if !ok || !pct.IsPositive() || pct.GreaterThan(decimal.NewFromInt(100)) {
		return r, fmt.Errorf("participation must be greater than 0 and at most 100 percent")
	}
	r.participation = pct.Shift(-2)
	if p.DataLatency < 0 || p.OrderLatency < 0 || p.MaxAge <= 0 || p.DataLatency > 86400000 || p.OrderLatency > 86400000 {
		return r, fmt.Errorf("invalid simulation latencies or stale threshold")
	}
	if p.Leverage <= 0 || p.Leverage > 100 || i.Model != "future" && p.Leverage != 1 {
		return r, fmt.Errorf("use 1x for spot and long options or 1–100x for futures")
	}
	r.leverage = decimal.NewFromInt(int64(p.Leverage))
	if i.Model == "future" && (!r.maintenance.IsPositive() || r.maintenance.Mul(r.leverage).GreaterThanOrEqual(one)) {
		return r, fmt.Errorf("maintenance margin must be positive and below initial margin")
	}
	return r, nil
}

func (r rules) priceStep(x dec) (dec, bool) {
	return market.PriceStep(r.tick, r.market.TickBands, x)
}

func (r rules) value(quantity, price dec) dec {
	units := quantity.Mul(r.unit)
	if r.market.Model == "future" && r.market.ContractType == "inverse" {
		return ledgerDiv(units, price)
	}
	return units.Mul(price)
}

// Both inputs are values of the same absolute number of units. Linear
// gains increase with value, inverse gains with a decrease in base value.
func (r rules) gain(position, basis, value dec) dec {
	if position.IsNegative() != (r.market.Model == "future" && r.market.ContractType == "inverse") {
		return basis.Sub(value)
	}
	return value.Sub(basis)
}

// The weighted price is a reported statistic, not the book's cost basis.
func (r rules) average(previous, oldQty, price, added dec) dec {
	if oldQty.IsZero() {
		return price
	}
	total := oldQty.Add(added)
	if r.market.Model == "future" && r.market.ContractType == "inverse" {
		return ledgerDiv(total.Mul(previous).Mul(price), oldQty.Mul(price).Add(added.Mul(previous)))
	}
	return ledgerDiv(previous.Mul(oldQty).Add(price.Mul(added)), total)
}

func (r rules) fee(quantity, price, rate dec) dec {
	if r.market.Model == "longOption" {
		return r.unit.Mul(quantity).Mul(minimum(rate, price.Mul(decimal.New(7, -2))))
	}
	return r.value(quantity, price).Mul(rate)
}

func (r rules) exerciseFee(size, payoff dec) dec {
	if time.UnixMilli(r.market.Expires).UTC().Weekday() != time.Friday {
		return zero
	}
	return r.fee(size, payoff, minimum(r.taker, decimal.New(2, -4)))
}
