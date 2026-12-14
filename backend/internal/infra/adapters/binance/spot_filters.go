package binance

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	json "github.com/goccy/go-json"
	"github.com/shopspring/decimal"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/spot"
	"github.com/coachpo/meltica/internal/infra/adapters/shared"
	"github.com/coachpo/meltica/internal/infra/marketwire"
)

func (r *spotReview) values(ctx context.Context, p *Provider, filters []marketwire.BinanceFilter) error {
	market := r.req.OrderType == schema.OrderTypeMarket
	symbol := url.Values{"symbol": {r.symbol.Symbol}}
	// The venue-defined reference takes precedence over a VWAP window.
	// Fallback is permitted only for an explicitly null or never-set value.
	r.refs = make(map[int]decimal.Decimal)
	for _, f := range filters {
		if !market && (f.Type == "PERCENT_PRICE" || f.Type == "PERCENT_PRICE_BY_SIDE") ||
			market && (f.Type == "NOTIONAL" || f.Type == "MIN_NOTIONAL") {
			if f.Minutes == nil || *f.Minutes < 0 {
				return spot.ErrRules
			}
			r.refs[*f.Minutes] = decimal.Zero
		}
	}
	var v decimal.Decimal
	var at time.Time
	if len(r.refs) > 0 || market {
		var err error
		v, at, err = p.reference(ctx, symbol)
		if err != nil {
			return err
		}
	}
	if market {
		var book depthSnapshotResponse
		r.assessment.QuoteAt = p.clock()
		params := url.Values{"symbol": {r.symbol.Symbol}, "limit": {"100"}}
		if err := shared.MarketRead(ctx, p.client, p.opts.depthEndpoint(), params, &book); err != nil || book.LastUpdateID <= 0 {
			return spot.ErrQuote
		}
		if v.IsPositive() {
			r.assessment.QuoteAt = shared.PriceTime(r.assessment.QuoteAt, at)
			if err := r.limitExecution(ctx, p, symbol, v, &book); err != nil {
				return err
			}
		}
		cost, err := shared.SweepCost(r.req.Side, r.qty, book.Bids, book.Asks)
		if err != nil {
			return spot.ErrQuote
		}
		r.cost = cost
		r.assessment.Valuation = cost.DivRound(r.qty, 36)
	} else {
		r.cost = r.qty.Mul(r.price)
	}

	for minutes := range r.refs {
		price, observed := v, at
		if !price.IsPositive() {
			var err error
			price, observed, err = p.fallbackReference(ctx, symbol, minutes)
			if err != nil {
				return err
			}
		}
		r.refs[minutes] = price
		r.assessment.QuoteAt = shared.PriceTime(r.assessment.QuoteAt, observed)
	}
	return nil
}

func (p *Provider) reference(ctx context.Context, params url.Values) (decimal.Decimal, time.Time, error) {
	var at time.Time
	req, err := shared.AccountRequest(ctx, http.MethodGet, p.opts.restEndpoint("/api/v3/referencePrice"), nil)
	if err != nil {
		return decimal.Zero, at, spot.ErrQuote
	}
	req.URL.RawQuery = params.Encode()
	status, body, err := shared.PrivateResponse(p.client.Do(req))
	var result struct {
		Symbol    string          `json:"symbol"`
		Reference json.RawMessage `json:"referencePrice"`
		Timestamp int64           `json:"timestamp"`
		Code      int             `json:"code"`
	}
	if err != nil || json.Unmarshal(body, &result) != nil {
		return decimal.Zero, at, spot.ErrQuote
	}
	if status == http.StatusBadRequest && result.Code == -2043 {
		return decimal.Zero, at, nil
	}
	if status != http.StatusOK || result.Symbol != params.Get("symbol") {
		return decimal.Zero, at, spot.ErrQuote
	}
	if string(result.Reference) == "null" {
		return decimal.Zero, at, nil
	}
	var raw string
	if json.Unmarshal(result.Reference, &raw) != nil || result.Timestamp <= 0 {
		return decimal.Zero, at, spot.ErrQuote
	}
	px, ok := funds.Amount(raw)
	if !ok || !px.IsPositive() {
		return decimal.Zero, at, spot.ErrQuote
	}
	return px, time.UnixMilli(result.Timestamp), nil
}

