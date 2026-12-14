// Package market describes public data without a private account or broker.
package market

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Exclusive upper bound of a UTC timestamp with a four-digit year.
const endOfUTC = 253402300800000

// Supported venue IDs, feed IDs and the duration of a minute in milliseconds.
const (
	OKX        = "okx"
	Binance    = "binance"
	Bars       = "1m"
	Trades     = "trades"
	Aggregates = "aggTrades"
	Marks      = "mark1m"
	Funding    = "funding"
	Delivery   = "delivery"
	Minute     = int64(time.Minute / time.Millisecond)
)

// Scope is a listing namespace, not a provider name. Native IDs may be
// shared by spot and margin, or by futures and spot.
type Scope struct {
	Venue   string `json:"venue"`
	Segment string `json:"segment"`
	Family  string `json:"family,omitempty"`
}

// Instrument retains the venue terms observed at discovery. Decimal fields
// are strings: neither JS numbers nor binary floats represent tick grids.
type Instrument struct {
	Scope
	Key               string     `json:"key"`
	NativeID          string     `json:"nativeId"`
	Category          string     `json:"category"`
	State             string     `json:"state"`
	Listed            bool       `json:"listed"`
	Observed          int64      `json:"observedAt"`                // Catalog check, including confirmed absence.
	RetainedTermsAt   int64      `json:"retainedTermsAt,omitempty"` // Last sighting when delisted, if known.
	ListedAt          int64      `json:"listedAt,omitempty"`
	ContinuousAt      int64      `json:"continuousAt,omitempty"`
	Expires           int64      `json:"expires,omitempty"`
	Base              string     `json:"base,omitempty"`
	Quote             string     `json:"quote,omitempty"`
	Settle            string     `json:"settle,omitempty"`
	ContractType      string     `json:"contractType,omitempty"`
	Face              string     `json:"face,omitempty"`
	FaceCurrency      string     `json:"faceCurrency,omitempty"`
	Multiplier        string     `json:"multiplier,omitempty"`
	Strike            string     `json:"strike,omitempty"`
	Option            string     `json:"option,omitempty"`
	Rule              string     `json:"rule,omitempty"`
	AssetClass        string     `json:"assetClass,omitempty"`
	Tick              string     `json:"tick,omitempty"`
	Step              string     `json:"step,omitempty"`
	Minimum           string     `json:"minimum,omitempty"`
	Maximum           string     `json:"maximum,omitempty"`
	MarketMinimum     string     `json:"marketMinimum,omitempty"`
	MarketMaximum     string     `json:"marketMaximum,omitempty"`
	MarketStep        string     `json:"marketStep,omitempty"`
	MinPrice          string     `json:"minPrice,omitempty"`
	MaxPrice          string     `json:"maxPrice,omitempty"`
	MinNotional       string     `json:"minNotional,omitempty"`
	MaxNotional       string     `json:"maxNotional,omitempty"`
	MarketCapUSDT     string     `json:"marketCapUsdt,omitempty"`
	MaxLimitUSD       string     `json:"maxLimitUsd,omitempty"`
	MaxMarketUSD      string     `json:"maxMarketUsd,omitempty"`
	MinMarketNotional string     `json:"minMarketNotional,omitempty"`
	MaxMarketNotional string     `json:"maxMarketNotional,omitempty"`
	BidUpper          string     `json:"bidUpper,omitempty"`
	BidLower          string     `json:"bidLower,omitempty"`
	AskUpper          string     `json:"askUpper,omitempty"`
	AskLower          string     `json:"askLower,omitempty"`
	BandMinutes       int        `json:"bandMinutes,omitempty"`
	NotionalMinutes   int        `json:"notionalMinutes,omitempty"`
	MaxOrders         int        `json:"maxOrders,omitempty"`
	TickBands         []TickBand `json:"tickBands,omitempty"`
	OrderTypes        []string   `json:"orderTypes,omitempty"`
	Feeds             []string   `json:"feeds"`
	Model             string     `json:"model"`
}

// TickBand specifies a price-dependent minimum price increment.
type TickBand struct {
	Min  string `json:"minPx"`
	Max  string `json:"maxPx"`
	Tick string `json:"tickSz"`
}

