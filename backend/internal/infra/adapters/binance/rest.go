package binance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/coachpo/meltica/internal/infra/marketwire"

	json "github.com/goccy/go-json"

	"github.com/coachpo/meltica/internal/domain/schema"
)

type exchangeInfoResponse struct {
	ExchangeFilters []marketwire.BinanceFilter `json:"exchangeFilters"`
	Symbols         []exchangeInfoSymbol       `json:"symbols"`
}

type exchangeInfoSymbol struct {
	PermissionSets         [][]string                 `json:"permissionSets"`
	Symbol                 string                     `json:"symbol"`
	Status                 string                     `json:"status"`
	BaseAsset              string                     `json:"baseAsset"`
	QuoteAsset             string                     `json:"quoteAsset"`
	BaseAssetPrecision     int                        `json:"baseAssetPrecision"`
	QuoteAssetPrecision    int                        `json:"quotePrecision"`
	QuoteAssetPrecisionAlt int                        `json:"quoteAssetPrecision"`
	Filters                []marketwire.BinanceFilter `json:"filters"`
	Permissions            []string                   `json:"permissions"`
	OrderTypes             []string                   `json:"orderTypes"`
	IsSpotTradingAllowed   bool                       `json:"isSpotTradingAllowed"`
	IsMarginTradingAllowed bool                       `json:"isMarginTradingAllowed"`
	BaseCommissionPrec     int                        `json:"baseCommissionPrecision"`
	QuoteCommissionPrec    int                        `json:"quoteCommissionPrecision"`
}

type depthSnapshotResponse struct {
	LastUpdateID int64      `json:"lastUpdateId"`
	Bids         [][]string `json:"bids"`
	Asks         [][]string `json:"asks"`
}

type accountInfoResponse struct {
	UID         json.Number      `json:"uid"`
	CanTrade    *bool            `json:"canTrade"`
	Permissions []string         `json:"permissions"`
	AccountType string           `json:"accountType"`
	UpdatedAt   binanceTimestamp `json:"updateTime"`
	Balances    []accountBalance `json:"balances"`
}

type accountBalance struct {
	Asset  string `json:"asset"`
	Free   string `json:"free"`
	Locked string `json:"locked"`
}

func (p *Provider) fetchExchangeInfo(ctx context.Context) ([]schema.Instrument, map[string]symbolMeta, error) {
	endpoint := p.opts.exchangeInfoEndpoint()
	if strings.TrimSpace(endpoint) == "" {
		return nil, nil, errors.New("binance: exchange info endpoint not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("create exchangeInfo request: %w", err)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("request exchangeInfo: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return nil, nil, fmt.Errorf("exchangeInfo unexpected status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload exchangeInfoResponse
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(&payload); err != nil {
		return nil, nil, fmt.Errorf("decode exchangeInfo: %w", err)
	}

	instruments := make([]schema.Instrument, 0, len(payload.Symbols))
	metas := make(map[string]symbolMeta, len(payload.Symbols))

	for _, sym := range payload.Symbols {
		status := strings.TrimSpace(sym.Status)
		if !strings.EqualFold(status, "TRADING") {
			continue
		}
		instrument, meta, err := p.buildInstrument(sym)
		if err != nil {
			continue
		}
		instruments = append(instruments, instrument)
		metas[instrument.Symbol] = meta
	}

	return instruments, metas, nil
}

func (p *Provider) buildInstrument(sym exchangeInfoSymbol) (schema.Instrument, symbolMeta, error) {
	canonical := canonicalFromAssets(sym.BaseAsset, sym.QuoteAsset)
	inst := schema.Instrument{
		Symbol:            canonical,
		Type:              schema.InstrumentTypeSpot,
		BaseCurrency:      strings.ToUpper(strings.TrimSpace(sym.BaseAsset)),
		QuoteCurrency:     strings.ToUpper(strings.TrimSpace(sym.QuoteAsset)),
		Venue:             p.opts.publicMeta.venue,
		Expiry:            "",
		ContractValue:     nil,
		ContractCurrency:  "",
		Strike:            nil,
		OptionType:        "",
		PriceIncrement:    "",
		QuantityIncrement: "",
		PricePrecision:    nil,
		QuantityPrecision: nil,
		NotionalPrecision: nil,
		MinNotional:       "",
		MinQuantity:       "",
		MaxQuantity:       "",
	}
	if sym.QuoteAssetPrecision > 0 {
		inst.PricePrecision = ptr(sym.QuoteAssetPrecision)
	} else if sym.QuoteAssetPrecisionAlt > 0 {
		inst.PricePrecision = ptr(sym.QuoteAssetPrecisionAlt)
	}
	if sym.BaseAssetPrecision > 0 {
		inst.QuantityPrecision = ptr(sym.BaseAssetPrecision)
	}
	if sym.QuoteCommissionPrec > 0 {
		inst.NotionalPrecision = ptr(sym.QuoteCommissionPrec)
	}

	for _, filter := range sym.Filters {
		switch strings.ToUpper(strings.TrimSpace(filter.Type)) {
		case "PRICE_FILTER":
			if strings.TrimSpace(filter.Tick) != "" {
				inst.PriceIncrement = filter.Tick
			}
		case "LOT_SIZE":
			if strings.TrimSpace(filter.Step) != "" {
				inst.QuantityIncrement = filter.Step
			}
			if strings.TrimSpace(filter.Min) != "" {
				inst.MinQuantity = filter.Min
			}
			if strings.TrimSpace(filter.Max) != "" {
				inst.MaxQuantity = filter.Max
			}
		case "NOTIONAL", "MIN_NOTIONAL":
			if strings.TrimSpace(filter.MinNotional) != "" {
				inst.MinNotional = filter.MinNotional
			}
		}
	}

	meta := symbolMeta{
		canonical: canonical,
		rest:      strings.ToUpper(strings.TrimSpace(sym.Symbol)),
		stream:    strings.ToLower(strings.TrimSpace(sym.Symbol)),
	}

	return inst, meta, nil
}

func (p *Provider) fetchDepthSnapshot(ctx context.Context, symbol string) (depthSnapshotResponse, error) {
	params := url.Values{}
	params.Set("symbol", symbol)
	params.Set("limit", fmt.Sprintf("%d", p.opts.Config.SnapshotDepth))
	endpoint := p.opts.depthEndpoint()
	if strings.TrimSpace(endpoint) == "" {
		return depthSnapshotResponse{}, errors.New("binance: depth endpoint not configured")
	}
	fullEndpoint := endpoint + "?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullEndpoint, nil)
	if err != nil {
		return depthSnapshotResponse{}, fmt.Errorf("create depth request: %w", err)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return depthSnapshotResponse{}, fmt.Errorf("request depth snapshot: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return depthSnapshotResponse{}, fmt.Errorf("depth snapshot status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var snapshot depthSnapshotResponse
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(&snapshot); err != nil {
		return depthSnapshotResponse{}, fmt.Errorf("decode depth snapshot: %w", err)
	}
	return snapshot, nil
}

func ptr[T any](v T) *T {
	return &v
}

func canonicalFromAssets(base, quote string) string {
	base = strings.ToUpper(strings.TrimSpace(base))
	quote = strings.ToUpper(strings.TrimSpace(quote))
	if base == "" || quote == "" {
		return ""
	}
	return base + "-" + quote
}

type symbolMeta struct {
	canonical string
	rest      string
	stream    string
}
