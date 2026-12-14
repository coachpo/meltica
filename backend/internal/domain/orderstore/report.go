package orderstore

import (
	"errors"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/schema"
)

// ErrVenueIdentity means the same account has already bound the
// venue order ID on this instrument to a different local order.
var ErrVenueIdentity = errors.New("venue order ID already belongs to another order")

// Accepts checks the immutable order terms and cumulative state, for
// private WebSockets, REST acknowledgements, reads and outbox redelivery.
// Callers must also match provider, symbol and client ID at lookup.
func (o Progress) Accepts(r schema.ExecReportPayload) bool {
	if r.ExchangeOrderID == "" || o.ExternalReference != "" && r.ExchangeOrderID != o.ExternalReference ||
		!strings.EqualFold(string(r.Side), o.Side) || !strings.EqualFold(string(r.OrderType), o.Type) ||
		!funds.SameAmount(r.Quantity, o.Quantity) || r.Timestamp.UnixMilli() <= 0 {
		return false
	}
	if r.OrderType == schema.OrderTypeLimit && o.Price != "" && !funds.SameAmount(o.Price, r.Price) {
		return false
	}
	if !validCommission(r) || len(r.Matches) > 0 && !matchesTotal(r) {
		return false
	}
	if r.FilledQuantity == "" {
		return r.State == schema.ExecReportStateCANCELLED || r.State == schema.ExecReportStateEXPIRED || r.State == schema.ExecReportStateREJECTED
	}
	total, ok := funds.Amount(r.FilledQuantity)
	qty, _ := funds.Amount(o.Quantity)
	if !ok || total.GreaterThan(qty) {
		return false
	}
	if total.IsPositive() {
		avg, valid := funds.Amount(r.AvgFillPrice)
		if !valid || !avg.IsPositive() {
			return false
		}
	}
	switch r.State {
	case schema.ExecReportStateACK, schema.ExecReportStateREJECTED:
		return total.IsZero()
	case schema.ExecReportStatePARTIAL:
		return total.IsPositive() && total.LessThan(qty)
	case schema.ExecReportStateFILLED:
		return total.Equal(qty)
	case schema.ExecReportStateCANCELLED, schema.ExecReportStateEXPIRED:
		return true
	default:
		return false
	}
}

// NEW and cancellation messages may carry a zero fee and no asset.
func validCommission(r schema.ExecReportPayload) bool {
	var last decimal.Decimal
	var ok bool
	total, _ := funds.Amount(r.FilledQuantity)
	if r.LastQuantity != "" {
		last, ok = funds.Amount(r.LastQuantity)
		if !ok || last.GreaterThan(total) {
			return false
		}
	}
	if r.CommissionAmount == "" {
		return true
	}
	fee, ok := funds.Amount(strings.TrimPrefix(r.CommissionAmount, "-"))
	return ok && (fee.IsZero() || total.IsPositive() && strings.TrimSpace(r.CommissionAsset) != "" && (r.LastQuantity == "" || last.IsPositive()))
}

func matchesTotal(r schema.ExecReportPayload) bool {
	var total, value decimal.Decimal
	seen := make(map[string]bool, len(r.Matches))
	for _, match := range r.Matches {
		if match.TradeID != "" {
			if seen[match.TradeID] {
				return false
			}
			seen[match.TradeID] = true
		}
		q, qty := funds.Amount(match.Quantity)
		p, px := funds.Amount(match.Price)
		if !qty || !px || !q.IsPositive() || !p.IsPositive() {
			return false
		}
		if _, fee := funds.Amount(strings.TrimPrefix(match.Fee, "-")); match.Fee != "" && (!fee || match.FeeAsset == "") {
			return false
		}
		total = total.Add(q)
		value = value.Add(q.Mul(p))
	}
	return funds.SameAmount(total.String(), r.FilledQuantity) && funds.SameAmount(value.DivRound(total, 36).String(), r.AvgFillPrice)
}
