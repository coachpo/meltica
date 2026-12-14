package okx

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/shopspring/decimal"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/spot"
	"github.com/coachpo/meltica/internal/infra/adapters/shared"
	"github.com/coachpo/meltica/internal/infra/marketwire"
)

func publicRow[T any](ctx context.Context, p *Provider, path, id string, params url.Values) (T, error) {
	var out T
	var raw struct {
		Code string `json:"code"`
		Data []T    `json:"data"`
	}
	if params == nil {
		params = url.Values{}
	}
	params.Set("instId", id)
	err := shared.MarketRead(ctx, p.client, p.opts.privateMeta.apiBaseURL+"/api/v5"+path, params, &raw)
	if err != nil || raw.Code != "0" || len(raw.Data) != 1 {
		return out, spot.ErrQuote
	}
	return raw.Data[0], nil
}

type cashBook struct {
	Asks [][]string `json:"asks"`
	Bids [][]string `json:"bids"`
	TS   string     `json:"ts"`
}

func (p *Provider) sweep(ctx context.Context, id string, side schema.TradeSide, qty decimal.Decimal) (decimal.Decimal, time.Time, error) {
	book, err := publicRow[cashBook](ctx, p, "/market/books", id, url.Values{"sz": {"100"}})
	at := parseMilliTimestamp(book.TS)
	if err != nil || at.UnixMilli() <= 0 {
		return decimal.Zero, at, spot.ErrQuote
	}
	cost, err := shared.SweepCost(side, qty, book.Bids, book.Asks)
	if err != nil {
		return decimal.Zero, at, spot.ErrQuote
	}
	return cost, at, nil
}

type cashBand struct {
	ID      string `json:"instId"`
	Type    string `json:"instType"`
	Enabled *bool  `json:"enabled"`
	Buy     string `json:"buyLmt"`
	Sell    string `json:"sellLmt"`
	TS      string `json:"ts"`
}

func (p *Provider) checkPrice(ctx context.Context, id string, side schema.TradeSide, price decimal.Decimal) (time.Time, error) {
	v, err := publicRow[cashBand](ctx, p, "/public/price-limit", id, nil)
	at := parseMilliTimestamp(v.TS)
	// The shared spot/margin book can be labeled MARGIN by price-limit;
	// the authenticated instrument and the order itself must still be cash.
	if err != nil || v.ID != id || v.Type != "SPOT" && v.Type != "MARGIN" || v.Enabled == nil || at.UnixMilli() <= 0 {
		return at, spot.ErrRules
	}
	if !*v.Enabled {
		return at, nil
	}
	upper, a := funds.Amount(v.Buy)
	lower, b := funds.Amount(v.Sell)
	if !a || !b || !lower.IsPositive() || lower.GreaterThan(upper) {
		return at, spot.ErrRules
	}
	if side == schema.TradeSideBuy && price.GreaterThan(upper) || side == schema.TradeSideSell && price.LessThan(lower) {
		return at, fmt.Errorf("okx: limit price outside venue band")
	}
	return at, nil
}

type indexQuote struct {
	ID    string `json:"instId"`
	Index string `json:"idxPx"`
	TS    string `json:"ts"`
}

func (p *Provider) usdIndex(ctx context.Context, asset string, at time.Time) (decimal.Decimal, time.Time, error) {
	if asset == "USD" {
		return decimal.NewFromInt(1), at, nil
	}
	id := asset + "-USD"
	v, err := publicRow[indexQuote](ctx, p, "/market/index-tickers", id, nil)
	n, ok := funds.Amount(v.Index)
	ts := parseMilliTimestamp(v.TS)
	if err != nil || v.ID != id || !ok || !n.IsPositive() || ts.UnixMilli() <= 0 {
		return decimal.Zero, at, spot.ErrQuote
	}
	return n, shared.PriceTime(at, ts), nil
}

// USD order caps and the USDT quantity cap are not interchangeable. Use
// observed venue indices and cross-multiply rather than assume a peg.
func (p *Provider) amountBounds(ctx context.Context, v marketwire.OKXInstrument, market bool, amount decimal.Decimal, at time.Time) (time.Time, error) {
	quote, at, err := p.usdIndex(ctx, v.Quote, at)
	if err != nil {
		return at, err
	}
	usd := amount.Mul(quote)
	field := v.MaxLimitAmount
	if market {
		field = v.MaxMarketAmount
		usdt := quote
		if v.Quote != "USDT" {
			usdt, at, err = p.usdIndex(ctx, "USDT", at)
			if err != nil {
				return at, err
			}
		}
		size, ok := funds.Amount(v.MaxMarket)
		if !ok || usd.GreaterThan(size.Mul(usdt)) {
			return at, fmt.Errorf("okx: maxMktSz in USDT not satisfied")
		}
	}
	maximum, ok := funds.Amount(field)
	if !ok || usd.GreaterThan(maximum) {
		return at, fmt.Errorf("okx: USD amount limit not satisfied")
	}
	return at, nil
}
