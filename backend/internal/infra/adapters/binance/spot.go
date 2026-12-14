package binance

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/spot"
	"github.com/coachpo/meltica/internal/infra/adapters/shared"
	"github.com/coachpo/meltica/internal/infra/marketwire"
)

var _ spot.Venue = (*Provider)(nil)

func (p *Provider) signedRead(ctx context.Context, path string, params url.Values, out any) error {
	if !p.hasTradingCredentials() {
		return spot.ErrAccount
	}
	client := wallet{key: p.opts.Config.APIKey, secret: p.opts.Config.APISecret, client: p.client, now: p.clock, spot: nil}
	if params == nil {
		params = url.Values{}
	}
	params.Set("recvWindow", strconv.FormatInt(p.opts.recvWindowDuration().Milliseconds(), 10))
	if _, err := client.call(ctx, http.MethodGet, p.opts.restEndpoint(path), params, out); err != nil {
		return spot.ErrAccount
	}
	return nil
}

func (p *Provider) tradingAccount(ctx context.Context) (accountInfoResponse, string, error) {
	var a accountInfoResponse
	if err := p.signedRead(ctx, "/api/v3/account", nil, &a); err != nil || a.CanTrade == nil || !*a.CanTrade || a.AccountType != "SPOT" || len(a.Permissions) == 0 {
		return a, "", spot.ErrAccount
	}
	if uid, err := strconv.ParseUint(a.UID.String(), 10, 64); err != nil || uid == 0 {
		return a, "", spot.ErrAccount
	}
	return a, funds.OwnerKey("binance", a.UID.String()), nil
}

// AccountOwner is a read-only identity check. A revoked trading grant
// need not prevent reconciliations with an authorized read key.
func (p *Provider) AccountOwner(ctx context.Context) (string, error) {
	var a accountInfoResponse
	if err := p.signedRead(ctx, "/api/v3/account", nil, &a); err != nil {
		return "", spot.ErrAccount
	}
	if uid, err := strconv.ParseUint(a.UID.String(), 10, 64); err != nil || uid == 0 {
		return "", spot.ErrAccount
	}
	return funds.OwnerKey("binance", a.UID.String()), nil
}

// Identify checks the account and API key independently. The scope of
// the key need not include transfers, margin borrowing or withdrawals.
func (p *Provider) Identify(ctx context.Context) (spot.Account, error) {
	var result spot.Account
	_, owner, err := p.tradingAccount(ctx)
	if err != nil {
		return result, err
	}
	var key struct {
		Trading *bool `json:"enableSpotAndMarginTrading"`
	}
	if err := p.signedRead(ctx, "/sapi/v1/account/apiRestrictions", nil, &key); err != nil || key.Trading == nil || !*key.Trading {
		return result, spot.ErrAccount
	}
	result.Owner, result.Wallet = owner, funds.Spot
	return result, nil
}

