package marketdata

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/coachpo/meltica/internal/infra/marketwire"

	"github.com/coachpo/meltica/internal/domain/market"
	json "github.com/goccy/go-json"
	"github.com/shopspring/decimal"
)

type tickSchedule struct {
	Family string            `json:"instFamily"`
	Series string            `json:"seriesId"`
	Bands  []market.TickBand `json:"tickBand"`
}

func (c *Client) schedules(ctx context.Context, segment string) ([]tickSchedule, error) {
	var table []tickSchedule
	if err := c.ok(ctx, "/public/instrument-tick-bands", url.Values{"instType": {segment}}, &table); err != nil {
		return nil, err
	}
	return table, nil
}

// Families lists actual option families and event series, not just
// underlyings: BTC-USD and BTC-USD_UM are separate settlement products.
func (c *Client) Families(ctx context.Context, scope market.Scope) ([]string, error) {
	if scope.Venue != market.OKX || !slices.Contains([]string{"OPTION", "EVENTS"}, scope.Segment) {
		return nil, fmt.Errorf("choose OKX OPTION or EVENTS")
	}
	rows, err := c.schedules(ctx, scope.Segment)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		id := r.Family
		if scope.Segment == "EVENTS" {
			id = r.Series
		}
		if id != "" {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// Discover reads a full catalog scope so missing contracts can be retired
// without expiring unrelated option families.
func (c *Client) Discover(ctx context.Context, scope market.Scope) ([]market.Instrument, error) {
	switch scope.Venue {
	case market.OKX:
		if !slices.Contains([]string{"SPOT", "MARGIN", "SWAP", "FUTURES", "OPTION", "EVENTS"}, scope.Segment) {
			break
		}
		return c.okxCatalog(ctx, scope)
	case market.Binance:
		if c.binance[scope.Segment] == "" || scope.Family != "" {
			break
		}
		return c.binanceCatalog(ctx, scope)
	}
	return nil, fmt.Errorf("unsupported venue or listing scope")
}

func (c *Client) okxCatalog(ctx context.Context, scope market.Scope) ([]market.Instrument, error) {
	segment := scope.Segment
	params := url.Values{"instType": {segment}}
	var bands []market.TickBand
	if segment == "OPTION" || segment == "EVENTS" {
		if scope.Family == "" {
			return nil, fmt.Errorf("choose an option family or event series")
		}
		if segment == "EVENTS" {
			params.Set("seriesId", scope.Family)
		} else {
			params.Set("instFamily", scope.Family)
		}
		schedules, err := c.schedules(ctx, segment)
		if err != nil {
			return nil, err
		}
		for _, schedule := range schedules {
			if schedule.Family == scope.Family || schedule.Series == scope.Family {
				bands = schedule.Bands
				break
			}
		}
	} else if scope.Family != "" {
		return nil, fmt.Errorf("family is only used for OPTION and EVENTS discovery")
	}
	var rows []marketwire.OKXInstrument
	if err := c.ok(ctx, "/public/instruments", params, &rows); err != nil {
		return nil, err
	}
	out := make([]market.Instrument, 0, len(rows))
	for _, r := range rows {
		if r.Type != segment || r.ID == "" || r.State == "" {
			return nil, fmt.Errorf("invalid OKX listing")
		}
		var item market.Instrument
		item.Scope = scope
		item.Key, item.NativeID, item.State = scope.Identity(r.ID), r.ID, r.State
		item.Family = r.Family
		if segment == "EVENTS" {
			item.Family = r.Series
		}
		item.Base, item.Quote = r.Base, r.Quote
		if item.Base == "" && r.Underlying != "" {
			item.Base, item.Quote, _ = strings.Cut(r.Underlying, "-")
		}
		item.Settle, item.ContractType, item.Face, item.FaceCurrency, item.Multiplier = r.Settle, r.Style, r.Face, r.FaceCurrency, r.Multiplier
		item.Option, item.Strike, item.Rule, item.AssetClass = r.Option, r.Strike, r.Rule, r.Class
		item.Tick, item.Step, item.Minimum = r.Tick, r.Step, r.Minimum
		item.Maximum, item.MarketMaximum = r.MaxLimit, r.MaxMarket
		item.MaxLimitUSD, item.MaxMarketUSD = r.MaxLimitAmount, r.MaxMarketAmount
		if segment == "SPOT" || segment == "MARGIN" {
			item.MarketCapUSDT, item.MarketMaximum = r.MaxMarket, ""
		}
		item.ListedAt, item.ContinuousAt, item.Expires = number(r.Listing), number(r.Open), number(r.Expiry)
		item.TickBands = bands
		item.Category = map[string]string{"SPOT": "spot", "MARGIN": "margin", "FUTURES": "future", "SWAP": "perpetual", "OPTION": "option", "EVENTS": "event"}[segment]
		if r.Rule == "xperp" {
			item.Category = "xperp"
		}
		item.Feeds = []string{market.Bars, market.Trades}
		item.Model = "quotes"
		if segment == "SPOT" && r.Rule == "normal" && item.Quote != "" {
			item.Model = "spot"
		}
		if (segment == "SWAP" || segment == "FUTURES") && r.Rule == "normal" && r.Class == "1" && terms(item) {
			item.Model = "future"
			item.Feeds = append(item.Feeds, market.Marks)
			if segment == "SWAP" {
				item.Feeds = append(item.Feeds, market.Funding)
			} else {
				item.Feeds = append(item.Feeds, market.Delivery)
			}
		}
		if segment == "OPTION" && item.ContractType == "inverse" && terms(item) && len(bands) > 0 && (item.Option == "C" || item.Option == "P") && positive(item.Strike) {
			item.Model = "longOption"
			item.Feeds = append(item.Feeds, market.Delivery)
		}
		item.RestrictDatedExecution()
		if item.Model != "quotes" && (!positive(item.Tick) || !positive(item.Step) || !positive(item.Minimum)) {
			item.Model = "quotes"
		}
		out = append(out, item)
	}
	return out, nil
}

func positive(value string) bool {
	d, err := decimal.NewFromString(value)
	return err == nil && d.IsPositive()
}

func terms(item market.Instrument) bool {
	return (item.ContractType == "linear" || item.ContractType == "inverse") && positive(item.Face) && positive(item.Multiplier) && item.Settle != ""
}

type binListing struct {
	Symbol         string                     `json:"symbol"`
	Base           string                     `json:"baseAsset"`
	Quote          string                     `json:"quoteAsset"`
	Margin         string                     `json:"marginAsset"`
	State          string                     `json:"status"`
	ContractStatus string                     `json:"contractStatus"`
	Contract       string                     `json:"contractType"`
	Class          string                     `json:"underlyingType"`
	Size           json.Number                `json:"contractSize"`
	Unit           json.Number                `json:"unit"`
	Listing        int64                      `json:"onboardDate"`
	Delivery       int64                      `json:"deliveryDate"`
	Expiry         int64                      `json:"expiryDate"`
	Underlying     string                     `json:"underlying"`
	Strike         string                     `json:"strikePrice"`
	Side           string                     `json:"side"`
	Filters        []marketwire.BinanceFilter `json:"filters"`
	OrderTypes     []string                   `json:"orderTypes"`
}

type binUnderlying struct {
	Symbol string `json:"underlying"`
	Base   string `json:"baseAsset"`
	Quote  string `json:"quoteAsset"`
	Settle string `json:"settleAsset"`
}

func (c *Client) binanceCatalog(ctx context.Context, scope market.Scope) ([]market.Instrument, error) {
	var info struct {
		Symbols     []binListing    `json:"symbols"`
		Options     []binListing    `json:"optionSymbols"`
		Underlyings []binUnderlying `json:"optionContracts"`
	}
	if err := c.bin(ctx, scope.Segment, "/exchangeInfo", nil, 20, &info); err != nil {
		return nil, err
	}
	rows := info.Symbols
	if scope.Segment == "OPTION" {
		rows = info.Options
	}
	if rows == nil {
		return nil, fmt.Errorf("missing Binance symbol list")
	}
	out := make([]market.Instrument, 0, len(rows))
	for _, r := range rows {
		if r.Symbol == "" {
			return nil, fmt.Errorf("missing native instrument ID")
		}
		var item market.Instrument
		item.Scope = scope
		item.Key, item.NativeID = scope.Identity(r.Symbol), r.Symbol
		item.Model = "quotes"
		item.Feeds = []string{market.Bars, market.Aggregates}
		item.Base, item.Quote, item.Settle = r.Base, r.Quote, r.Margin
		item.State, item.Rule, item.AssetClass, item.ListedAt = r.State, r.Contract, r.Class, r.Listing
		item.OrderTypes = r.OrderTypes
		for _, f := range r.Filters {
			switch f.Type {
			case "PRICE_FILTER":
				item.Tick, item.MinPrice, item.MaxPrice = f.Tick, f.MinPrice, f.MaxPrice
			case "LOT_SIZE":
				item.Step, item.Minimum, item.Maximum = f.Step, f.Min, f.Max
			case "MARKET_LOT_SIZE":
				item.MarketStep, item.MarketMinimum, item.MarketMaximum = f.Step, f.Min, f.Max
			case "NOTIONAL", "MIN_NOTIONAL":
				item.MinNotional, item.MaxNotional = f.MinNotional, f.MaxNotional
				if item.MinNotional == "" {
					item.MinNotional = f.Notional
				}
				if (f.ToMarket != nil && *f.ToMarket) || (f.MinToMarket != nil && *f.MinToMarket) {
					item.MinMarketNotional = item.MinNotional
				}
				if f.MaxToMarket != nil && *f.MaxToMarket {
					item.MaxMarketNotional = item.MaxNotional
				}
				if f.Minutes != nil {
					item.NotionalMinutes = *f.Minutes
				}
			case "PERCENT_PRICE_BY_SIDE":
				item.AskUpper, item.AskLower, item.BidUpper, item.BidLower = f.AskUpper, f.AskLower, f.BidUpper, f.BidLower
				if f.Minutes != nil {
					item.BandMinutes = *f.Minutes
				}
			case "PERCENT_PRICE":
				item.AskUpper, item.BidUpper, item.AskLower, item.BidLower = f.Upper, f.Upper, f.Lower, f.Lower
				if f.Minutes != nil {
					item.BandMinutes = *f.Minutes
				}
			case "MAX_NUM_ORDERS":
				item.MaxOrders = f.MaxOrders
			}
		}
		switch scope.Segment {
		case "SPOT":
			item.Category = "spot"
			if positive(item.Tick) && positive(item.Step) && item.Quote != "" {
				item.Model = "spot"
			}
		case "OPTION":
			item.Category = "option"
			item.Family, item.Strike, item.Expires = r.Underlying, r.Strike, r.Expiry
			item.Multiplier = r.Unit.String()
			item.Option = map[string]string{"CALL": "C", "PUT": "P"}[r.Side]
			item.Feeds = []string{market.Bars, market.Trades}
			for _, u := range info.Underlyings {
				if u.Symbol == r.Underlying {
					item.Base, item.Quote, item.Settle = u.Base, u.Quote, u.Settle
					break
				}
			}
		case "UM", "CM":
			item.Category = "future"
			if strings.Contains(r.Contract, "PERPETUAL") {
				item.Category = "perpetual"
			} else {
				item.Expires = r.Delivery
			}
			if scope.Segment == "CM" {
				item.ContractType, item.State, item.Face, item.FaceCurrency = "inverse", r.ContractStatus, r.Size.String(), r.Quote
			} else {
				item.ContractType = "linear"
			}
		}
		out = append(out, item)
	}
	return out, nil
}
