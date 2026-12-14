package marketdata

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coachpo/meltica/internal/domain/market"
	json "github.com/goccy/go-json"
	"github.com/shopspring/decimal"
)

// History pages the requested interval, committing through emit before
// advancing the cursor. An out-of-retention prefix remains visibly uncovered.
func (c *Client) History(ctx context.Context, i market.Instrument, w market.Window, emit func(market.Batch) error) error {
	if err := w.Validate(); err != nil {
		return fmt.Errorf("history window: %w", err)
	}
	if i.Key != w.Key || !i.Supports(w.Feed) {
		return fmt.Errorf("feed unavailable for %s", w.Key)
	}
	now := c.now().UTC()
	w.To = min(w.To, now.UnixMilli())
	w.From = max(w.From, i.ListedAt)
	if i.Expires > 0 && w.Feed != market.Delivery {
		w.To = min(w.To, i.Expires)
	}
	if i.Venue == market.OKX && (w.Feed == market.Trades || w.Feed == market.Funding || w.Feed == market.Delivery) {
		w.From = max(w.From, now.AddDate(0, -3, 0).UnixMilli())
	}
	if w.Feed == market.Aggregates && i.Segment != "SPOT" {
		w.From = max(w.From, now.Add(-48*time.Hour).UnixMilli())
	}
	if w.Empty() {
		return nil
	}
	switch w.Feed {
	case market.Bars, market.Marks:
		w.From = w.From / market.Minute * market.Minute
		w.To = w.To / market.Minute * market.Minute
		return c.bars(ctx, i, w, emit)
	case market.Trades:
		if i.Venue == market.Binance && i.Segment == "OPTION" {
			return c.recentOptions(ctx, i, w, emit)
		}
		return c.trades(ctx, i, w, emit)
	case market.Aggregates:
		return c.aggregates(ctx, i, w, emit)
	case market.Funding:
		return c.funding(ctx, i, w, emit)
	case market.Delivery:
		return c.delivery(ctx, i, w, emit)
	}
	return fmt.Errorf("unsupported history feed")
}

// Use exact decimal normalization across API and WebSocket spellings.
func numeric(value string, allowZero bool) (string, error) {
	v, err := decimal.NewFromString(value)
	if err != nil || v.IsNegative() || (!allowZero && v.IsZero()) {
		return "", fmt.Errorf("invalid public price or size")
	}
	return v.String(), nil
}

func parseBar(raw []json.RawMessage, origin string, at int64, mark bool) (market.Point, bool, error) {
	var p market.Point
	okx := strings.HasPrefix(origin, "okx:")
	if len(raw) < 6 || (!mark && okx && len(raw) < 9) {
		return p, false, fmt.Errorf("incomplete candle")
	}
	column := func(n int) string { return strings.Trim(string(raw[n]), "\"") }
	p.Time = number(column(0))
	if p.Time <= 0 || p.Time%market.Minute != 0 {
		return p, false, fmt.Errorf("invalid opening timestamp")
	}
	if okx && column(len(raw)-1) != "1" || p.Time+market.Minute > at {
		return p, false, nil
	}
	p.Sequence = p.Time
	p.Origin, p.Received = origin, at
	var err error
	for k, field := range []*string{&p.Open, &p.High, &p.Low, &p.Price} {
		*field, err = numeric(column(k+1), true)
		if err != nil {
			return p, false, err
		}
	}
	if !mark {
		p.Quantity, err = numeric(column(5), true)
		if err != nil {
			return p, false, err
		}
	}
	return p, true, nil
}