func (p *Provider) fallbackReference(ctx context.Context, params url.Values, minutes int) (decimal.Decimal, time.Time, error) {
	var out struct {
		Mins   *int   `json:"mins"`
		Price  string `json:"price"`
		Symbol string `json:"symbol"`
		Close  int64  `json:"closeTime"`
	}
	path, at := "/api/v3/avgPrice", p.clock()
	if minutes == 0 {
		path = "/api/v3/ticker/price"
	}
	if err := shared.MarketRead(ctx, p.client, p.opts.restEndpoint(path), params, &out); err != nil {
		return decimal.Zero, at, spot.ErrQuote
	}
	if minutes == 0 {
		if out.Symbol != params.Get("symbol") {
			return decimal.Zero, at, spot.ErrQuote
		}
	} else {
		if out.Mins == nil || *out.Mins != minutes || out.Close <= 0 {
			return decimal.Zero, at, spot.ErrQuote
		}
		at = time.UnixMilli(out.Close)
	}
	px, ok := funds.Amount(out.Price)
	if !ok || !px.IsPositive() {
		return decimal.Zero, at, spot.ErrQuote
	}
	return px, at, nil
}

func intervalOK(n decimal.Decimal, low, high, step string) bool {
	lowerBound, a := funds.Amount(low)
	upperBound, b := funds.Amount(high)
	tick, c := funds.Amount(step)
	return a && b && c && n.GreaterThanOrEqual(lowerBound) && (upperBound.IsZero() || n.LessThanOrEqual(upperBound)) &&
		(tick.IsZero() || n.Mod(tick).IsZero())
}

func (r *spotReview) notional(f marketwire.BinanceFilter) bool {
	amount := r.cost
	lowerBound, ok := funds.Amount(f.MinNotional)
	if !ok {
		return false
	}
	var upperBound decimal.Decimal
	if f.Type == "NOTIONAL" {
		upperBound, ok = funds.Amount(f.MaxNotional)
		if !ok || !upperBound.IsPositive() {
			return false
		}
	}
	if r.req.OrderType == schema.OrderTypeMarket {
		if f.Minutes == nil || !r.refs[*f.Minutes].IsPositive() {
			return false
		}
		amount = r.qty.Mul(r.refs[*f.Minutes])
		apply := f.ToMarket
		if f.Type == "NOTIONAL" {
			apply = f.MinToMarket
			if f.MaxToMarket == nil {
				return false
			}
			if !*f.MaxToMarket {
				upperBound = decimal.Zero
			}
		}
		if apply == nil {
			return false
		}
		if !*apply {
			lowerBound = decimal.Zero
		}
	}
	return amount.GreaterThanOrEqual(lowerBound) && (upperBound.IsZero() || amount.LessThanOrEqual(upperBound))
}

func (r *spotReview) withinBand(f marketwire.BinanceFilter) bool {
	upper, lower := f.Upper, f.Lower
	if f.Type == "PERCENT_PRICE_BY_SIDE" {
		upper, lower = f.AskUpper, f.AskLower
		if r.req.Side == schema.TradeSideBuy {
			upper, lower = f.BidUpper, f.BidLower
		}
	}
	up, a := funds.Amount(upper)
	down, b := funds.Amount(lower)
	if !a || !b || !up.IsPositive() || f.Minutes == nil {
		return false
	}
	center := r.refs[*f.Minutes]
	return center.IsPositive() && r.price.LessThanOrEqual(center.Mul(up)) && r.price.GreaterThanOrEqual(center.Mul(down))
}

func (r *spotReview) withinPosition(limit string) bool {
	upperBound, ok := funds.Amount(limit)
	if !ok || !upperBound.IsPositive() {
		return false
	}
	position := r.baseBalance.Add(r.qty)
	for _, o := range r.open {
		if o.Symbol != r.symbol.Symbol || o.Side != "BUY" {
			continue
		}
		qty, q := funds.Amount(o.OrigQty)
		done, d := funds.Amount(o.ExecutedQty)
		if !q || !d || done.GreaterThan(qty) {
			return false
		}
		position = position.Add(qty.Sub(done))
	}
	return position.LessThanOrEqual(upperBound)
}

