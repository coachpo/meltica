// Package spot is the private cash-market contract. The simulator and
// archive deliberately do not implement or resolve these capabilities.
package spot

import (
	"context"
	"errors"
	"time"

	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/shopspring/decimal"
)

// Failure categories are safe for operator logs; never expose signed URLs.
var (
	ErrPrivate    = errors.New("private execution stream not ready")
	ErrSignal     = errors.New("originating feed no longer current")
	ErrMarket     = errors.New("current market reference unavailable")
	ErrAccount    = errors.New("spot account or trading permission unverified")
	ErrBalance    = errors.New("spot balance unverified")
	ErrDebit      = errors.New("outgoing transfer outcome unresolved for funding asset")
	ErrFunds      = errors.New("insufficient available spot balance")
	ErrUnresolved = errors.New("open order status unverified; reconcile before placing new orders")
	ErrRules      = errors.New("applicable instrument rules unavailable")
	ErrQuote      = errors.New("executable market valuation unavailable")
)

// Account identifies the authorized venue owner, not a local provider alias.
type Account struct {
	Owner, Wallet string
}

// Assessment records the exchange checks for one requested order. Market
// valuation is a per-base-unit price, required and available are asset amounts.
type Assessment struct {
	Asset                          string
	Required, Available, Valuation decimal.Decimal
	BalanceAt, QuoteAt             time.Time
}

// Venue isolates authenticated reads from the only possible write. Dispatch
// must invoke confirm immediately before issuing the private POST and must
// never retry it, even after an apparently interrupted response. Bind the
// returned venue ID before publishing a FULL report. An ID is not a fill
// or proof that the venue has reserved funds.
type Venue interface {
	ExecutionSession() uint64
	Current(schema.Signal) bool
	AccountOwner(context.Context) (string, error)
	Identify(context.Context) (Account, error)
	LookupSpot(context.Context, orderstore.Reservation) (schema.ExecReportPayload, error)
	Assess(context.Context, Account, schema.OrderRequest) (Assessment, error)
	Dispatch(ctx context.Context, req schema.OrderRequest, confirm func() error, bind func(string) error) error
}
