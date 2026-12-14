// Package riskstore defines the durable state of the gateway's new-order
// gate. Strategy configuration and balance snapshots are not part of it.
package riskstore

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
)

// Projection binds an unverified transaction to a known fill lower bound.
type Projection struct {
	Disproved      string               `json:"disproved,omitempty"`
	TradeEnds      map[string]time.Time `json:"tradeEnds,omitempty"`
	Candidate      string               `json:"candidate,omitempty"`
	Boundaries     map[string]string    `json:"boundaries,omitempty"`
	Receipt        string               `json:"receipt,omitempty"`
	NeedsLookup    bool                 `json:"needsLookup,omitempty"`
	LocalRejection bool                 `json:"localRejection,omitempty"`
	Terminal       bool                 `json:"terminal"`
	Quantity       decimal.Decimal      `json:"quantity"`
}

// Checkpoint contains only operational state. Never persist venue error
// text or private account details in an operator-visible reason.
type Checkpoint struct {
	Interrupted bool
	Pending     map[string]Projection
	Latch       string
	Breaches    int
	Cooldown    time.Time
	Revision    string
}

// Journal belongs to one gateway process. Opening must exclude other
// writers and detect an interrupted session. Calls are serialized by risk.
type Journal interface {
	Open(context.Context) (Checkpoint, error)
	Save(context.Context, Checkpoint) error
	Verify(context.Context, string) error
	Close(context.Context, bool) error
}