func (c *Client) bars(ctx context.Context, i market.Instrument, w market.Window, emit func(market.Batch) error) error {
	// Fixed subranges also handle exchanges returning the newest rather
	// than oldest page, and keep a missing candle distinct from zero volume.
	capRows := int64(300)
	if i.Venue == market.Binance {
		capRows = 1000
	}
	for from := w.From; from < w.To; {
		end := min(from+capRows*market.Minute, w.To)
		var rows [][]json.RawMessage
		var err error
		origin := "binance:klines"
		if i.Venue == market.OKX {
			path := "/market/history-candles"
			if w.Feed == market.Marks {
				path = "/market/history-mark-price-candles"
				capRows = 100
				end = min(from+capRows*market.Minute, w.To)
			}
			origin = "okx:" + strings.TrimPrefix(path, "/market/")
			err = c.ok(ctx, path, url.Values{"instId": {i.NativeID}, "bar": {"1m"}, "after": {integer(end)}, "before": {integer(from - 1)}, "limit": {integer(capRows)}}, &rows)
		} else {
			err = c.bin(ctx, i.Segment, "/klines", url.Values{"symbol": {i.NativeID}, "interval": {"1m"}, "startTime": {integer(from)}, "endTime": {integer(end - 1)}, "limit": {integer(capRows)}}, 5, &rows)
		}
		if err != nil {
			return err
		}
		var batch market.Batch
		batch.Series = w.Series
		at := c.now().UnixMilli()
		for _, row := range rows {
			p, complete, err := parseBar(row, origin, at, w.Feed == market.Marks)
			if err != nil {
				return err
			}
			if !complete || p.Time < from || p.Time >= end {
				continue
			}
			batch.Points = append(batch.Points, p)
			batch.Covered = append(batch.Covered, market.Span{From: p.Time, To: p.Time + market.Minute})
		}
		if len(batch.Points) > 0 {
			if err := emit(batch); err != nil {
				return err
			}
		}
		from = end
	}
	return nil
}

type okxTrade struct {
	ID        string `json:"instId"`
	TradeID   string `json:"tradeId"`
	Timestamp string `json:"ts"`
	Price     string `json:"px"`
	Side      string `json:"side"`
	Size      string `json:"sz"`
	Source    string `json:"source"`
}

func (r okxTrade) point(id, origin string, at int64) (market.Point, error) {
	var p market.Point
	p.Time, p.Sequence, p.Side = number(r.Timestamp), number(r.TradeID), r.Side
	if r.ID != id || p.Time <= 0 || p.Sequence <= 0 || (r.Side != "buy" && r.Side != "sell") {
		return p, fmt.Errorf("invalid OKX trade identity")
	}
	p.Origin, p.Received = origin+":"+r.Source, at
	var err error
	p.Price, err = numeric(r.Price, true)
	if err != nil {
		return p, err
	}
	p.Quantity, err = numeric(r.Size, false)
	return p, err
}

func (c *Client) trades(ctx context.Context, i market.Instrument, w market.Window, emit func(market.Batch) error) error {
	// Use time only for the first page. Several hundred IDs can share the
	// same millisecond. That boundary is covered only after crossing it.
	upper := w.To
	var cursor int64
	for {
		params := url.Values{"instId": {i.NativeID}, "type": {"2"}, "after": {integer(w.To)}, "limit": {"100"}}
		if cursor != 0 {
			params.Set("type", "1")
			params.Set("after", integer(cursor))
		}
		var rows []okxTrade
		if err := c.ok(ctx, "/market/history-trades", params, &rows); err != nil {
			return err
		}
		var batch market.Batch
		batch.Series = w.Series
		at := c.now().UnixMilli()
		oldest := upper
		before := cursor
		for _, row := range rows {
			p, err := row.point(i.NativeID, "okx:history-trades", at)
			if err != nil {
				return err
			}
			if cursor > 0 && p.Sequence >= cursor || p.Time > oldest {
				return fmt.Errorf("OKX trade page out of order or cursor stalled")
			}
			cursor, oldest = p.Sequence, p.Time
			if w.Contains(p.Time) {
				batch.Points = append(batch.Points, p)
			}
		}
		done := len(rows) < 100 || oldest < w.From
		lower := oldest + 1
		if done {
			lower = w.From
		}
		if lower < upper {
			batch.Covered = []market.Span{{From: lower, To: upper}}
		}
		if err := emit(batch); err != nil {
			return err
		}
		if done {
			return nil
		}
		if cursor == before {
			return fmt.Errorf("trade pagination stalled")
		}
		upper = lower
	}
}

