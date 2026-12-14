package okx

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	json "github.com/goccy/go-json"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/marketwire"
)

type instrumentsResponse struct {
	Code string                     `json:"code"`
	Msg  string                     `json:"msg"`
	Data []marketwire.OKXInstrument `json:"data"`
}

type booksResponse struct {
	Code string          `json:"code"`
	Msg  string          `json:"msg"`
	Data []booksSnapshot `json:"data"`
}

type booksSnapshot struct {
	Asks     [][]string  `json:"asks"`
	Bids     [][]string  `json:"bids"`
	SeqID    json.Number `json:"seqId"`
	PrevSeq  json.Number `json:"prevSeqId"`
	Checksum int32       `json:"checksum"`
	TS       string      `json:"ts"`
	Action   string      `json:"action"`
}

type symbolMeta struct {
	canonical string
	instID    string
}

func (p *Provider) fetchInstruments(ctx context.Context) ([]schema.Instrument, map[string]symbolMeta, error) {
	endpoint := p.opts.instrumentsEndpoint()
	if strings.TrimSpace(endpoint) == "" {
		return nil, nil, errors.New("okx: instruments endpoint not configured")
	}
	params := url.Values{}
	params.Set("instType", "SPOT")
	fullEndpoint := endpoint + "?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullEndpoint, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("create instruments request: %w", err)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("request instruments: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return nil, nil, fmt.Errorf("instruments status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload instrumentsResponse
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(&payload); err != nil {
		return nil, nil, fmt.Errorf("decode instruments: %w", err)
	}
	if strings.TrimSpace(payload.Code) != "0" {
		return nil, nil, fmt.Errorf("instruments error code %s: %s", strings.TrimSpace(payload.Code), strings.TrimSpace(payload.Msg))
	}
	if len(payload.Data) == 0 {
		return nil, nil, errors.New("okx: no instruments returned")
	}
	instruments := make([]schema.Instrument, 0, len(payload.Data))
	metas := make(map[string]symbolMeta, len(payload.Data))
	for _, record := range payload.Data {
		if !strings.EqualFold(strings.TrimSpace(record.Type), "SPOT") {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(record.State), "live") {
			continue
		}
		inst, meta, err := buildInstrument(record, p.opts.publicMeta.venue)
		if err != nil {
			continue
		}
		instruments = append(instruments, inst)
		metas[inst.Symbol] = meta
	}
	if len(instruments) == 0 {
		return nil, nil, errors.New("okx: no active instruments available")
	}
	return instruments, metas, nil
}

func buildInstrument(record marketwire.OKXInstrument, venue string) (schema.Instrument, symbolMeta, error) {
	instID := strings.TrimSpace(record.ID)
	if instID == "" {
		return schema.Instrument{}, symbolMeta{}, errors.New("okx: instrument id empty")
	}
	base := strings.ToUpper(strings.TrimSpace(record.Base))
	quote := strings.ToUpper(strings.TrimSpace(record.Quote))
	if base == "" || quote == "" {
		return schema.Instrument{}, symbolMeta{}, errors.New("okx: base or quote currency missing")
	}
	canonical := base + "-" + quote

	inst := schema.Instrument{
		Symbol:            canonical,
		Type:              schema.InstrumentTypeSpot,
		BaseCurrency:      base,
		QuoteCurrency:     quote,
		Venue:             strings.ToUpper(strings.TrimSpace(venue)),
		Expiry:            "",
		ContractValue:     nil,
		ContractCurrency:  "",
		Strike:            nil,
		OptionType:        "",
		PriceIncrement:    strings.TrimSpace(record.Tick),
		QuantityIncrement: strings.TrimSpace(record.Step),
		PricePrecision:    nil,
		QuantityPrecision: nil,
		NotionalPrecision: nil,
		MinNotional:       "",
		MinQuantity:       strings.TrimSpace(record.Minimum),
		MaxQuantity:       record.MaxLimit,
	}

	if pricePrec, ok := precisionFromStep(record.Tick); ok {
		inst.PricePrecision = &pricePrec
	}
	if qtyPrec, ok := precisionFromStep(record.Step); ok {
		inst.QuantityPrecision = &qtyPrec
	}

	meta := symbolMeta{
		canonical: canonical,
		instID:    instID,
	}
	return inst, meta, nil
}

func precisionFromStep(step string) (int, bool) {
	trimmed := strings.TrimSpace(step)
	if trimmed == "" {
		return 0, false
	}
	if !strings.Contains(trimmed, ".") {
		return 0, true
	}
	parts := strings.Split(trimmed, ".")
	decimals := strings.TrimRight(parts[1], "0")
	if decimals == "" {
		return 0, true
	}
	return len(decimals), true
}

func (p *Provider) fetchOrderBookSnapshot(ctx context.Context, instID string) (schema.BookSnapshotPayload, int32, error) {
	endpoint := p.opts.booksEndpoint()
	if strings.TrimSpace(endpoint) == "" {
		return schema.BookSnapshotPayload{}, 0, errors.New("okx: books endpoint not configured")
	}
	depth := p.opts.Config.SnapshotDepth
	if depth <= 0 {
		depth = defaultSnapshotDepth
	}
	if depth > 400 {
		depth = 400
	}
	params := url.Values{}
	params.Set("instId", strings.TrimSpace(instID))
	params.Set(p.opts.privateMeta.depthParam, strconv.Itoa(depth))
	fullEndpoint := endpoint + "?" + params.Encode()
	requestCtx, cancel := context.WithTimeout(ctx, p.opts.httpTimeoutDuration())
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, fullEndpoint, nil)
	if err != nil {
		return schema.BookSnapshotPayload{}, 0, fmt.Errorf("create books request: %w", err)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return schema.BookSnapshotPayload{}, 0, fmt.Errorf("request books: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return schema.BookSnapshotPayload{}, 0, fmt.Errorf("books status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload booksResponse
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(&payload); err != nil {
		return schema.BookSnapshotPayload{}, 0, fmt.Errorf("decode books: %w", err)
	}
	if strings.TrimSpace(payload.Code) != "0" {
		return schema.BookSnapshotPayload{}, 0, fmt.Errorf("books error code %s: %s", strings.TrimSpace(payload.Code), strings.TrimSpace(payload.Msg))
	}
	if len(payload.Data) == 0 {
		return schema.BookSnapshotPayload{}, 0, errors.New("okx: empty books response")
	}
	entry := payload.Data[0]

	// Milliseconds and exchange sequence IDs are unrelated. A snapshot
	// without a sequence cannot establish continuity with incremental data.
	seq, err := strconv.ParseUint(entry.SeqID.String(), 10, 64)
	if err != nil {
		return schema.BookSnapshotPayload{}, 0, fmt.Errorf("parse books sequence: %w", err)
	}
	timestamp := parseMilliTimestamp(entry.TS)
	snapshot := schema.BookSnapshotPayload{
		Bids:          convertPriceLevels(entry.Bids),
		Asks:          convertPriceLevels(entry.Asks),
		Checksum:      strconv.Itoa(int(entry.Checksum)),
		LastUpdate:    timestamp,
		FirstUpdateID: seq,
		FinalUpdateID: seq,
	}
	return snapshot, entry.Checksum, nil
}

func convertPriceLevels(levels [][]string) []schema.PriceLevel {
	if len(levels) == 0 {
		return nil
	}
	out := make([]schema.PriceLevel, 0, len(levels))
	for _, level := range levels {
		if len(level) < 2 {
			continue
		}
		price := strings.TrimSpace(level[0])
		qty := strings.TrimSpace(level[1])
		if price == "" || qty == "" {
			continue
		}
		out = append(out, schema.PriceLevel{Price: price, Quantity: qty})
	}
	return out
}

func parseMilliTimestamp(ts string) time.Time {
	trimmed := strings.TrimSpace(ts)
	if trimmed == "" {
		return time.Time{}
	}
	millis, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(millis).UTC()
}

type orderRequest struct {
	TradeQuote string `json:"tradeQuoteCcy"`
	InstID     string `json:"instId"`
	TdMode     string `json:"tdMode"`
	Side       string `json:"side"`
	OrdType    string `json:"ordType"`
	Sz         string `json:"sz"`
	Px         string `json:"px,omitempty"`
	ClOrdID    string `json:"clOrdId,omitempty"`
	TgtCcy     string `json:"tgtCcy,omitempty"`
	BanAmend   bool   `json:"banAmend,omitempty"`
}

type orderResponse struct {
	Code string           `json:"code"`
	Msg  string           `json:"msg"`
	Data []orderResultRow `json:"data"`
}

type orderResultRow struct {
	ClOrdID string `json:"clOrdId"`
	OrdID   string `json:"ordId"`
	SCode   string `json:"sCode"`
	SMsg    string `json:"sMsg"`
}

type accountDetail struct {
	UTime   string        `json:"uTime"`
	Details []balanceItem `json:"details"`
}

type balanceItem struct {
	Ccy      string `json:"ccy"`
	AvailBal string `json:"availBal"`
	CashBal  string `json:"cashBal"`
	UTime    string `json:"uTime"`
}

func (p *Provider) submitOrder(ctx context.Context, meta symbolMeta, req schema.OrderRequest, confirm func() error, bind func(string) error) error {
	if !p.hasTradingCredentials() {
		return errors.New("okx: missing api credentials for trading")
	}

	side, err := okxSide(req.Side)
	if err != nil {
		return err
	}

	ordType, err := okxOrderType(req.OrderType)
	if err != nil {
		return err
	}

	quantity := strings.TrimSpace(req.Quantity)
	if quantity == "" {
		return errors.New("okx: quantity required")
	}

	price := ""
	if req.Price != nil && strings.TrimSpace(*req.Price) != "" {
		price = strings.TrimSpace(*req.Price)
	}

	_, quote, valid := strings.Cut(meta.instID, "-")
	if !valid || quote == "" {
		return fmt.Errorf("okx: missing spot quote currency")
	}
	orderReq := orderRequest{
		TradeQuote: quote,
		InstID:     meta.instID,
		TdMode:     "cash",
		Side:       side,
		OrdType:    ordType,
		Sz:         quantity,
		Px:         price,
		ClOrdID:    req.ClientOrderID,
		TgtCcy:     "",
		BanAmend:   req.OrderType == schema.OrderTypeMarket,
	}
	if req.OrderType == schema.OrderTypeMarket {
		// OKX defaults market buys to quote currency, unlike the gateway.
		orderReq.TgtCcy = "base_ccy"
	}

	body, err := json.Marshal(orderReq)
	if err != nil {
		return fmt.Errorf("marshal order request: %w", err)
	}

	endpoint := p.opts.orderEndpoint()
	if strings.TrimSpace(endpoint) == "" {
		return errors.New("okx: order endpoint not configured")
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create order request: %w", err)
	}

	if err := confirm(); err != nil {
		return fmt.Errorf("send not authorized: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	signRequest(p.opts.Config, httpReq, p.clock().UTC().Format(accountTimeLayout), string(body))
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("%w: submit order: %w", schema.ErrOrderOutcomeUnknown, err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%w: read order response: %w", schema.ErrOrderOutcomeUnknown, err)
	}

	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("%w: OKX HTTP %d", schema.ErrOrderOutcomeUnknown, resp.StatusCode)
	}
	var orderResp orderResponse
	if err := json.Unmarshal(respBody, &orderResp); err != nil {
		return fmt.Errorf("%w: decode order response: %w", schema.ErrOrderOutcomeUnknown, err)
	}

	if len(orderResp.Data) != 1 {
		return fmt.Errorf("%w: OKX order result count", schema.ErrOrderOutcomeUnknown)
	}
	row := orderResp.Data[0]
	if row.ClOrdID != "" && row.ClOrdID != req.ClientOrderID {
		return fmt.Errorf("%w: OKX order identity mismatch", schema.ErrOrderOutcomeUnknown)
	}
	if orderResp.Code == "0" && row.SCode == "0" && okIdentifier.MatchString(row.OrdID) && resp.StatusCode == http.StatusOK {
		return bind(row.OrdID)
	}
	if orderResp.Code == "1" && row.OrdID == "" {
		switch row.SCode {
		case "50000", "50002", "50006", "50011", "50014", "50016", "50030", "50120", "51000", "51001", "51002", "51003", "51008", "51015", "51020", "51021", "51022":
			return fmt.Errorf("okx order rejected: %s", row.SCode)
		}
	}
	return fmt.Errorf("%w: OKX inconsistent or inconclusive result", schema.ErrOrderOutcomeUnknown)
}

const accountTimeLayout = "2006-01-02T15:04:05.000Z"

func signRequest(cfg Config, req *http.Request, timestamp, body string) {
	method := strings.ToUpper(req.Method)
	path := req.URL.Path
	if req.URL.RawQuery != "" {
		path += "?" + req.URL.RawQuery
	}

	message := timestamp + method + path + body
	mac := hmac.New(sha256.New, []byte(cfg.APISecret))
	mac.Write([]byte(message))
	signature := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	req.Header.Set("OK-ACCESS-KEY", cfg.APIKey)
	req.Header.Set("OK-ACCESS-SIGN", signature)
	req.Header.Set("OK-ACCESS-TIMESTAMP", timestamp)
	req.Header.Set("OK-ACCESS-PASSPHRASE", cfg.Passphrase)
}

func okxSide(side schema.TradeSide) (string, error) {
	switch side {
	case schema.TradeSideBuy:
		return "buy", nil
	case schema.TradeSideSell:
		return "sell", nil
	default:
		return "", fmt.Errorf("okx: unknown trade side %v", side)
	}
}

func okxOrderType(orderType schema.OrderType) (string, error) {
	switch orderType {
	case schema.OrderTypeMarket:
		return "market", nil
	case schema.OrderTypeLimit:
		return "limit", nil
	default:
		return "", fmt.Errorf("okx: unknown order type %v", orderType)
	}
}
