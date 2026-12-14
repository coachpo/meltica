package spot

import (
	"context"
	"fmt"
	"slices"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/spot"
)

// Status is an exact order lookup, not a match by size, time or price.
type Status struct {
	Provider      string `json:"provider"`
	ClientOrderID string `json:"clientOrderId"`
	Symbol        string `json:"symbol"`
	State         string `json:"state"`
	Issue         string `json:"issue,omitempty"`
}

// Result exposes every unresolved commitment to the authenticated caller.
type Result struct {
	Provider   string   `json:"provider"`
	Unresolved int      `json:"unresolved"`
	Orders     []Status `json:"orders"`
}

// Reconcile reads a venue even while new orders are halted. No submission,
// retry, cancellation, position change or strategy callback is scheduled.
func (c *Coordinator) Reconcile(ctx context.Context, provider string, venue spot.Venue) (Result, error) {
	var empty Result
	if c == nil || c.Ledger == nil || c.Accounts == nil {
		return empty, spot.ErrAccount
	}
	if venue == nil {
		return empty, spot.ErrPrivate
	}
	owner, err := venue.AccountOwner(ctx)
	if err != nil || owner == "" {
		return empty, spot.ErrAccount
	}
	release, err := c.Accounts.Acquire(ctx, owner)
	if err != nil {
		return empty, spot.ErrAccount
	}
	defer release()
	return c.reconcile(ctx, provider, venue, owner)
}

func (c *Coordinator) reconcile(ctx context.Context, provider string, venue spot.Venue, owner string) (Result, error) {
	result := Result{Provider: provider, Orders: []Status{}, Unresolved: 0}
	open, err := c.Ledger.Orders.OpenOrders(ctx, c.Ledger.Risk.PendingIDs())
	if err != nil {
		return result, fmt.Errorf("read open orders: %w", spot.ErrUnresolved)
	}
	for _, prior := range open {
		if prior.Provider != provider && prior.Owner != owner {
			continue
		}
		row := Status{Provider: prior.Provider, ClientOrderID: prior.ClientOrderID, Symbol: prior.Symbol, State: prior.State, Issue: ""}
		if prior.Owner != owner {
			row.Issue = "account_unverified"
		} else if prior.State == "PENDING" && (prior.AwaitingDispatch || c.Ledger.Risk.IsLocalRejection(prior.ClientOrderID)) {
			if err := c.Ledger.FinishLocalRejection(ctx, prior.Key); err != nil {
				row.Issue = "projection_unverified"
			} else {
				row.State = "REJECTED"
			}
		} else if prior.LocalRejection && prior.State == string(schema.ExecReportStateREJECTED) {
			c.Ledger.Risk.ReleaseOrder(prior.ClientOrderID)
		} else if state := schema.ExecReportState(prior.State); state.Terminal() {
			// Lost final commit acknowledgement. Project the authoritative
			// local result once; never submit or replay a strategy callback.
			report := new(schema.ExecReportPayload)
			report.ClientOrderID, report.State = prior.ClientOrderID, state
			report.FilledQuantity, report.AvgFillPrice = prior.Filled, prior.Average
			c.Ledger.Risk.HandleExecution(prior.OriginID, prior.Provider, prior.Symbol, *report)
		} else {
			if prior.ExternalReference == "" {
				prior.ExternalReference = c.Ledger.Risk.PendingReceipt(prior.ClientOrderID)
			}
			lookup := c.Ledger.BeginLookup(prior.Key)
			report, err := venue.LookupSpot(ctx, prior)
			if err != nil || !matches(prior, report) {
				row.Issue = "lookup_unverified"
			} else {
				if actual, err := lookup.Confirm(ctx, report); err != nil || actual == "" {
					row.Issue = "projection_unverified"
				} else {
					row.State = string(actual)
				}
			}
		}
		if row.Issue == "" && slices.Contains(c.Ledger.Risk.PendingIDs(), prior.ClientOrderID) {
			row.Issue = "projection_unverified"
		}
		if row.Issue != "" {
			result.Unresolved++
		}
		result.Orders = append(result.Orders, row)
	}
	return result, nil
}

func matches(prior orderstore.Reservation, r schema.ExecReportPayload) bool {
	var terms orderstore.Progress
	terms.Quantity, terms.Side, terms.Type, terms.Price = prior.Quantity, prior.Side, prior.Type, prior.Price
	terms.ExternalReference = prior.ExternalReference
	if r.ClientOrderID != prior.ClientOrderID || r.FilledQuantity == "" || !terms.Accepts(r) {
		return false
	}
	total, _ := funds.Amount(r.FilledQuantity)
	previous, ok := funds.Amount(prior.Filled)
	return ok && total.GreaterThanOrEqual(previous) && (r.State != schema.ExecReportStateACK || prior.State != "PARTIAL")
}
