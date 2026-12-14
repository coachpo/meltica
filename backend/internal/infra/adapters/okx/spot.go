package okx

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/spot"
	"github.com/coachpo/meltica/internal/infra/adapters/shared"
	"github.com/coachpo/meltica/internal/infra/marketwire"
	"github.com/shopspring/decimal"
)

var _ spot.Venue = (*Provider)(nil)

func (p *Provider) accountClient() *wallet {
	return &wallet{cfg: p.opts.Config, base: p.opts.privateMeta.apiBaseURL, now: p.clock, client: p.client}
}

// AccountOwner retrieves only the identity needed to check an old order.
func (p *Provider) AccountOwner(ctx context.Context) (string, error) {
	if !p.hasTradingCredentials() {
		return "", spot.ErrAccount
	}
	info, err := p.accountClient().Inspect(ctx)
	if err != nil {
		return "", spot.ErrAccount
	}
	return funds.OwnerKey(info.Venue, info.UID), nil
}

// Identify verifies trading permission without requiring a transfer grant.
func (p *Provider) Identify(ctx context.Context) (spot.Account, error) {
	var a spot.Account
	if !p.hasTradingCredentials() {
		return a, spot.ErrAccount
	}
	info, err := p.accountClient().Inspect(ctx)
	if err != nil || (info.Mode != "spot" && info.Mode != "futures") || info.SpotPermission != funds.Conditional {
		return a, spot.ErrAccount
	}
	a.Owner, a.Wallet = funds.OwnerKey(info.Venue, info.UID), funds.Trading
	return a, nil
}

func (order orderUpdateEvent) report() (schema.ExecReportPayload, bool) {
	var out schema.ExecReportPayload
	if order.Mode != "cash" || order.OrdType == "market" && order.Target != "base_ccy" || order.Quote != "" && !strings.HasSuffix(order.InstID, "-"+order.Quote) || order.AccFillSz == "" {
		return out, false
	}
	switch order.Side {
	case "buy":
		out.Side = schema.TradeSideBuy
	case "sell":
		out.Side = schema.TradeSideSell
	default:
		return out, false
	}
	out.ExchangeOrderID, out.ClientOrderID = strings.TrimSpace(order.OrdID), strings.TrimSpace(order.ClOrdID)
	out.OrderType, out.State = mapOrderType(order.OrdType), mapOrderState(order.State)
	out.Price, out.Quantity = strings.TrimSpace(order.Px), strings.TrimSpace(order.Sz)
	out.FilledQuantity, out.AvgFillPrice = strings.TrimSpace(order.AccFillSz), strings.TrimSpace(order.AvgPx)
	out.Timestamp = parseMilliTimestamp(order.UTime)
	// OKX reports a paid fee as a negative cash flow. The ledger records
	// cost as positive and a maker rebate as negative.
	if fee, err := decimal.NewFromString(order.LastFee); err == nil && order.FeeCurrency != "" && order.LastSize != "" {
		out.LastQuantity = order.LastSize
		out.CommissionAmount, out.CommissionAsset = fee.Neg().String(), order.FeeCurrency
	}
	return out, out.OrderType != "" && out.State != "" && out.ExchangeOrderID != "" && out.ClientOrderID != "" && out.Timestamp.UnixMilli() > 0
}

// LookupSpot never guesses a match for a missing ID or converts quote-sized
// market orders from another client into base quantities.
func (p *Provider) LookupSpot(ctx context.Context, prior orderstore.Reservation) (schema.ExecReportPayload, error) {
	var r schema.ExecReportPayload
	id := prior.Symbol
	if meta, ok := p.metaForInstrument(prior.Symbol); ok {
		id = meta.instID
	}
	var rows []orderUpdateEvent
	params := url.Values{"instId": {id}}
	if prior.ExternalReference != "" {
		params.Set("ordId", prior.ExternalReference)
	} else {
		params.Set("clOrdId", prior.ClientOrderID)
	}
	_, err := p.accountClient().call(ctx, http.MethodGet, "/trade/order", params, nil, &rows)
	if err != nil || len(rows) != 1 {
		return r, spot.ErrUnresolved
	}
	v := rows[0]
	if v.InstID != id || v.ClOrdID != prior.ClientOrderID || prior.ExternalReference != "" && v.OrdID != prior.ExternalReference {
		return r, spot.ErrUnresolved
	}
	r, ok := v.report()
	if !ok {
		return r, spot.ErrUnresolved
	}
	return r, nil
}