type aggregate struct {
	ID         int64  `json:"a"`
	Price      string `json:"p"`
	Size       string `json:"q"`
	First      int64  `json:"f"`
	Last       int64  `json:"l"`
	Time       int64  `json:"T"`
	BuyerMaker bool   `json:"m"`
	Symbol     string `json:"s"`
	Event      string `json:"e"`
	Published  int64  `json:"E"`
	BestMatch  bool   `json:"M"`
	Market     int    `json:"st"`
}

func (a aggregate) point(origin string, at int64) (market.Point, error) {
	var p market.Point
	if a.ID < 0 || a.Time <= 0 || a.First < 0 || a.Last < a.First {
		return p, fmt.Errorf("invalid aggregate trade identity")
	}
	p.Time, p.Sequence, p.Origin, p.Received = a.Time, a.ID, origin, at
	p.FirstID, p.LastID = integer(a.First), integer(a.Last)
	p.Side = "buy"
	if a.BuyerMaker {
		p.Side = "sell"
	}
	var err error
	p.Price, err = numeric(a.Price, false)
	if err != nil {
		return p, err
	}
	p.Quantity, err = numeric(a.Size, false)
	return p, err
}

func (c *Client) aggregates(ctx context.Context, i market.Instrument, w market.Window, emit func(market.Batch) error) error {
	weight := 20
	if i.Segment == "SPOT" {
		weight = 4
	}
	for start := w.From; start < w.To; {
		end := min(start+int64(time.Hour/time.Millisecond), w.To)
		low := start
		var cursor int64
		for {
			params := url.Values{"symbol": {i.NativeID}, "limit": {"1000"}}
			if cursor == 0 {
				params.Set("startTime", integer(start))
				params.Set("endTime", integer(end-1))
			} else {
				params.Set("fromId", integer(cursor))
			}
			var rows []aggregate
			if err := c.bin(ctx, i.Segment, "/aggTrades", params, weight, &rows); err != nil {
				return err
			}
			var batch market.Batch
			batch.Series = w.Series
			at := c.now().UnixMilli()
			high := low
			done := len(rows) < 1000
			for _, row := range rows {
				p, err := row.point("binance:aggTrades", at)
				if err != nil {
					return err
				}
				if p.Time >= end {
					done = true
					break
				}
				if p.Time < high || p.Sequence < cursor {
					return fmt.Errorf("aggregate trade page out of order or cursor stalled")
				}
				cursor, high = p.Sequence+1, p.Time
				batch.Points = append(batch.Points, p)
			}
			if done {
				high = end
			}
			if high > low {
				batch.Covered = []market.Span{{From: low, To: high}}
			}
			if err := emit(batch); err != nil {
				return err
			}
			if done {
				break
			}
			low = high
		}
		start = end
	}
	return nil
}

func (c *Client) funding(ctx context.Context, i market.Instrument, w market.Window, emit func(market.Batch) error) error {
	for end := w.To; end > w.From; {
		var rows []struct {
			ID   string `json:"instId"`
			T    string `json:"fundingTime"`
			Rate string `json:"realizedRate"`
		}
		if err := c.ok(ctx, "/public/funding-rate-history", url.Values{"instId": {i.NativeID}, "after": {integer(end)}, "limit": {"400"}}, &rows); err != nil {
			return err
		}
		low := end
		var batch market.Batch
		batch.Series = w.Series
		for _, r := range rows {
			t := number(r.T)
			rate, err := decimal.NewFromString(r.Rate)
			if err != nil || t <= 0 || r.ID != i.NativeID || t >= low {
				return fmt.Errorf("invalid realized funding history")
			}
			low = t
			if !w.Contains(t) {
				continue
			}
			var p market.Point
			p.Time, p.Sequence, p.Origin, p.Received, p.Price = t, t, "okx:realizedRate", c.now().UnixMilli(), rate.String()
			batch.Points = append(batch.Points, p)
		}
		if low < w.From || len(rows) < 400 {
			low = w.From
		}
		batch.Covered = []market.Span{{From: low, To: end}}
		if err := emit(batch); err != nil {
			return err
		}
		end = low
	}
	return nil
}