// Identity is stable across catalog refreshes. A listing family is only a
// discovery filter; the full instrument ID already encodes its expiry/strike.
func (s Scope) Identity(native string) string { return s.Venue + ":" + s.Segment + ":" + native }

// Clone isolates variable-size terms from reports and script callbacks.
func (i Instrument) Clone() Instrument {
	i.OrderTypes = slices.Clone(i.OrderTypes)
	i.TickBands = slices.Clone(i.TickBands)
	i.Feeds = slices.Clone(i.Feeds)
	return i
}

// HasSettlementTime requires a usable delivery point after the market opens.
// The archive must be able to query [expiry, expiry+1).
func (i Instrument) HasSettlementTime() bool {
	return i.Expires > max(int64(0), i.ListedAt, i.ContinuousAt) && i.Expires < endOfUTC
}

// RestrictDatedExecution applies the same model limits to a fresh listing
// and to a cached definition that may never be returned by the venue again.
func (i *Instrument) RestrictDatedExecution() {
	if i.Venue != OKX || (i.Category != "future" && i.Category != "option") || i.HasSettlementTime() {
		return
	}
	i.Model, i.Expires = "quotes", 0
	i.Feeds = slices.DeleteFunc(i.Feeds, func(feed string) bool { return feed == Delivery })
}

// TradableAt checks the actual listing interval when it is known.
func (i Instrument) TradableAt(t int64) bool {
	return t >= i.ListedAt && t >= i.ContinuousAt && (i.Expires == 0 || t < i.Expires)
}

// Live requires a current listing, open session and continuous trading.
func (i Instrument) Live(at int64) bool {
	return i.Listed && (i.State == "live" || i.State == "TRADING") && i.TradableAt(at)
}

// Supports reports whether the public client handles this feed.
func (i Instrument) Supports(feed string) bool { return slices.Contains(i.Feeds, feed) }

// Search selects one page of cached listings.
type Search struct {
	Scope
	Category       string
	Query          string
	IncludeRetired bool
	Limit, Offset  int32
}

// Listing describes the matching catalog entries and total.
type Listing struct {
	Items []Instrument `json:"items"`
	Total int64        `json:"total"`
}

// Series identifies one feed of one instrument.
type Series struct {
	Key  string `json:"key"`
	Feed string `json:"feed"`
}

// FundingSchedule brackets the current period with venue timestamps.
// Neither timestamp supplies a price or a realized funding rate.
type FundingSchedule struct {
	Previous int64
	Next     int64
}

// FundingPeriods lists the verified UTC intervals for regular OKX
// crypto swaps. A different schedule must not be interpreted as a zero rate.
func (s Series) FundingPeriods() []int64 {
	if s.Feed != Funding || !strings.HasPrefix(s.Key, OKX+":SWAP:") {
		return nil
	}
	const hour = 60 * Minute
	return []int64{8 * hour, 4 * hour, 2 * hour, hour}
}

// AdjacentFunding requires an entire supported period aligned to UTC.
// On a frequency change, the new period starts at a shared boundary.
func (s Series) AdjacentFunding(previous, next int64) bool {
	step := next - previous
	periods := s.FundingPeriods()
	return step > 0 && (len(periods) == 0 || slices.Contains(periods, step) && previous%step == 0)
}

// Span is half-open and uses UTC Unix milliseconds. Minute bars are indexed
// by open time, but the close (including volume) is not known until ReadyAt.
type Span struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// Contains tests membership without including the upper boundary.
func (s Span) Contains(t int64) bool { return s.From <= t && t < s.To }

// Empty reports a nonpositive interval.
func (s Span) Empty() bool { return s.From >= s.To }

// Window requests a time slice from a single feed.
type Window struct {
	Series
	Span
}

// Validate rejects invalid intervals and partial-minute requests.
func (w Window) Validate() error {
	if strings.TrimSpace(w.Key) == "" || w.From <= 0 || w.Empty() || w.To > endOfUTC {
		return fmt.Errorf("a market and valid UTC millisecond range are required")
	}
	switch w.Feed {
	case Bars, Marks:
		if w.From%Minute != 0 || w.To%Minute != 0 {
			return fmt.Errorf("align both boundaries to whole UTC minutes")
		}
	case Trades, Aggregates, Funding, Delivery:
	default:
		return fmt.Errorf("unknown market feed %q", w.Feed)
	}
	return nil
}