func (r *spotReview) validate(filters []marketwire.BinanceFilter) error {
	market := r.req.OrderType == schema.OrderTypeMarket
	var lot, price bool
	for _, f := range filters {
		passed := true
		switch f.Type {
		case "LOT_SIZE", "MARKET_LOT_SIZE":
			lot = lot || f.Type == "LOT_SIZE"
			if market || f.Type == "LOT_SIZE" {
				maximum, valid := funds.Amount(f.Max)
				passed = valid && maximum.IsPositive() && intervalOK(r.qty, f.Min, f.Max, f.Step)
			}
		case "PRICE_FILTER":
			price = true
			passed = market || intervalOK(r.price, f.MinPrice, f.MaxPrice, f.Tick)
		case "PERCENT_PRICE", "PERCENT_PRICE_BY_SIDE":
			passed = market || r.withinBand(f)
		case "MIN_NOTIONAL", "NOTIONAL":
			passed = r.notional(f)
		case "MAX_NUM_ORDERS", "EXCHANGE_MAX_NUM_ORDERS":
			n := 0
			for _, o := range r.open {
				if f.Type == "EXCHANGE_MAX_NUM_ORDERS" || o.Symbol == r.symbol.Symbol {
					n++
				}
			}
			passed = n < f.MaxOrders
		case "MAX_POSITION":
			passed = r.req.Side != schema.TradeSideBuy || r.withinPosition(f.Position)
		case "MAX_ASSET":
			var raw string
			if json.Unmarshal(f.Limit, &raw) != nil {
				return spot.ErrRules
			}
			amount, ok := funds.Amount(raw)
			passed = ok && (f.Asset == r.symbol.BaseAsset && r.qty.LessThanOrEqual(amount) ||
				f.Asset == r.symbol.QuoteAsset && r.cost.LessThanOrEqual(amount))
		case "ICEBERG_PARTS", "MAX_NUM_ICEBERG_ORDERS", "MAX_NUM_ALGO_ORDERS", "MAX_NUM_ORDER_LISTS", "MAX_NUM_ORDER_AMENDS", "TRAILING_DELTA",
			"EXCHANGE_MAX_NUM_ICEBERG_ORDERS", "EXCHANGE_MAX_NUM_ALGO_ORDERS", "EXCHANGE_MAX_NUM_ORDER_LISTS":
			// Plain new MARKET and GTC LIMIT orders use none of these features.
		default:
			return spot.ErrRules
		}
		if !passed {
			return fmt.Errorf("binance %s constraint not satisfied", f.Type)
		}
	}
	if !lot || !market && !price {
		return spot.ErrRules
	}
	return nil
}

type executionRule struct {
	Type     string  `json:"ruleType"`
	BuyUp    *string `json:"bidLimitMultUp"`
	BuyDown  *string `json:"bidLimitMultDown"`
	SellUp   *string `json:"askLimitMultUp"`
	SellDown *string `json:"askLimitMultDown"`
}

// PRICE_RANGE limits matches, not posted limit prices. A taker expires
// at the first prohibited level; depth behind it is not executable.
func (r *spotReview) limitExecution(ctx context.Context, p *Provider, symbol url.Values, ref decimal.Decimal, book *depthSnapshotResponse) error {
	var out struct {
		Symbols []struct {
			ID    string          `json:"symbol"`
			Rules []executionRule `json:"rules"`
		} `json:"symbolRules"`
	}
	if err := shared.MarketRead(ctx, p.client, p.opts.restEndpoint("/api/v3/executionRules"), symbol, &out); err != nil || len(out.Symbols) != 1 || out.Symbols[0].ID != r.symbol.Symbol || out.Symbols[0].Rules == nil {
		return spot.ErrRules
	}
	for _, rule := range out.Symbols[0].Rules {
		if rule.Type != "PRICE_RANGE" {
			return spot.ErrRules
		}
		levels, up, down := &book.Asks, rule.BuyUp, rule.BuyDown
		if r.req.Side == schema.TradeSideSell {
			levels, up, down = &book.Bids, rule.SellUp, rule.SellDown
		}
		for i, level := range *levels {
			if len(level) < 2 {
				return spot.ErrQuote
			}
			px, ok := funds.Amount(level[0])
			if !ok {
				return spot.ErrQuote
			}
			if up != nil {
				n, ok := funds.Amount(*up)
				if !ok || !n.IsPositive() {
					return spot.ErrRules
				}
				if px.GreaterThan(n.Mul(ref)) {
					*levels = (*levels)[:i]
					break
				}
			}
			if down != nil {
				n, ok := funds.Amount(*down)
				if !ok {
					return spot.ErrRules
				}
				if px.LessThan(n.Mul(ref)) {
					*levels = (*levels)[:i]
					break
				}
			}
		}
	}
	return nil
}
