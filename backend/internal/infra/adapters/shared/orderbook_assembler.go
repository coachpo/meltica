package shared

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/coachpo/meltica/internal/domain/schema"
)

// OrderBookDiff contains absolute replacement quantities. PreviousID identifies
// linked streams, whose sequence may reset while the chain stays continuous.
type OrderBookDiff struct {
	SequenceID uint64
	PreviousID *uint64
	Bids, Asks []schema.PriceLevel
	Timestamp  time.Time
}

// A numeric price key unifies equivalent prices. Preserve the original wire
// representation separately: it participates in venue checksums.
type level struct {
	price  decimal.Decimal
	wire   schema.PriceLevel
	remove bool
}

type bookChange struct {
	seq        uint64
	bids, asks []level
	at         time.Time
}

type bookSide map[string]level

// OrderBookAssembler retains full depth while limiting emitted snapshots.
type OrderBookAssembler struct {
	mu          sync.Mutex
	depth       int
	initialized bool
	bids, asks  bookSide
	pending     []bookChange
	lastSeq     uint64
	lastUpdate  time.Time
}

// NewOrderBookAssembler limits published depth per side; zero retains all levels.
func NewOrderBookAssembler(depth int) *OrderBookAssembler {
	book := new(OrderBookAssembler)
	book.depth = depth
	return book
}

// HasSnapshot reports whether the assembler has a valid initial book.
func (a *OrderBookAssembler) HasSnapshot() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.initialized
}

func parseLevels(input []schema.PriceLevel, diff bool) ([]level, error) {
	out := make([]level, 0, len(input))
	for _, v := range input {
		v.Price, v.Quantity = strings.TrimSpace(v.Price), strings.TrimSpace(v.Quantity)
		price, err := decimal.NewFromString(v.Price)
		if err != nil || !price.IsPositive() {
			return nil, fmt.Errorf("invalid book price %q", v.Price)
		}
		qty := decimal.Zero
		if v.Quantity != "" || !diff {
			qty, err = decimal.NewFromString(v.Quantity)
			if err != nil || qty.IsNegative() {
				return nil, fmt.Errorf("invalid quantity %q at price %q", v.Quantity, v.Price)
			}
		}
		out = append(out, level{price: price, wire: v, remove: qty.IsZero()})
	}
	return out, nil
}

func (s bookSide) apply(updates []level) {
	for _, v := range updates {
		key := v.price.String()
		if v.remove {
			delete(s, key)
		} else {
			s[key] = v
		}
	}
}

// ApplySnapshot replaces both sides atomically and replays buffered updates
// newer than the supplied venue sequence. Zero is a valid OKX sequence.
func (a *OrderBookAssembler) ApplySnapshot(seq uint64, snapshot schema.BookSnapshotPayload) (schema.BookSnapshotPayload, error) {
	bids, err := parseLevels(snapshot.Bids, false)
	if err != nil {
		return schema.BookSnapshotPayload{}, err
	}
	asks, err := parseLevels(snapshot.Asks, false)
	if err != nil {
		return schema.BookSnapshotPayload{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.bids, a.asks = make(bookSide, len(bids)), make(bookSide, len(asks))
	a.initialized = true
	a.applyLocked(bookChange{seq: seq, bids: bids, asks: asks, at: snapshot.LastUpdate})
	slices.SortStableFunc(a.pending, func(x, y bookChange) int { return cmp.Compare(x.seq, y.seq) })
	for _, change := range a.pending {
		if change.seq > a.lastSeq {
			a.applyLocked(change)
		}
	}
	a.pending = nil
	return a.snapshotLocked(seq), nil
}

// ApplyDiff applies a valid update to both sides, or leaves the book untouched.
func (a *OrderBookAssembler) ApplyDiff(diff OrderBookDiff) (schema.BookSnapshotPayload, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var empty schema.BookSnapshotPayload
	if diff.PreviousID != nil {
		if !a.initialized || *diff.PreviousID != a.lastSeq {
			return empty, false, fmt.Errorf("previous sequence %d does not match %d", *diff.PreviousID, a.lastSeq)
		}
		if diff.SequenceID == a.lastSeq && len(diff.Bids)+len(diff.Asks) == 0 {
			return empty, false, nil
		}
	} else if diff.SequenceID <= a.lastSeq {
		return empty, false, nil
	}
	bids, err := parseLevels(diff.Bids, true)
	if err != nil {
		return empty, false, err
	}
	asks, err := parseLevels(diff.Asks, true)
	if err != nil {
		return empty, false, err
	}
	change := bookChange{seq: diff.SequenceID, bids: bids, asks: asks, at: diff.Timestamp}
	if !a.initialized {
		a.pending = append(a.pending, change)
		return empty, false, nil
	}
	a.applyLocked(change)
	return a.snapshotLocked(diff.SequenceID), true, nil
}

func (a *OrderBookAssembler) applyLocked(change bookChange) {
	a.bids.apply(change.bids)
	a.asks.apply(change.asks)
	a.lastSeq = change.seq
	a.lastUpdate = change.at
}

func (a *OrderBookAssembler) snapshotLocked(first uint64) schema.BookSnapshotPayload {
	return schema.BookSnapshotPayload{
		Bids: a.bids.snapshot(a.depth, true), Asks: a.asks.snapshot(a.depth, false),
		Checksum: "", LastUpdate: a.lastUpdate, FirstUpdateID: first, FinalUpdateID: a.lastSeq,
	}
}

func (s bookSide) snapshot(depth int, bids bool) []schema.PriceLevel {
	levels := make([]level, 0, len(s))
	for _, v := range s {
		levels = append(levels, v)
	}
	slices.SortFunc(levels, func(x, y level) int {
		if bids {
			return y.price.Cmp(x.price)
		}
		return x.price.Cmp(y.price)
	})
	if depth > 0 && len(levels) > depth {
		levels = levels[:depth]
	}
	out := make([]schema.PriceLevel, len(levels))
	for i, v := range levels {
		out[i] = v.wire
	}
	return out
}