// Point is one complete, immutable observation. Sequence is numeric for
// sorting but a string on the wire so JS never rounds an exchange ID.
type Point struct {
	Time     int64  `json:"time"`
	Sequence int64  `json:"sequence,string"`
	Received int64  `json:"received"`
	Origin   string `json:"origin"`
	Price    string `json:"price"`
	Quantity string `json:"quantity,omitempty"`
	Side     string `json:"side,omitempty"`
	Open     string `json:"open,omitempty"`
	High     string `json:"high,omitempty"`
	Low      string `json:"low,omitempty"`
	FirstID  string `json:"firstId,omitempty"`
	LastID   string `json:"lastId,omitempty"`
}

// ReadyAt is the earliest time a strategy can know this observation.
func (p Point) ReadyAt(feed string) int64 {
	if feed == Bars || feed == Marks {
		return p.Time + Minute
	}
	return p.Time
}

// Cursor returns the inclusive end of the page through this point.
func (p Point) Cursor() Cursor { return Cursor{Time: p.Time, Sequence: p.Sequence} }

// Cursor breaks timestamp ties using the original sequence.
type Cursor struct {
	Time     int64 `json:"time"`
	Sequence int64 `json:"sequence,string"`
}

// Equal ignores arrival timestamps and transport. A second source can verify
// an event, never silently change its economic meaning.
func (p Point) Equal(other Point) bool {
	p.Received, p.Origin = other.Received, other.Origin
	return p == other
}

// SequenceBreak records the endpoints of an observed trade ID jump.
// Time coverage alone may not close it.
type SequenceBreak struct{ First, Last Point }

// Batch is a page of points and the intervals it completed.
type Batch struct {
	Series
	Capture bool
	Breaks  []SequenceBreak
	Points  []Point
	Covered []Span
}

// Slice contains one page of a window and its next cursor, if any.
type Slice struct {
	Window
	Items []Point `json:"items"`
	Gaps  []Span  `json:"gaps"`
	Next  *Cursor `json:"next,omitempty"`
}

// Summary reports the first and last actual observation in a feed.
type Summary struct {
	Series
	First int64 `json:"first"`
	Last  int64 `json:"last"`
	Count int64 `json:"count"`
}

// Inventory reports local series and the storage footprint including indexes.
type Inventory struct {
	Series []Summary `json:"series"`
	Bytes  int64     `json:"bytes"`
}

// Data identity and consistency failures are distinct from transport errors.
var (
	ErrUnknown  = errors.New("market not in local catalog")
	ErrConflict = errors.New("conflicting observation for the same instrument, feed and sequence")
	ErrSequence = errors.New("trade sequence contradicts event time")
)

// Store commits a batch and its proven coverage together, making partial
// downloads resumable. Read returns chronological points and the gaps for
// the whole requested window, independently of page boundaries.
type Store interface {
	SaveCatalog(context.Context, Scope, []Instrument, int64) error
	Search(context.Context, Search) (Listing, error)
	Instrument(context.Context, string) (Instrument, error)
	Append(context.Context, Batch) (int64, error)
	LastCapture(context.Context, Series) (*Point, error)
	Downloads(context.Context, Window) ([]Span, error)
	Pending(context.Context, Series) ([]Span, error)
	Missing(context.Context, Window) ([]Span, error)
	Read(context.Context, Window, Cursor, int32) (Slice, error)
	Inventory(context.Context, string) (Inventory, error)
}

// Quote is a best bid/ask snapshot. A missing side has no price, and a
// receipt timestamp never stands in for an absent exchange timestamp.
type Quote struct {
	Key      string `json:"key"`
	Time     int64  `json:"time,omitempty"`
	Received int64  `json:"received"`
	Bid      string `json:"bid,omitempty"`
	Ask      string `json:"ask,omitempty"`
	BidSize  string `json:"bidSize,omitempty"`
	AskSize  string `json:"askSize,omitempty"`
}
