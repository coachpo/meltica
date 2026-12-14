package shared

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/spot"
	json "github.com/goccy/go-json"
	"github.com/shopspring/decimal"
)

// MarketRead performs one unsigned read against a fixed exchange origin.
// The response and any transport details must stay inside the adapter.
func MarketRead(ctx context.Context, client *http.Client, endpoint string, params url.Values, out any) error {
	req, err := AccountRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return spot.ErrRules
	}
	req.URL.RawQuery = params.Encode()
	status, body, err := PrivateResponse(client.Do(req))
	if err != nil || status != http.StatusOK || json.Unmarshal(body, out) != nil {
		return spot.ErrRules
	}
	return nil
}

// PriceTime keeps the oldest price observation used by this decision.
func PriceTime(current, next time.Time) time.Time {
	if current.IsZero() || next.Before(current) {
		return next
	}
	return current
}

// SweepCost values one base quantity over visible depth. Insufficient
// depth is unknown, not an invitation to extrapolate top-of-book prices.
func SweepCost(side schema.TradeSide, qty decimal.Decimal, bids, asks [][]string) (decimal.Decimal, error) {
	if len(asks) == 0 || len(bids) == 0 || len(asks[0]) < 2 || len(bids[0]) < 2 || !qty.IsPositive() {
		return decimal.Zero, spot.ErrQuote
	}
	bid, b := funds.Amount(bids[0][0])
	ask, a := funds.Amount(asks[0][0])
	if !a || !b || !bid.IsPositive() || !bid.LessThan(ask) {
		return decimal.Zero, spot.ErrQuote
	}
	levels := asks
	if side == schema.TradeSideSell {
		levels = bids
	} else if side != schema.TradeSideBuy {
		return decimal.Zero, spot.ErrQuote
	}
	var last, cost decimal.Decimal
	for _, level := range levels {
		if len(level) < 2 {
			return decimal.Zero, spot.ErrQuote
		}
		px, p := funds.Amount(level[0])
		amount, q := funds.Amount(level[1])
		if !p || !q || !px.IsPositive() || !amount.IsPositive() {
			return decimal.Zero, spot.ErrQuote
		}
		if last.IsPositive() && (side == schema.TradeSideBuy && !px.GreaterThan(last) || side == schema.TradeSideSell && !px.LessThan(last)) {
			return decimal.Zero, spot.ErrQuote
		}
		take := decimal.Min(qty, amount)
		cost = cost.Add(take.Mul(px))
		qty = qty.Sub(take)
		if qty.IsZero() {
			return cost, nil
		}
		last = px
	}
	return decimal.Zero, spot.ErrQuote
}

// SpotAmounts rejects unsupported order shapes without changing a caller's
// units, rounding a value or silently replacing the requested time in force.
func SpotAmounts(req schema.OrderRequest) (decimal.Decimal, decimal.Decimal, error) {
	qty, ok := funds.Amount(req.Quantity)
	if !ok || !qty.IsPositive() || req.Side != schema.TradeSideBuy && req.Side != schema.TradeSideSell {
		return decimal.Zero, decimal.Zero, fmt.Errorf("positive base quantity and trade side required")
	}
	if req.OrderType == schema.OrderTypeMarket && req.Price == nil && req.TIF == "" {
		return qty, decimal.Zero, nil
	}
	if req.OrderType == schema.OrderTypeLimit && req.Price != nil && req.TIF == "GTC" {
		price, ok := funds.Amount(*req.Price)
		if ok && price.IsPositive() {
			return qty, price, nil
		}
	}
	return decimal.Zero, decimal.Zero, fmt.Errorf("only market or priced GTC limit orders supported")
}