func (p *Provider) instrumentTerms(ctx context.Context, req schema.OrderRequest) (marketwire.OKXInstrument, error) {
	var empty marketwire.OKXInstrument
	meta, ok := p.metaForInstrument(req.Symbol)
	if !ok {
		return empty, spot.ErrRules
	}
	var rows []marketwire.OKXInstrument
	params := url.Values{"instId": {meta.instID}, "instType": {"SPOT"}}
	_, err := p.accountClient().call(ctx, http.MethodGet, "/account/instruments", params, nil, &rows)
	if err != nil || len(rows) != 1 {
		return empty, spot.ErrRules
	}
	v := rows[0]
	if v.ID != meta.instID || v.Type != "SPOT" || v.State != "live" || v.Base == "" || v.Quote == "" || v.Base+"-"+v.Quote != req.Symbol || !slices.Contains(v.TradeQuotes, v.Quote) {
		return empty, fmt.Errorf("okx: instrument or quote currency not available for cash trading")
	}
	now := p.clock().UnixMilli()
	for _, field := range []string{v.Listing, v.Open} {
		if field == "" {
			continue
		}
		n, err := strconv.ParseInt(field, 10, 64)
		if err != nil || n > now {
			return empty, fmt.Errorf("okx: continuous trading not open")
		}
	}
	if v.Expiry != "" {
		n, err := strconv.ParseInt(v.Expiry, 10, 64)
		if err != nil || now >= n {
			return empty, fmt.Errorf("okx: instrument delisted")
		}
	}
	return v, nil
}

func (p *Provider) cashAvailable(ctx context.Context, instrument, quote, asset string, side schema.TradeSide) (decimal.Decimal, error) {
	w := p.accountClient()
	var cash []accountDetail
	if _, err := w.call(ctx, http.MethodGet, "/account/balance", url.Values{"ccy": {asset}}, nil, &cash); err != nil || len(cash) != 1 || len(cash[0].Details) != 1 || cash[0].Details[0].Ccy != asset {
		return decimal.Zero, spot.ErrBalance
	}
	balance, ok := funds.Amount(cash[0].Details[0].CashBal)
	available, valid := funds.Amount(cash[0].Details[0].AvailBal)
	if !ok || !valid {
		return decimal.Zero, spot.ErrBalance
	}
	var rows []struct {
		ID   string `json:"instId"`
		Buy  string `json:"availBuy"`
		Sell string `json:"availSell"`
	}
	params := url.Values{"instId": {instrument}, "tdMode": {"cash"}, "tradeQuoteCcy": {quote}}
	_, err := w.call(ctx, http.MethodGet, "/account/max-avail-size", params, nil, &rows)
	if err != nil || len(rows) != 1 || rows[0].ID != instrument {
		return decimal.Zero, spot.ErrBalance
	}
	value := rows[0].Buy
	if side == schema.TradeSideSell {
		value = rows[0].Sell
	}
	n, ok := funds.Amount(value)
	if !ok {
		return decimal.Zero, spot.ErrBalance
	}
	return decimal.Min(balance, available, n), nil
}

// Assess checks the account's own listed instrument and cash-mode
// allowance. availBuy is quote currency and availSell is base currency.
func (p *Provider) Assess(ctx context.Context, account spot.Account, req schema.OrderRequest) (spot.Assessment, error) {
	var out spot.Assessment
	qty, price, err := shared.SpotAmounts(req)
	if err != nil {
		return out, fmt.Errorf("okx: %w", err)
	}
	v, err := p.instrumentTerms(ctx, req)
	if err != nil {
		return out, err
	}
	step, a := funds.Amount(v.Step)
	minimum, b := funds.Amount(v.Minimum)
	if !a || !b || !step.IsPositive() || !minimum.IsPositive() || qty.LessThan(minimum) || !qty.Mod(step).IsZero() {
		return out, fmt.Errorf("okx: lotSz or minSz constraint not satisfied")
	}
	market := req.OrderType == schema.OrderTypeMarket
	amount := qty.Mul(price)
	if market {
		amount, out.QuoteAt, err = p.sweep(ctx, v.ID, req.Side, qty)
		if err != nil {
			return out, err
		}
		out.Valuation = amount.DivRound(qty, 36)
	} else {
		tick, t := funds.Amount(v.Tick)
		maximum, m := funds.Amount(v.MaxLimit)
		if !t || !m || !tick.IsPositive() || !price.Mod(tick).IsZero() || qty.GreaterThan(maximum) {
			return out, fmt.Errorf("okx: tickSz or maxLmtSz constraint not satisfied")
		}
		out.QuoteAt, err = p.checkPrice(ctx, v.ID, req.Side, price)
		if err != nil {
			return out, err
		}
	}
	out.QuoteAt, err = p.amountBounds(ctx, v, market, amount, out.QuoteAt)
	if err != nil {
		return out, err
	}
	out.Asset, out.Required = v.Base, qty
	if req.Side == schema.TradeSideBuy {
		out.Asset, out.Required = v.Quote, amount
		if market {
			// The documented OKX market-order quote freeze is additional
			// buying power, not a fee added to the order notional.
			out.Required = amount.Mul(decimal.New(105, -2))
		}
	}
	current, err := p.Identify(ctx)
	if err != nil || current != account {
		return out, spot.ErrAccount
	}
	out.BalanceAt = p.clock()
	out.Available, err = p.cashAvailable(ctx, v.ID, v.Quote, out.Asset, req.Side)
	return out, err
}
