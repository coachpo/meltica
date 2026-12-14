// Package marketwire decodes venue instrument terms shared by public
// discovery and authenticated trading. It does not contain any clients.
package marketwire

import json "github.com/goccy/go-json"

// OKXInstrument models raw public and account listing fields. Amounts
// remain in the venue's original units until the relevant rule is chosen.
type OKXInstrument struct {
	ID              string   `json:"instId"`
	Type            string   `json:"instType"`
	Family          string   `json:"instFamily"`
	Series          string   `json:"seriesId"`
	Underlying      string   `json:"uly"`
	Base            string   `json:"baseCcy"`
	Quote           string   `json:"quoteCcy"`
	Settle          string   `json:"settleCcy"`
	Style           string   `json:"ctType"`
	Face            string   `json:"ctVal"`
	FaceCurrency    string   `json:"ctValCcy"`
	Multiplier      string   `json:"ctMult"`
	Option          string   `json:"optType"`
	Strike          string   `json:"stk"`
	Rule            string   `json:"ruleType"`
	Class           string   `json:"instCategory"`
	State           string   `json:"state"`
	Listing         string   `json:"listTime"`
	Open            string   `json:"contTdSwTime"`
	Expiry          string   `json:"expTime"`
	Tick            string   `json:"tickSz"`
	Step            string   `json:"lotSz"`
	Minimum         string   `json:"minSz"`
	MaxLimit        string   `json:"maxLmtSz"`
	MaxMarket       string   `json:"maxMktSz"`
	MaxLimitAmount  string   `json:"maxLmtAmt"`
	MaxMarketAmount string   `json:"maxMktAmt"`
	TradeQuotes     []string `json:"tradeQuoteCcyList"`
}

// BinanceFilter preserves missing applicability flags separately from false.
type BinanceFilter struct {
	ToMarket    *bool           `json:"applyToMarket"`
	MinToMarket *bool           `json:"applyMinToMarket"`
	MaxToMarket *bool           `json:"applyMaxToMarket"`
	Minutes     *int            `json:"avgPriceMins"`
	Upper       string          `json:"multiplierUp"`
	Lower       string          `json:"multiplierDown"`
	AskUpper    string          `json:"askMultiplierUp"`
	AskLower    string          `json:"askMultiplierDown"`
	BidUpper    string          `json:"bidMultiplierUp"`
	BidLower    string          `json:"bidMultiplierDown"`
	MaxOrders   int             `json:"maxNumOrders"`
	Type        string          `json:"filterType"`
	MinPrice    string          `json:"minPrice"`
	MaxPrice    string          `json:"maxPrice"`
	Tick        string          `json:"tickSize"`
	Step        string          `json:"stepSize"`
	Min         string          `json:"minQty"`
	Max         string          `json:"maxQty"`
	MinNotional string          `json:"minNotional"`
	MaxNotional string          `json:"maxNotional"`
	Notional    string          `json:"notional"`
	Position    string          `json:"maxPosition"`
	Asset       string          `json:"asset"`
	Limit       json.RawMessage `json:"limit"`
}
