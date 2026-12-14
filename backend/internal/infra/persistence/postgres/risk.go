package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	json "github.com/goccy/go-json"

	"github.com/coachpo/meltica/internal/domain/riskstore"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres/sqlc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// RiskJournal holds the session lock on a dedicated connection. A pooled
// query cannot substitute for it: losing this connection loses the lease.
type RiskJournal struct {
	pool     *pgxpool.Pool
	conn     *pgx.Conn
	revision string
}

// NewRiskJournal creates an unopened single-writer journal.
func NewRiskJournal(pool *pgxpool.Pool) *RiskJournal {
	return &RiskJournal{pool: pool, conn: nil, revision: ""}
}

// Open marks this session dirty before the first provider can start.
func (j *RiskJournal) Open(ctx context.Context) (riskstore.Checkpoint, error) {
	var state riskstore.Checkpoint
	pooled, err := j.pool.Acquire(ctx)
	if err != nil {
		return state, fmt.Errorf("open order gate: %w", err)
	}
	conn := pooled.Hijack()
	defer func() {
		if j.conn == nil {
			_ = conn.Close(ctx)
		}
	}()
	q := sqlc.New(conn)
	locked, err := q.LockOrderGate(ctx)
	if err != nil {
		return state, fmt.Errorf("lock order gate: %w", err)
	}
	if !locked {
		return state, errors.New("another gateway owns the order gate")
	}
	state.Interrupted, err = q.OrderGateUnclean(ctx)
	if err != nil {
		return state, fmt.Errorf("read previous gate status: %w", err)
	}
	row, err := q.OpenOrderGate(ctx)
	if err != nil {
		return state, fmt.Errorf("restore order gate: %w", err)
	}
	if row.CooldownUntil != "" {
		state.Cooldown, err = time.Parse(time.RFC3339Nano, row.CooldownUntil)
		if err != nil {
			return state, fmt.Errorf("restore risk cooldown: %w", err)
		}
	}
	if err := json.Unmarshal(row.Pending, &state.Pending); err != nil {
		return state, fmt.Errorf("read pending projections: %w", err)
	}
	for id, progress := range state.Pending {
		if id == "" || progress.Quantity.IsNegative() {
			return state, fmt.Errorf("invalid pending commitment")
		}
	}
	state.Latch, state.Breaches, state.Revision = row.Latch, int(row.Breaches), row.Revision
	j.conn, j.revision = conn, state.Revision
	return state, nil
}

// Save checkpoints counted events and latch transitions under the lease.
func (j *RiskJournal) Save(ctx context.Context, state riskstore.Checkpoint) error {
	until := ""
	if !state.Cooldown.IsZero() {
		until = state.Cooldown.UTC().Format(time.RFC3339Nano)
	}
	payload, err := json.Marshal(state.Pending)
	if err != nil {
		return fmt.Errorf("marshal projection checkpoint: %w", err)
	}
	rows, err := sqlc.New(j.conn).CheckpointOrderGate(ctx, sqlc.CheckpointOrderGateParams{
		Pending:  payload,
		Expected: j.revision, Revision: state.Revision, Latch: state.Latch, Breaches: int64(state.Breaches), CooldownUntil: until,
	})
	if err != nil {
		return fmt.Errorf("save order gate: %w", err)
	}
	if rows != 1 {
		return errors.New("order gate changed outside this gateway")
	}
	j.revision = state.Revision
	return nil
}

// Verify probes the owning session before a live order is released.
func (j *RiskJournal) Verify(ctx context.Context, revision string) error {
	valid, err := sqlc.New(j.conn).VerifyOrderGate(ctx, revision)
	if err != nil {
		return fmt.Errorf("verify order gate: %w", err)
	}
	if !valid {
		return errors.New("order gate not current")
	}
	return nil
}

// Close releases the session. A failed drain or lost write must not be
// marked clean. The next owner will require an explicit operator decision.
func (j *RiskJournal) Close(ctx context.Context, clean bool) error {
	var failure error
	if clean {
		rows, err := sqlc.New(j.conn).CloseOrderGate(ctx, j.revision)
		if err != nil {
			failure = fmt.Errorf("close order gate: %w", err)
		} else if rows != 1 {
			failure = errors.New("order gate not current")
		}
	}
	// Sending the PostgreSQL termination packet does not wait for the
	// server to release session locks. A fast restart must not race it.
	released, err := sqlc.New(j.conn).UnlockOrderGate(ctx)
	if err != nil {
		failure = errors.Join(failure, fmt.Errorf("unlock order gate: %w", err))
	} else if !released {
		failure = errors.Join(failure, errors.New("order gate lock not held"))
	}
	return errors.Join(failure, j.conn.Close(ctx))
}
