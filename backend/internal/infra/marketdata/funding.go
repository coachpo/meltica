package marketdata

import (
	"context"
	"fmt"
	"net/url"

	"github.com/coachpo/meltica/internal/domain/market"
)

// FundingSchedule reports the two observed boundaries, not the forecast for
// the following period. Subtracting a forecast interval could skip a change
// of frequency, so an unavailable previous boundary is not guessed.
func (c *Client) FundingSchedule(ctx context.Context, i market.Instrument) (market.FundingSchedule, error) {
	var empty market.FundingSchedule
	if i.Venue != market.OKX || i.Segment != "SWAP" {
		return empty, fmt.Errorf("no funding schedule for this contract")
	}
	var rows []struct {
		ID       string `json:"instId"`
		Previous string `json:"prevFundingTime"`
		Next     string `json:"fundingTime"`
	}
	if err := c.ok(ctx, "/public/funding-rate", url.Values{"instId": {i.NativeID}}, &rows); err != nil {
		return empty, err
	}
	if len(rows) != 1 || rows[0].ID != i.NativeID {
		return empty, fmt.Errorf("invalid funding schedule")
	}
	schedule := market.FundingSchedule{Previous: number(rows[0].Previous), Next: number(rows[0].Next)}
	if schedule.Previous <= 0 || schedule.Next <= schedule.Previous {
		return empty, fmt.Errorf("funding boundaries unavailable")
	}
	return schedule, nil
}
