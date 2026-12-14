package marketdata

import (
	"context"
	"fmt"
	"net/url"

	"github.com/coachpo/meltica/internal/domain/market"
)

// Quote reads a current public top of book. It never uses an indicative
// midpoint or zero as a substitute for missing liquidity.
func (c *Client) Quote(ctx context.Context, i market.Instrument) (market.Quote, error) {
	var q market.Quote
	q.Key = i.Key
	id := i.NativeID
	switch {
	case i.Venue == market.OKX:
		var rows []struct {
			ID      string `json:"instId"`
			Bid     string `json:"bidPx"`
			Ask     string `json:"askPx"`
			BidSize string `json:"bidSz"`
			AskSize string `json:"askSz"`
			Ts      string `json:"ts"`
		}
		if err := c.ok(ctx, "/market/ticker", url.Values{"instId": {id}}, &rows); err != nil {
			return q, err
		}
		if len(rows) != 1 || rows[0].ID != id {
			return q, fmt.Errorf("instrument quote unavailable")
		}
		r := rows[0]
		q.Time, q.Bid, q.Ask, q.BidSize, q.AskSize = number(r.Ts), r.Bid, r.Ask, r.BidSize, r.AskSize
	case i.Segment == "OPTION":
		var book struct {
			Bids [][]string `json:"bids"`
			Asks [][]string `json:"asks"`
			T    int64      `json:"T"`
		}
		if err := c.bin(ctx, i.Segment, "/depth", url.Values{"symbol": {id}, "limit": {"10"}}, 5, &book); err != nil {
			return q, err
		}
		q.Time = book.T
		if len(book.Bids) > 0 && len(book.Bids[0]) >= 2 {
			q.Bid, q.BidSize = book.Bids[0][0], book.Bids[0][1]
		}
		if len(book.Asks) > 0 && len(book.Asks[0]) >= 2 {
			q.Ask, q.AskSize = book.Asks[0][0], book.Asks[0][1]
		}
	default:
		type quote struct {
			ID      string `json:"symbol"`
			Bid     string `json:"bidPrice"`
			Ask     string `json:"askPrice"`
			BidSize string `json:"bidQty"`
			AskSize string `json:"askQty"`
			Time    int64  `json:"time"`
		}
		var row quote
		params := url.Values{"symbol": {id}}
		if i.Segment == "CM" {
			var rows []quote
			if err := c.bin(ctx, i.Segment, "/ticker/bookTicker", params, 2, &rows); err != nil {
				return q, err
			}
			if len(rows) != 1 {
				return q, fmt.Errorf("contract quote unavailable")
			}
			row = rows[0]
		} else if err := c.bin(ctx, i.Segment, "/ticker/bookTicker", params, 2, &row); err != nil {
			return q, err
		}
		if row.ID != id {
			return q, fmt.Errorf("unexpected quote symbol")
		}
		q.Time, q.Bid, q.Ask, q.BidSize, q.AskSize = row.Time, row.Bid, row.Ask, row.BidSize, row.AskSize
	}
	q.Received = c.now().UnixMilli()
	if !positive(q.AskSize) {
		q.Ask, q.AskSize = "", ""
	}
	if !positive(q.BidSize) {
		q.Bid, q.BidSize = "", ""
	}
	return q, nil
}
