package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	json "github.com/goccy/go-json"

	"github.com/coachpo/meltica/internal/domain/outboxstore"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres/sqlc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// OutboxStore persists events destined for the event bus outbox.
type OutboxStore struct {
	pool    *pgxpool.Pool
	queries *sqlc.Queries
}

// NewOutboxStore constructs an OutboxStore backed by the provided pool.
func NewOutboxStore(pool *pgxpool.Pool) *OutboxStore {
	if pool == nil {
		return &OutboxStore{
			pool:    nil,
			queries: nil,
		}
	}
	return &OutboxStore{
		pool:    pool,
		queries: sqlc.New(pool),
	}
}

const (
	defaultOutboxLimit = 128
	maxOutboxLimit     = 1024
)

func (s *OutboxStore) ensureQueries() (*sqlc.Queries, error) {
	if s.pool == nil || s.queries == nil {
		return nil, fmt.Errorf("outbox store: nil pool")
	}
	return s.queries, nil
}

// Enqueue persists one handoff in a single statement. The database, not
// RETURNING order or consecutive sequence numbers, assigns each ID.
func (s *OutboxStore) Enqueue(ctx context.Context, events ...outboxstore.Event) ([]int64, error) {
	if _, err := s.ensureQueries(); err != nil {
		return nil, err
	}
	n := len(events)
	positions := make(map[string]int, n)
	args := sqlc.EnqueueEventsParams{
		Kinds: make([]string, n), Identifiers: make([]string, n), EventTypes: make([]string, n),
		Payloads: make([]string, n), Headers: make([]string, n), Available: make([]pgtype.Timestamptz, n),
	}
	for i, e := range events {
		args.Kinds[i] = strings.TrimSpace(e.AggregateType)
		id := strings.TrimSpace(e.AggregateID)
		args.Identifiers[i] = id
		args.EventTypes[i] = strings.TrimSpace(e.EventType)
		args.Payloads[i] = strings.TrimSpace(string(e.Payload))
		if args.Kinds[i] == "" || id == "" || args.EventTypes[i] == "" || args.Payloads[i] == "" {
			return nil, fmt.Errorf("outbox store: aggregate type, id, event type and payload required: %w", outboxstore.ErrInvalidBatch)
		}
		if _, exists := positions[id]; exists {
			return nil, fmt.Errorf("outbox store: repeated aggregate id: %w", outboxstore.ErrInvalidBatch)
		}
		positions[id] = i
		headers, err := encodeMap(e.Headers)
		if err != nil {
			return nil, fmt.Errorf("outbox store: encode headers: %w: %w", err, outboxstore.ErrInvalidBatch)
		}
		args.Headers[i] = string(headers)
		at := e.AvailableAt
		if at.IsZero() {
			at = time.Now()
		}
		args.Available[i] = pgtype.Timestamptz{Time: at, InfinityModifier: pgtype.Finite, Valid: true}
	}
	// Acquire explicitly: a pool outage before the first statement must
	// not turn a single failed attempt into a loss of the remaining trades.
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("outbox store: acquire: %w: %w", err, outboxstore.ErrNotSent)
	}
	defer conn.Release()
	rows, err := sqlc.New(conn).EnqueueEvents(ctx, args)
	if err != nil {
		if pgconn.SafeToRetry(err) {
			return nil, fmt.Errorf("outbox store: send: %w: %w", err, outboxstore.ErrNotSent)
		}
		// SQLSTATE class 22 is a server-side data exception. A transport
		// failure or an incomplete reply is not proof of rollback.
		var pg *pgconn.PgError
		if errors.As(err, &pg) && strings.HasPrefix(pg.Code, "22") {
			return nil, fmt.Errorf("outbox store: enqueue: %w: %w", err, outboxstore.ErrInvalidBatch)
		}
		return nil, fmt.Errorf("outbox store: enqueue: %w", err)
	}
	return matchOutboxIDs(positions, rows)
}

func matchOutboxIDs(positions map[string]int, rows []sqlc.EnqueueEventsRow) ([]int64, error) {
	ids := make([]int64, len(positions))
	for _, row := range rows {
		i, ok := positions[row.AggregateID]
		if !ok || ids[i] != 0 || row.ID == 0 {
			return nil, fmt.Errorf("outbox store: unmatched enqueue result")
		}
		ids[i] = row.ID
	}
	if len(ids) != len(rows) {
		return nil, fmt.Errorf("outbox store: incomplete enqueue result")
	}
	return ids, nil
}

