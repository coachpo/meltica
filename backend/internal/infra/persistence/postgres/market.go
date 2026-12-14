package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"

	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres/sqlc"
)

// MarketStore is independent of provider aliases and live order tables.
type MarketStore struct{ pool *pgxpool.Pool }

var _ market.Store = (*MarketStore)(nil)

// NewMarketStore uses the gateway migration set and the given pool.
func NewMarketStore(pool *pgxpool.Pool) *MarketStore { return &MarketStore{pool: pool} }

// SaveCatalog reconciles one successful discovery without deleting history.
func (s *MarketStore) SaveCatalog(ctx context.Context, scope market.Scope, items []market.Instrument, at int64) error {
	keys := make([]string, 0, len(items))
	for _, i := range items {
		if i.NativeID == "" || i.Key != scope.Identity(i.NativeID) || i.Venue != scope.Venue || i.Segment != scope.Segment || scope.Family != "" && scope.Family != i.Family {
			return fmt.Errorf("market %q does not belong to the requested listing", i.Key)
		}
		keys = append(keys, i.Key)
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return fmt.Errorf("encode markets: %w", err)
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.RetireMissingMarkets(ctx, sqlc.RetireMissingMarketsParams{Venue: scope.Venue, Segment: scope.Segment, Family: scope.Family, ActiveKeys: keys, ObservedMs: at}); err != nil {
			return fmt.Errorf("retire instruments: %w", err)
		}
		if len(items) > 0 {
			if err := q.SaveMarkets(ctx, sqlc.SaveMarketsParams{Definitions: raw, ObservedMs: at}); err != nil {
				return fmt.Errorf("store listings: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("save catalog: %w", err)
	}
	return nil
}

func decodeMarket(data []byte, observed int64, listed bool) (market.Instrument, error) {
	var item market.Instrument
	if err := json.Unmarshal(data, &item); err != nil {
		return item, fmt.Errorf("read market definition: %w", err)
	}
	item.Observed, item.Listed = observed, listed
	item.RestrictDatedExecution()
	return item, nil
}

// Search returns matching native IDs in stable venue/segment order.
func (s *MarketStore) Search(ctx context.Context, f market.Search) (market.Listing, error) {
	var result market.Listing
	rows, err := sqlc.New(s.pool).SearchMarkets(ctx, sqlc.SearchMarketsParams{
		Venue: f.Venue, Segment: f.Segment, Category: f.Category, Family: f.Family, QueryText: f.Query, IncludeRetired: f.IncludeRetired, PageOffset: f.Offset, PageSize: f.Limit,
	})
	if err != nil {
		return result, fmt.Errorf("search markets: %w", err)
	}
	result.Items = make([]market.Instrument, 0, len(rows))
	for _, row := range rows {
		result.Total = row.Total
		// An empty page still has one row with only the filtered count.
		if row.Definition == nil {
			continue
		}
		item, err := decodeMarket(row.Definition, row.ObservedMs.Int64, row.Listed.Bool)
		if err != nil {
			return result, err
		}
		result.Items = append(result.Items, item)
	}
	return result, nil
}

// Instrument includes retired definitions for replay of earlier periods.
func (s *MarketStore) Instrument(ctx context.Context, key string) (market.Instrument, error) {
	row, err := sqlc.New(s.pool).GetMarket(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return market.Instrument{}, market.ErrUnknown
	}
	if err != nil {
		return market.Instrument{}, fmt.Errorf("load market: %w", err)
	}
	return decodeMarket(row.Definition, row.ObservedMs, row.Listed)
}

func eventsArgs(b market.Batch) (sqlc.AppendMarketEventsParams, error) {
	n := len(b.Points)
	args := sqlc.AppendMarketEventsParams{
		Key: b.Key, Feed: b.Feed,
		Ids: make([]int64, 0, n), TimesMs: make([]int64, 0, n), Arrivals: make([]int64, 0, n),
		Origins: make([]string, 0, n), Prices: make([]string, 0, n), Quantities: make([]string, 0, n),
		Sides: make([]string, 0, n), Opens: make([]string, 0, n), Highs: make([]string, 0, n),
		Lows: make([]string, 0, n), Starts: make([]string, 0, n), Ends: make([]string, 0, n),
	}
	seen := make(map[int64]int, len(b.Points))
	for index, p := range b.Points {
		if prev, ok := seen[p.Sequence]; ok {
			if !p.Equal(b.Points[prev]) {
				return args, market.ErrConflict
			}
			continue
		}
		seen[p.Sequence] = index
		args.Ids = append(args.Ids, p.Sequence)
		args.TimesMs = append(args.TimesMs, p.Time)
		args.Arrivals = append(args.Arrivals, p.Received)
		args.Origins = append(args.Origins, p.Origin)
		args.Prices = append(args.Prices, p.Price)
		args.Quantities = append(args.Quantities, p.Quantity)
		args.Sides = append(args.Sides, p.Side)
		args.Opens = append(args.Opens, p.Open)
		args.Highs = append(args.Highs, p.High)
		args.Lows = append(args.Lows, p.Low)
		args.Starts = append(args.Starts, p.FirstID)
		args.Ends = append(args.Ends, p.LastID)
	}
	return args, nil
}

// Append atomically rejects conflicting observations and commits progress.
func (s *MarketStore) Append(ctx context.Context, b market.Batch) (int64, error) {
	args, err := eventsArgs(b)
	if err != nil {
		return 0, err
	}
	var wrote int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		// Serialize conflict checks for a market across REST backfill and WS.
		if _, err := q.LockMarket(ctx, b.Key); err != nil {
			return fmt.Errorf("lock market: %w", err)
		}
		if len(args.Ids) > 0 {
			result, err := q.AppendMarketEvents(ctx, args)
			if err != nil {
				return fmt.Errorf("append market batch: %w", err)
			}
			if result.Conflict {
				return market.ErrConflict
			}
			wrote = result.Written
			if b.Capture {
				if err := q.AdvanceCapture(ctx, sqlc.AdvanceCaptureParams{Key: b.Key, Feed: b.Feed, Sequence: args.Ids[len(args.Ids)-1]}); err != nil {
					return fmt.Errorf("advance live cursor: %w", err)
				}
			}
		}
		for _, jump := range b.Breaks {
			f, l := jump.First, jump.Last
			if l.Time < f.Time {
				return market.ErrSequence
			}
			if err := q.RecordMarketBreak(ctx, sqlc.RecordMarketBreakParams{Key: b.Key, Feed: b.Feed, FirstID: f.Sequence, LastID: l.Sequence, StartMs: f.Time, EndMs: l.Time + 1}); err != nil {
				return fmt.Errorf("record sequence break: %w", err)
			}
		}
		if len(b.Covered) > 0 {
			var coverage sqlc.AddMarketCoverageParams
			coverage.Key, coverage.Feed = b.Key, b.Feed
			for _, span := range b.Covered {
				coverage.Starts = append(coverage.Starts, span.From)
				coverage.Ends = append(coverage.Ends, span.To)
			}
			if err := q.AddMarketCoverage(ctx, coverage); err != nil {
				return fmt.Errorf("record market coverage: %w", err)
			}
		}
		if b.Feed == market.Trades || b.Feed == market.Aggregates {
			start, end := int64(math.MaxInt64), int64(0)
			for _, at := range args.TimesMs {
				start, end = min(start, at), max(end, at+1)
			}
			for _, span := range b.Covered {
				start, end = min(start, span.From), max(end, span.To)
			}
			if start >= end {
				return nil
			}
			if wrote > 0 || len(b.Covered) > 0 {
				reversed, err := q.CheckMarketContinuity(ctx, sqlc.CheckMarketContinuityParams{Key: b.Key, Feed: b.Feed, StartMs: start, EndMs: end})
				if err != nil {
					return fmt.Errorf("verify merged archive sequence: %w", err)
				}
				if reversed {
					return market.ErrSequence
				}
			}
			if err := q.ResolveMarketBreaks(ctx, sqlc.ResolveMarketBreaksParams{Key: b.Key, Feed: b.Feed, StartMs: start, EndMs: end}); err != nil {
				return fmt.Errorf("verify archive sequences: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("store market events: %w", err)
	}
	return wrote, nil
}

func missingRanges(ctx context.Context, q *sqlc.Queries, w market.Window, pendingOnly bool) ([]market.Span, error) {
	rows, err := q.MissingMarketRanges(ctx, sqlc.MissingMarketRangesParams{Key: w.Key, Feed: w.Feed, StartMs: w.From, EndMs: w.To, FundingPeriods: w.FundingPeriods(), PendingOnly: pendingOnly})
	if err != nil {
		return nil, fmt.Errorf("read market coverage: %w", err)
	}
	gaps := make([]market.Span, 0, len(rows))
	for _, row := range rows {
		gaps = append(gaps, market.Span{From: row.StartMs, To: row.EndMs})
	}
	return gaps, nil
}

// Missing returns unverified intervals in ascending order.
func (s *MarketStore) Missing(ctx context.Context, w market.Window) ([]market.Span, error) {
	return missingRanges(ctx, sqlc.New(s.pool), w, false)
}

// Read takes page contents and missing intervals from one database snapshot.
func (s *MarketStore) Read(ctx context.Context, w market.Window, after market.Cursor, limit int32) (market.Slice, error) {
	var out market.Slice
	if limit <= 0 || limit == math.MaxInt32 {
		return out, fmt.Errorf("invalid page size")
	}
	out.Window = w
	var options pgx.TxOptions
	options.IsoLevel, options.AccessMode = pgx.RepeatableRead, pgx.ReadOnly
	err := pgx.BeginTxFunc(ctx, s.pool, options, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		gaps, err := missingRanges(ctx, q, w, false)
		if err != nil {
			return err
		}
		out.Gaps = gaps
		return readPage(ctx, tx, &out, after, limit)
	})
	if err != nil {
		return out, fmt.Errorf("read archive: %w", err)
	}
	return out, nil
}

// Read directly into domain fields: materializing a second, growable
// slice of every DB row is expensive on long replay and backtest windows.
// This bounded scan runs in the same snapshot as missingRanges.
const marketPage = `
SELECT sequence, event_ms, received_ms, origin, price, quantity, side,
       open_px, high_px, low_px, first_id, last_id
FROM market_events
WHERE instrument_key = $1 AND feed = $2
  AND event_ms >= $3 AND event_ms < $4
  AND (event_ms,sequence) > ($5,$6)
ORDER BY event_ms,sequence LIMIT $7
`

func readPage(ctx context.Context, tx pgx.Tx, out *market.Slice, after market.Cursor, limit int32) error {
	rows, err := tx.Query(ctx, marketPage, out.Key, out.Feed, out.From, out.To, after.Time, after.Sequence, limit+1)
	if err != nil {
		return fmt.Errorf("query market page: %w", err)
	}
	// Only complete minute feeds have a known cardinality. A large limit
	// on an empty or sparse trade feed must not itself allocate a full page.
	var capacity int64
	if (out.Feed == market.Bars || out.Feed == market.Marks) && len(out.Gaps) == 0 {
		start := out.From
		if after.Time >= start {
			start = after.Time + market.Minute
		}
		capacity = min(int64(limit), max(0, (out.To-start)/market.Minute))
	}
	out.Items = make([]market.Point, 0, capacity)
	var p market.Point
	fields := []any{&p.Sequence, &p.Time, &p.Received, &p.Origin, &p.Price, &p.Quantity, &p.Side, &p.Open, &p.High, &p.Low, &p.FirstID, &p.LastID}
	_, err = pgx.ForEachRow(rows, fields, func() error {
		if len(out.Items) == int(limit) {
			cursor := out.Items[len(out.Items)-1].Cursor()
			out.Next = &cursor
			return nil
		}
		// A trade page may contain hundreds of thousands of large points.
		// Grow only on demand, but avoid repeatedly copying a nearly full page.
		if n := len(out.Items); n > 0 && n == cap(out.Items) {
			grown := make([]market.Point, n, n+min(n, int(limit)-n))
			copy(grown, out.Items)
			out.Items = grown
		}
		out.Items = append(out.Items, p)
		return nil
	})
	if err != nil {
		return fmt.Errorf("scan market events: %w", err)
	}
	return nil
}

// Inventory returns item counts per market and the full archive size.
func (s *MarketStore) Inventory(ctx context.Context, key string) (market.Inventory, error) {
	var out market.Inventory
	q := sqlc.New(s.pool)
	rows, err := q.MarketInventory(ctx, key)
	if err != nil {
		return out, fmt.Errorf("market inventory: %w", err)
	}
	out.Series = make([]market.Summary, 0, len(rows))
	for _, row := range rows {
		out.Series = append(out.Series, market.Summary{Series: market.Series{Key: row.InstrumentKey, Feed: row.Feed}, First: row.FirstMs, Last: row.LastMs, Count: row.Items})
	}
	out.Bytes, err = q.MarketFootprint(ctx)
	if err != nil {
		return out, fmt.Errorf("market footprint: %w", err)
	}
	return out, nil
}

func marketPoint(row sqlc.MarketEvent) market.Point {
	return market.Point{
		Time: row.EventMs, Received: row.ReceivedMs, Sequence: row.Sequence, Origin: row.Origin,
		Price: row.Price, Quantity: row.Quantity, Side: row.Side, Open: row.OpenPx, High: row.HighPx, Low: row.LowPx,
		FirstID: row.FirstID, LastID: row.LastID,
	}
}

// LastCapture returns the durable live watermark, never a backfilled tick.
func (s *MarketStore) LastCapture(ctx context.Context, series market.Series) (*market.Point, error) {
	row, err := sqlc.New(s.pool).LastCapture(ctx, sqlc.LastCaptureParams{Key: series.Key, Feed: series.Feed})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read capture cursor: %w", err)
	}
	point := marketPoint(row)
	return &point, nil
}

// Downloads identifies uncovered time pages and unresolved sequence holes,
// without restarting completed pages in a larger replay barrier.
func (s *MarketStore) Downloads(ctx context.Context, w market.Window) ([]market.Span, error) {
	if w.Feed == market.Funding {
		return s.Missing(ctx, w)
	}
	rows, err := sqlc.New(s.pool).MarketDownloads(ctx, sqlc.MarketDownloadsParams{Key: w.Key, Feed: w.Feed, StartMs: w.From, EndMs: w.To})
	if err != nil {
		return nil, fmt.Errorf("read download gaps: %w", err)
	}
	out := make([]market.Span, 0, len(rows))
	for _, row := range rows {
		out = append(out, market.Span{From: row.StartMs, To: row.EndMs})
	}
	return out, nil
}

// Pending returns repair spans for a recorder. Both a complete sequence
// and time coverage are required to clear an interrupted repair.
func (s *MarketStore) Pending(ctx context.Context, series market.Series) ([]market.Span, error) {
	return missingRanges(ctx, sqlc.New(s.pool), market.Window{Series: series, Span: market.Span{From: 0, To: 0}}, true)
}
