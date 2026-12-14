// Package funds models operator-initiated transfers within one account on
// one exchange. There is deliberately no address, external payee, network,
// sub-account, trading provider or automatic route in an instruction.
package funds

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"

	"github.com/shopspring/decimal"
)

// Wallet identities. Trading is the unified OKX trading account. A Binance
// PM account is a single destination, not three independent derivatives legs.
const (
	Funding    = "funding"
	Trading    = "trading"
	Spot       = "spot"
	Cross      = "cross"
	USDSeries  = "um"
	CoinSeries = "cm"
	Options    = "options"
	Portfolio  = "portfolio"
)

// Permission signals refer to the current account and API key, not to
// public trading symbols or a particular instrument's eligibility.
const (
	Granted     = "granted"
	Conditional = "conditional"
	Denied      = "denied"
	Unknown     = "unknown"
)

// Terminal and nonterminal results. Only a definitive rejection or a
// matching venue history entry may establish a terminal result.
const (
	Pending   = "pending"
	Succeeded = "succeeded"
	Failed    = "failed"
)

// Errors returned across the account boundary are intentionally free of
// exchange bodies, request URLs, headers, keys and signature material.
var (
	ErrReserved        = errors.New("unverified outgoing transfer or order for this wallet and asset")
	ErrUnavailable     = errors.New("account service unavailable")
	ErrCredentials     = errors.New("complete account credentials required")
	ErrUnknownProvider = errors.New("provider not found")
	ErrPermission      = errors.New("transfer permission unavailable")
	ErrRoute           = errors.New("unsupported internal account path")
	ErrInvalid         = errors.New("invalid transfer request")
	ErrBalance         = errors.New("available amount could not be verified")
	ErrInsufficient    = errors.New("insufficient available amount")
	ErrChanged         = errors.New("review expired or account changed")
	ErrConflict        = errors.New("transfer request ID already bound to different terms")
	ErrMissing         = errors.New("transfer record not found")
	ErrUnconfirmed     = errors.New("transfer result could not be confirmed")
	ErrStorage         = errors.New("transfer journal unavailable")
)

// Route is one direct move, not a series of intermediate transfers.
type Route struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Dependency identifies a strategy whose funding could be affected.
type Dependency struct {
	OriginID string `json:"originId"`
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Running  bool   `json:"running"`
	DryRun   bool   `json:"dryRun"`
}

// Profile exposes verified restrictions and a masked account label.
type Profile struct {
	Provider           string       `json:"provider"`
	Venue              string       `json:"venue"`
	Account            string       `json:"account"`
	Mode               string       `json:"mode"`
	SpotPermission     string       `json:"spotPermission"`
	TransferPermission string       `json:"transferPermission"`
	Wallets            []string     `json:"wallets"`
	Routes             []Route      `json:"routes"`
	Dependents         []Dependency `json:"dependents"`
}

// Account retains the verified identity privately. It must not be sent to
// a browser or stored with the public confirmation details.
type Account struct {
	Profile
	UID string `json:"-"`
}

// Intent captures exactly one transfer, in the currency's native units.
type Intent struct {
	Route
	Provider string `json:"provider"`
	Asset    string `json:"asset"`
	Amount   string `json:"amount"`
}

// Allowance is an observed upper bound, not a reservation or guarantee.
type Allowance struct {
	Available string `json:"available"`
	Basis     string `json:"basis"`
}

// Terms are fixed by a preview. An accepted preview cannot be retargeted.
type Terms struct {
	Intent
	Allowance
	ID         string       `json:"id"`
	Venue      string       `json:"venue"`
	Account    string       `json:"account"`
	Mode       string       `json:"mode"`
	Dependents []Dependency `json:"dependents"`
	Checked    int64        `json:"checked"`
	Expires    int64        `json:"expires"`
}

// Review carries a process-bound proof and requires a separate confirmation.
type Review struct {
	Terms
	Proof string `json:"proof"`
}

// Confirmation binds the submitted terms to an explicit operator action.
type Confirmation struct {
	Review  Review `json:"review"`
	Confirm bool   `json:"confirm"`
}

// Outcome is a venue acknowledgement, a verified final state, or uncertainty.
type Outcome struct {
	State   string `json:"state"`
	VenueID string `json:"venueId,omitempty"`
	Code    string `json:"code,omitempty"`
}

// Terminal reports whether an outcome can no longer change.
func (o Outcome) Terminal() bool { return o.State == Succeeded || o.State == Failed }

// Record survives provider removal and restart independently of credentials.
type Record struct {
	Terms
	Outcome
	Requested int64  `json:"requested"`
	Updated   int64  `json:"updated"`
	Owner     string `json:"-"`
	Claim     string `json:"-"`
	// Version orders committed states of this ID independently of wall
	// clock ties. An unsaved outcome retains the last known journal version.
	Version int64 `json:"journalVersion,string"`
}

// Client is a snapshot of one provider key. Only Issue may move funds.
// A failed transport must return an unknown outcome, never an invitation
// to repeat a write. Lookup must compare the exact original identifiers.
type Client interface {
	Inspect(context.Context) (Account, error)
	Available(context.Context, string, string) (Allowance, error)
	Issue(context.Context, Terms) Outcome
	Lookup(context.Context, Record) (Outcome, error)
}

// Filter selects a page of local transfer evidence. Unresolved returns
// both pending and unknown attempts, even if a provider has been removed.
type Filter struct {
	Provider, State, Query string
	Limit, Offset          int32
}

// Store implements a durable, exclusive claim before the single network
// submission, with compare-and-set updates for concurrent status checks.
type Store interface {
	// ClaimWithWriter must check ownership after admission to the same
	// transaction boundary used by Unresolved, before inserting the ID.
	ClaimWithWriter(context.Context, Record, func(context.Context) error) (bool, error)
	Get(context.Context, string) (Record, error)
	Update(context.Context, Record) (bool, error)
	List(context.Context, Filter) ([]Record, error)
	// Unresolved includes every open debit for the named connection aliases.
	Unresolved(context.Context, []string) ([]Record, error)
	UnsettledDebit(ctx context.Context, owner, wallet, asset, exceptID string, pending []string) (bool, error)
}

var assetCode = regexp.MustCompile(`^[A-Z0-9][A-Z0-9._-]{0,31}$`)
var plain = regexp.MustCompile(`^[0-9]{1,40}(\.[0-9]{1,36})?$`)

// Amount parses a nonnegative, nonexponential currency quantity.
func Amount(raw string) (decimal.Decimal, bool) {
	if !plain.MatchString(raw) {
		return decimal.Zero, false
	}
	n, err := decimal.NewFromString(raw)
	return n, err == nil
}

// Valid rejects missing terms and ambiguous decimal encodings before lookup.
func (i Intent) Valid() bool {
	amount, ok := Amount(i.Amount)
	return ok && amount.IsPositive() && assetCode.MatchString(i.Asset) && i.Provider != "" && i.From != "" && i.To != "" && i.From != i.To
}

// SameAmount compares venue and request quantities without float rounding.
func SameAmount(a, b string) bool {
	x, ok := Amount(a)
	y, valid := Amount(b)
	return ok && valid && x.Equal(y)
}

// OwnerKey matches one venue account across aliases and key rotations.
// It belongs to the private journal, never to public order metadata.
func OwnerKey(venue, uid string) string {
	if venue == "" || uid == "" {
		return ""
	}
	digest := sha256.Sum256([]byte(venue + "\x00" + uid))
	return hex.EncodeToString(digest[:])
}