// ClaimPending atomically claims replay-ready events for one replay worker lease.
func (s *OutboxStore) ClaimPending(ctx context.Context, limit int, lease time.Duration) ([]outboxstore.EventRecord, error) {
	if _, err := s.ensureQueries(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = defaultOutboxLimit
	} else if limit > maxOutboxLimit {
		limit = maxOutboxLimit
	}
	if lease <= 0 {
		lease = time.Minute
	}
	var txOpts pgx.TxOptions
	txOpts.IsoLevel = pgx.ReadCommitted
	txOpts.AccessMode = pgx.ReadWrite
	txOpts.DeferrableMode = pgx.NotDeferrable
	txOpts.BeginQuery = ""
	txOpts.CommitQuery = ""
	tx, err := s.pool.BeginTx(ctx, txOpts)
	if err != nil {
		return nil, fmt.Errorf("outbox store: begin claim transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var leaseInterval pgtype.Interval
	leaseInterval.Microseconds = lease.Microseconds()
	leaseInterval.Valid = true
	leaseInterval.Days = 0
	leaseInterval.Months = 0
	rows, err := s.queries.WithTx(tx).ClaimPendingEvents(ctx, sqlc.ClaimPendingEventsParams{
		Lease: leaseInterval,
		Limit: boundedInt32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("outbox store: claim pending: %w", err)
	}
	records := make([]outboxstore.EventRecord, 0, len(rows))
	for _, row := range rows {
		record, err := convertOutboxRecord(row)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("outbox store: commit claim transaction: %w", err)
	}
	return records, nil
}

// MarkDelivered confirms a set of published rows without reopening quarantined rows.
func (s *OutboxStore) MarkDelivered(ctx context.Context, ids ...int64) error {
	q, err := s.ensureQueries()
	if err != nil {
		return err
	}
	n, err := q.MarkEventsDelivered(ctx, ids)
	if err != nil {
		return fmt.Errorf("outbox store: mark delivered: %w", err)
	}
	if n != int64(len(ids)) {
		return fmt.Errorf("outbox store: confirmed %d of %d markers: %w", n, len(ids), pgx.ErrNoRows)
	}
	return nil
}

// Quarantine retains contradictory evidence outside the delivery queue.
// A stale attempt cannot reopen an already delivered or quarantined row.
func (s *OutboxStore) Quarantine(ctx context.Context, id int64, lastError string) error {
	q, err := s.ensureQueries()
	if err != nil {
		return err
	}
	if err := q.QuarantineEvent(ctx, sqlc.QuarantineEventParams{ID: id, LastError: strings.TrimSpace(lastError)}); err != nil {
		return fmt.Errorf("outbox store: quarantine: %w", err)
	}
	return nil
}

// MarkFailed records a failed publish attempt and schedules a retry.
func (s *OutboxStore) MarkFailed(ctx context.Context, id int64, lastError string) error {
	q, err := s.ensureQueries()
	if err != nil {
		return err
	}
	if _, err := q.ResetEventForRetry(ctx, sqlc.ResetEventForRetryParams{
		LastError: strings.TrimSpace(lastError),
		ID:        id,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("outbox store: mark failed: %w", err)
	}
	return nil
}

// Delete removes an outbox entry by identifier.
func (s *OutboxStore) Delete(ctx context.Context, id int64) error {
	q, err := s.ensureQueries()
	if err != nil {
		return err
	}
	if err := q.DeleteEvent(ctx, id); err != nil {
		return fmt.Errorf("outbox store: delete: %w", err)
	}
	return nil
}

func convertOutboxRecord(row sqlc.EventsOutbox) (outboxstore.EventRecord, error) {
	var (
		payloadJSON = append([]byte(nil), row.Payload...)
		headerJSON  = append([]byte(nil), row.Headers...)
	)
	var record outboxstore.EventRecord
	record.ID = row.ID
	record.AggregateType = row.AggregateType
	record.AggregateID = row.AggregateID
	record.EventType = row.EventType
	record.Payload = json.RawMessage(payloadJSON)
	record.AvailableAt = row.AvailableAt.Time
	record.Attempts = int(row.Attempts)
	record.Status = row.Status
	record.Delivered = row.Delivered
	record.CreatedAt = row.CreatedAt.Time
	if row.PublishedAt.Valid {
		t := row.PublishedAt.Time
		record.PublishedAt = &t
	}
	if row.ClaimedAt.Valid {
		t := row.ClaimedAt.Time
		record.ClaimedAt = &t
	}
	if row.LastError.Valid {
		record.LastError = row.LastError.String
	}
	headers, err := decodeMap(headerJSON)
	if err != nil {
		return outboxstore.EventRecord{}, fmt.Errorf("outbox store: decode headers: %w", err)
	}
	record.Headers = headers
	return record, nil
}

func encodeMap(value map[string]any) ([]byte, error) {
	if len(value) == 0 {
		return []byte("{}"), nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("json marshal: %w", err)
	}
	return data, nil
}

func decodeMap(raw []byte) (map[string]any, error) {
	if len(raw) == 0 {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("json unmarshal: %w", err)
	}
	return out, nil
}

var _ outboxstore.Store = (*OutboxStore)(nil)

func boundedInt32(value int) int32 {
	if value > math.MaxInt32 {
		return math.MaxInt32
	}
	if value < math.MinInt32 {
		return math.MinInt32
	}
	return int32(value)
}