// LookupSpot checks the original client ID, native symbol and venue ID
// (when already known). A missing or malformed response never releases it.
func (p *Provider) LookupSpot(ctx context.Context, prior orderstore.Reservation) (schema.ExecReportPayload, error) {
	var r schema.ExecReportPayload
	id := strings.ReplaceAll(prior.Symbol, "-", "")
	if meta, ok := p.metaForInstrument(prior.Symbol); ok {
		id = meta.rest
	}
	var order orderResponse
	params := url.Values{"symbol": {id}}
	if prior.ExternalReference != "" {
		params.Set("orderId", prior.ExternalReference)
	} else {
		params.Set("origClientOrderId", prior.ClientOrderID)
	}
	err := p.signedRead(ctx, "/api/v3/order", params, &order)
	if err != nil || order.Symbol != id || order.OrderID <= 0 || order.UpdateTime <= 0 {
		return r, spot.ErrUnresolved
	}
	r.ExchangeOrderID = strconv.FormatInt(order.OrderID, 10)
	if prior.ExternalReference != "" && r.ExchangeOrderID != prior.ExternalReference {
		return r, spot.ErrUnresolved
	}
	// An external cancellation can replace the venue's current client ID.
	if order.ClientOrderID != prior.ClientOrderID && (prior.ExternalReference == "" || order.Status != "CANCELED") {
		return r, spot.ErrUnresolved
	}
	r.ClientOrderID = prior.ClientOrderID
	r.Side, err = binanceSideFromString(order.Side)
	if err != nil {
		return r, spot.ErrUnresolved
	}
	r.OrderType, err = binanceOrderTypeFromString(order.Type)
	if err != nil {
		return r, spot.ErrUnresolved
	}
	r.State = binanceStatusToExecState(order.Status)
	if r.State == "" {
		return r, spot.ErrUnresolved
	}
	r.Price, r.Quantity, r.FilledQuantity = order.Price, order.OrigQty, order.ExecutedQty
	r.RemainingQty = calculateRemaining(order.OrigQty, order.ExecutedQty)
	r.AvgFillPrice = calculateAveragePrice(order.CummulativeQuoteQty, order.ExecutedQty)
	r.Timestamp = time.UnixMilli(order.UpdateTime).UTC()
	return r, nil
}

type accountFilters struct {
	Asset    []marketwire.BinanceFilter `json:"assetFilters"`
	Exchange []marketwire.BinanceFilter `json:"exchangeFilters"`
	Symbol   []marketwire.BinanceFilter `json:"symbolFilters"`
	Rates    []struct {
		Type  string `json:"rateLimitType"`
		Limit int    `json:"limit"`
		Count *int   `json:"count"`
	} `json:"rateLimits"`
}

func (p *Provider) terms(ctx context.Context, meta symbolMeta, req schema.OrderRequest) (exchangeInfoSymbol, []marketwire.BinanceFilter, error) {
	var item exchangeInfoSymbol
	var raw exchangeInfoResponse
	params := url.Values{"symbol": {meta.rest}}
	if err := shared.MarketRead(ctx, p.client, p.opts.exchangeInfoEndpoint(), params, &raw); err != nil || len(raw.Symbols) != 1 {
		return item, nil, spot.ErrRules
	}
	item = raw.Symbols[0]
	kind, err := binanceOrderType(req.OrderType)
	if err != nil || item.Symbol != meta.rest || item.BaseAsset == "" || item.QuoteAsset == "" || canonicalFromAssets(item.BaseAsset, item.QuoteAsset) != req.Symbol || item.Status != "TRADING" || !item.IsSpotTradingAllowed || !slices.Contains(item.OrderTypes, kind) {
		return item, nil, fmt.Errorf("instrument or order type not available for spot")
	}
	var local accountFilters
	if err := p.signedRead(ctx, "/api/v3/myFilters", params, &local); err != nil || local.Exchange == nil || local.Asset == nil || len(local.Symbol) == 0 {
		return item, nil, spot.ErrRules
	}
	for _, rate := range local.Rates {
		if rate.Type == "ORDERS" && (rate.Count == nil || *rate.Count < 0 || *rate.Count >= rate.Limit) {
			return item, nil, fmt.Errorf("account order allowance unavailable")
		}
	}
	// /myFilters includes private MAX_ASSET restrictions that do not
	// appear in exchangeInfo. Neither source can weaken the other.
	return item, slices.Concat(raw.ExchangeFilters, item.Filters, local.Exchange, local.Symbol, local.Asset), nil
}

func checkPermissions(item exchangeInfoSymbol, permissions []string) bool {
	groups := item.PermissionSets
	if len(groups) == 0 && len(item.Permissions) > 0 {
		groups = [][]string{item.Permissions}
	}
	for _, set := range groups {
		if !slices.ContainsFunc(set, func(tag string) bool { return slices.Contains(permissions, tag) }) {
			return false
		}
	}
	return len(groups) > 0
}

