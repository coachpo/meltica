package orderstore

import (
	"maps"
	"slices"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/shopspring/decimal"
)

// MergeFills combines verified cumulative quantities and prices without
// mutating the preceding checkpoint. Each new trade must increase both
// quantity and total value. A FULL receipt also proves all its prefixes,
// so it cannot silently erase an earlier fill boundary. Matched trades
// must already have passed Progress.Accepts.
func MergeFills(known map[string]string, r schema.ExecReportPayload) (map[string]string, bool) {
	total, ok := funds.Amount(r.FilledQuantity)
	if !ok || !total.IsPositive() {
		return known, true
	}
	incoming := make(map[string]string, len(r.Matches)+1)
	if len(r.Matches) > 0 {
		var quantity, value decimal.Decimal
		for _, match := range r.Matches {
			q, _ := funds.Amount(match.Quantity)
			p, _ := funds.Amount(match.Price)
			quantity = quantity.Add(q)
			value = value.Add(q.Mul(p))
			incoming[quantity.String()] = value.DivRound(quantity, 36).String()
		}
		for size := range known {
			qty, _ := funds.Amount(size)
			if qty.LessThanOrEqual(total) && incoming[size] == "" {
				return nil, false
			}
		}
	}
	incoming[total.String()] = r.AvgFillPrice
	for size, prior := range known {
		if current, present := incoming[size]; present && !funds.SameAmount(current, prior) {
			return nil, false
		}
	}
	maps.Copy(incoming, known)
	type prefix struct{ qty, value decimal.Decimal }
	rows := make([]prefix, 0, len(incoming))
	for size, average := range incoming {
		q, qty := funds.Amount(size)
		p, price := funds.Amount(average)
		if !qty || !price || !q.IsPositive() || !p.IsPositive() {
			return nil, false
		}
		rows = append(rows, prefix{qty: q, value: p.Mul(q)})
	}
	slices.SortFunc(rows, func(a, b prefix) int { return a.qty.Cmp(b.qty) })
	for i := 1; i < len(rows); i++ {
		if !rows[i].value.GreaterThan(rows[i-1].value) {
			return nil, false
		}
	}
	return incoming, true
}