func (c *Client) delivery(ctx context.Context, i market.Instrument, w market.Window, emit func(market.Batch) error) error {
	if i.Expires == 0 || !w.Contains(i.Expires) {
		return fmt.Errorf("the range must contain the contract expiry")
	}
	var entries []struct {
		T       string `json:"ts"`
		Details []struct {
			ID    string `json:"insId"`
			Price string `json:"px"`
			Type  string `json:"type"`
		} `json:"details"`
	}
	params := url.Values{"instType": {i.Segment}, "instFamily": {i.Family}, "after": {strconv.FormatInt(i.Expires+1, 10)}}
	if err := c.ok(ctx, "/public/delivery-exercise-history", params, &entries); err != nil {
		return err
	}
	var final market.Point
	for _, entry := range entries {
		if number(entry.T) != i.Expires {
			continue
		}
		for _, d := range entry.Details {
			if d.ID != i.NativeID {
				continue
			}
			index, ok := market.Decimal(d.Price)
			if !ok || !index.IsPositive() {
				return fmt.Errorf("invalid delivery index")
			}
			if !confirmsOutcome(i, index, d.Type) {
				return fmt.Errorf("exchange settlement outcome does not match the contract and final index")
			}
			if final.Price != "" && final.Price != index.String() {
				return fmt.Errorf("conflicting exchange settlement values")
			}
			final.Price, final.Origin = index.String(), "okx:"+d.Type
		}
	}
	// The exchange can publish the final record after expiration. Missing
	// is not a zero payout, and a conflicting page must not commit a prefix.
	if final.Price == "" {
		return nil
	}
	final.Time, final.Sequence, final.Received = i.Expires, i.Expires, c.now().UnixMilli()
	return emit(market.Batch{Series: w.Series, Capture: false, Breaks: nil, Points: []market.Point{final}, Covered: []market.Span{w.Span}})
}

func confirmsOutcome(i market.Instrument, index decimal.Decimal, kind string) bool {
	if i.Segment == "FUTURES" {
		return kind == "delivery"
	}
	strike, ok := market.Decimal(i.Strike)
	if i.Segment != "OPTION" || !ok || !strike.IsPositive() || i.Option != "C" && i.Option != "P" {
		return false
	}
	itm := i.Option == "C" && index.GreaterThan(strike) || i.Option == "P" && index.LessThan(strike)
	return itm && kind == "exercised" || !itm && kind == "expired_otm"
}

// The options endpoint offers no historical cursor. Do not mark the time
// before its oldest returned trade as verified, even if the request worked.
func (c *Client) recentOptions(ctx context.Context, i market.Instrument, w market.Window, emit func(market.Batch) error) error {
	var rows []struct {
		Symbol string `json:"symbol"`
		ID     int64  `json:"tradeId"`
		Time   int64  `json:"time"`
		Price  string `json:"price"`
		Size   string `json:"qty"`
		Side   int    `json:"side"`
	}
	if err := c.bin(ctx, "OPTION", "/trades", url.Values{"symbol": {i.NativeID}, "limit": {"500"}}, 5, &rows); err != nil {
		return err
	}
	var batch market.Batch
	batch.Series = w.Series
	start := w.To
	for _, row := range rows {
		if row.Symbol != i.NativeID || row.ID <= 0 || row.Time <= 0 || (row.Side != 1 && row.Side != -1) {
			return fmt.Errorf("invalid options trade")
		}
		start = min(start, row.Time+1)
		if !w.Contains(row.Time) {
			continue
		}
		var p market.Point
		p.Sequence, p.Time, p.Received, p.Origin = row.ID, row.Time, c.now().UnixMilli(), "binance:option-recent"
		var err error
		if p.Price, err = numeric(row.Price, false); err != nil {
			return err
		}
		if p.Quantity, err = numeric(row.Size, false); err != nil {
			return err
		}
		p.Side = "buy"
		if row.Side < 0 {
			p.Side = "sell"
		}
		batch.Points = append(batch.Points, p)
	}
	if start < w.To {
		batch.Covered = []market.Span{{From: max(w.From, start), To: w.To}}
	}
	return emit(batch)
}
