package market

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
)

// DecimalPlaces is the maximum fractional scale of a market input.
const DecimalPlaces = 36

// Decimal parses a market input without a binary floating point conversion.
// Quotes and the execution model must agree on the accepted precision.
func Decimal(raw string) (decimal.Decimal, bool) {
	x, err := decimal.NewFromString(raw)
	if err != nil || x.Exponent() < -DecimalPlaces || x.Exponent() > DecimalPlaces || x.NumDigits() > 50 {
		return decimal.Zero, false
	}
	return x, true
}

// RoundDown returns the largest multiple of a positive step at or below
// the nonnegative price or quantity. It does not round the quotient first.
func RoundDown(x, step decimal.Decimal) decimal.Decimal {
	_, remainder := x.QuoRem(step, 0)
	return x.Sub(remainder)
}

// RoundUp returns the smallest multiple of a positive step at or above x.
func RoundUp(x, step decimal.Decimal) decimal.Decimal {
	y := RoundDown(x, step)
	if y.Equal(x) {
		return x
	}
	return y.Add(step)
}

func (b TickBand) terms() (low, high, step decimal.Decimal, valid bool) {
	low, lok := Decimal(b.Min)
	high, hok := Decimal(b.Max)
	step, sok := Decimal(b.Tick)
	return low, high, step, lok && hok && sok && step.IsPositive()
}

// PriceStep selects the increment in force at a specific price. A market
// with bands cannot use the catalog minimum outside its published ranges.
func PriceStep(fixed decimal.Decimal, bands []TickBand, price decimal.Decimal) (decimal.Decimal, bool) {
	if len(bands) == 0 {
		return fixed, fixed.IsPositive()
	}
	for _, band := range bands {
		low, high, step, ok := band.terms()
		if ok && price.GreaterThanOrEqual(low) && price.LessThan(high) {
			return step, true
		}
	}
	return decimal.Zero, false
}

// QuoteGrid is the public price grid and one coherent book, if requested.
// It carries no authority to submit an order.
type QuoteGrid struct {
	Tick     string
	Bands    []TickBand
	Bid, Ask string
}

// PricePair preserves the unrounded reference and the two outward prices.
// A side is empty if no strictly positive price is available in that direction.
type PricePair struct {
	Base string `json:"base"`
	Buy  string `json:"buy"`
	Sell string `json:"sell"`
}

func (q QuoteGrid) reference(raw string) (decimal.Decimal, error) {
	if raw != "mid" {
		base, ok := Decimal(raw)
		if !ok || !base.IsPositive() {
			return decimal.Zero, fmt.Errorf("positive decimal reference required")
		}
		return base, nil
	}
	bid, bok := Decimal(q.Bid)
	ask, aok := Decimal(q.Ask)
	if !bok || !aok || !bid.IsPositive() || ask.LessThan(bid) {
		return decimal.Zero, fmt.Errorf("current two-sided quote required")
	}
	return bid.Add(ask).Mul(decimal.New(5, -1)), nil
}

func quoteDistance(args []string) (decimal.Decimal, error) {
	if len(args) == 0 {
		return decimal.Zero, nil
	}
	if len(args) > 2 {
		return decimal.Zero, fmt.Errorf("expected a distance and optional level")
	}
	raw := strings.TrimSpace(args[0])
	var shift int32
	switch {
	case strings.HasSuffix(raw, "%"):
		raw, shift = strings.TrimSuffix(raw, "%"), -2
	case strings.HasSuffix(raw, "bps"):
		raw, shift = strings.TrimSuffix(raw, "bps"), -4
	default:
		return decimal.Zero, fmt.Errorf("quote distance must use %% or bps")
	}
	offset, ok := Decimal(raw)
	if !ok {
		return decimal.Zero, fmt.Errorf("invalid decimal quote distance")
	}
	if len(args) == 2 {
		level, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || level <= 0 {
			return decimal.Zero, fmt.Errorf("positive integer quote level required")
		}
		offset = offset.Mul(decimal.NewFromInt(level))
	}
	return offset.Shift(shift), nil
}

func (q QuoteGrid) outward(target, tick decimal.Decimal, up bool) string {
	if !target.IsPositive() {
		return ""
	}
	if len(q.Bands) == 0 {
		if up {
			return RoundUp(target, tick).String()
		}
		if target.LessThan(tick) {
			return ""
		}
		return RoundDown(target, tick).String()
	}
	// Rounding with the old tick first can skip the best outward price in
	// the next tier. Find the nearest admissible multiple in each [min,max).
	var best decimal.Decimal
	inside := false
	var previous decimal.Decimal
	for n, band := range q.Bands {
		low, high, step, ok := band.terms()
		if !ok || low.IsNegative() || !low.LessThan(high) || (n > 0 && low.LessThan(previous)) {
			return ""
		}
		previous = high
		inside = inside || target.GreaterThanOrEqual(low) && target.LessThan(high)
		var candidate decimal.Decimal
		if up {
			candidate = RoundUp(decimal.Max(low, target), step)
		} else {
			candidate = RoundDown(decimal.Min(high, target), step)
			if candidate.Equal(high) {
				candidate = candidate.Sub(step)
			}
		}
		if !candidate.IsPositive() || candidate.LessThan(low) || candidate.GreaterThanOrEqual(high) {
			continue
		}
		if best.IsZero() || up && candidate.LessThan(best) || !up && candidate.GreaterThan(best) {
			best = candidate
		}
	}
	if !inside || best.IsZero() {
		return ""
	}
	return best.String()
}

// Prices applies a percentage or basis-point distance to the exact reference
// before rounding. It neither places orders nor relaxes venue constraints.
func (q QuoteGrid) Prices(reference string, adjustments ...string) (PricePair, error) {
	var pair PricePair
	base, err := q.reference(reference)
	if err != nil {
		return pair, err
	}
	offset, err := quoteDistance(adjustments)
	if err != nil {
		return pair, err
	}
	return q.Around(base, offset)
}

// Around forms a pair using a signed fractional offset. It also builds the
// sandbox's provisional book for midpoint-based quotes.
func (q QuoteGrid) Around(base, offset decimal.Decimal) (PricePair, error) {
	var pair PricePair
	tick, ok := Decimal(q.Tick)
	if !ok || !tick.IsPositive() {
		return pair, fmt.Errorf("price increment unavailable")
	}
	if !base.IsPositive() {
		return pair, fmt.Errorf("positive decimal reference required")
	}
	delta := base.Mul(offset)
	pair.Base = base.String()
	pair.Buy = q.outward(base.Sub(delta), tick, false)
	pair.Sell = q.outward(base.Add(delta), tick, true)
	if pair.Buy == "" && pair.Sell == "" {
		return pair, fmt.Errorf("no valid outward price on this grid")
	}
	return pair, nil
}