type spotReview struct {
	symbol           exchangeInfoSymbol
	req              schema.OrderRequest
	qty, price, cost decimal.Decimal
	baseBalance      decimal.Decimal
	open             []orderResponse
	refs             map[int]decimal.Decimal
	assessment       spot.Assessment
}

// Assess checks the current symbol, the account's own filters, observed
// depth and an uncached free balance read after any order reconciliation.
func (p *Provider) Assess(ctx context.Context, account spot.Account, req schema.OrderRequest) (spot.Assessment, error) {
	var r spotReview
	r.req = req
	meta, ok := p.metaForInstrument(req.Symbol)
	if !ok {
		return r.assessment, spot.ErrRules
	}
	var err error
	r.qty, r.price, err = shared.SpotAmounts(req)
	if err != nil {
		return r.assessment, fmt.Errorf("binance: %w", err)
	}
	item, filters, err := p.terms(ctx, meta, req)
	if err != nil {
		return r.assessment, err
	}
	r.symbol = item
	if err := r.values(ctx, p, filters); err != nil {
		return r.assessment, err
	}
	if err := r.readOpen(ctx, p, filters); err != nil {
		return r.assessment, err
	}
	r.assessment.BalanceAt = p.clock()
	a, owner, err := p.tradingAccount(ctx)
	if err != nil || owner != account.Owner || account.Wallet != funds.Spot || !checkPermissions(item, a.Permissions) {
		return r.assessment, spot.ErrAccount
	}
	if err := r.funds(a, filters); err != nil {
		return r.assessment, err
	}
	if err := r.validate(filters); err != nil {
		return r.assessment, err
	}
	return r.assessment, nil
}

func (r *spotReview) funds(a accountInfoResponse, filters []marketwire.BinanceFilter) error {
	r.assessment.Asset, r.assessment.Required = r.symbol.BaseAsset, r.qty
	if r.req.Side == schema.TradeSideBuy {
		r.assessment.Asset, r.assessment.Required = r.symbol.QuoteAsset, r.cost
	}
	var funding, base bool
	for _, balance := range a.Balances {
		if balance.Asset != r.symbol.BaseAsset && balance.Asset != r.assessment.Asset {
			continue
		}
		free, f := funds.Amount(balance.Free)
		locked, l := funds.Amount(balance.Locked)
		if !f || !l {
			return spot.ErrBalance
		}
		if balance.Asset == r.assessment.Asset {
			if funding {
				return spot.ErrBalance
			}
			funding, r.assessment.Available = true, free
		}
		if balance.Asset == r.symbol.BaseAsset {
			if base {
				return spot.ErrBalance
			}
			base, r.baseBalance = true, free.Add(locked)
		}
	}
	if !funding || !base && r.req.Side == schema.TradeSideBuy && hasFilter(filters, "MAX_POSITION") {
		return spot.ErrBalance
	}
	return nil
}

func hasFilter(filters []marketwire.BinanceFilter, typ string) bool {
	return slices.ContainsFunc(filters, func(f marketwire.BinanceFilter) bool { return f.Type == typ })
}

func (r *spotReview) readOpen(ctx context.Context, p *Provider, filters []marketwire.BinanceFilter) error {
	params := url.Values{}
	if !hasFilter(filters, "EXCHANGE_MAX_NUM_ORDERS") {
		if !hasFilter(filters, "MAX_NUM_ORDERS") && !hasFilter(filters, "MAX_POSITION") {
			return nil
		}
		params.Set("symbol", r.symbol.Symbol)
	}
	if err := p.signedRead(ctx, "/api/v3/openOrders", params, &r.open); err != nil || r.open == nil {
		return spot.ErrUnresolved
	}
	for _, o := range r.open {
		if o.Symbol == "" || o.Side != "BUY" && o.Side != "SELL" || params.Has("symbol") && o.Symbol != r.symbol.Symbol {
			return spot.ErrUnresolved
		}
	}
	return nil
}
