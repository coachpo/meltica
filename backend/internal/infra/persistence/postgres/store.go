package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres/sqlc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ContextStore persists the connected set of providers, routes and strategy
// instances. All lifecycle writes share the same transaction and lease checks.
type ContextStore struct {
	pool         *pgxpool.Pool
	verifyWriter func(context.Context) error
}

// NewContextStore binds restores to the same writer as account projection.
func NewContextStore(pool *pgxpool.Pool, verifyWriter func(context.Context) error) *ContextStore {
	return &ContextStore{pool: pool, verifyWriter: verifyWriter}
}

// CheckRestoreSettled runs after acquiring the single-writer lease, before
// reading startup snapshots. A previous gateway can lose that lease while
// its final COMMIT on another connection is still in flight.
func (s *ContextStore) CheckRestoreSettled(ctx context.Context) error {
	q, err := s.ensureQueries()
	if err != nil {
		return err
	}
	acquired, err := q.TryRestoreBarrier(ctx)
	if err != nil {
		return fmt.Errorf("check context restore: %w", err)
	}
	if !acquired {
		return contextstore.ErrUnverified
	}
	return nil
}

func (s *ContextStore) ensureQueries() (*sqlc.Queries, error) {
	if s.pool == nil {
		return nil, errors.New("context store: nil pool")
	}
	return sqlc.New(s.pool), nil
}

// Replace preserves order references to retained resources. Restored instances
// and providers are stopped, so no old subscription should be replayed.
func (s *ContextStore) Replace(ctx context.Context, plan contextstore.Replacement) error {
	return s.write(ctx, func(q *sqlc.Queries) error {
		for _, id := range plan.RemoveInstances {
			if err := retireStrategy(ctx, q, id); err != nil {
				return err
			}
		}
		for _, name := range plan.RemoveProviders {
			if err := deleteProvider(ctx, q, name); err != nil {
				return err
			}
		}
		for _, item := range plan.Providers {
			if err := saveProvider(ctx, q, item); err != nil {
				return err
			}
			if err := saveRoutes(ctx, q, item.Name, nil); err != nil {
				return err
			}
		}
		for _, item := range plan.Instances {
			if err := saveStrategy(ctx, q, item); err != nil {
				return err
			}
		}
		return nil
	})
}

// Acquire the context barrier before checking the lease. A superseded
// gateway can still obtain ordinary pool connections; neither a delayed
// edit nor a failed subscription's compensation may overwrite its successor.
func (s *ContextStore) write(ctx context.Context, apply func(*sqlc.Queries) error) error {
	if _, err := s.ensureQueries(); err != nil {
		return err
	}
	var xid string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		write, err := q.BeginContextWrite(ctx)
		if err != nil {
			return fmt.Errorf("begin context write: %w", err)
		}
		if !write.Acquired {
			return contextstore.ErrUnverified
		}
		if err := s.checkWriter(ctx); err != nil {
			return err
		}
		if err := apply(q); err != nil {
			return err
		}
		// Only successful callbacks may reach COMMIT.
		xid = write.TxID
		return nil
	})
	return s.restoreOutcome(ctx, xid, err)
}

func (s *ContextStore) checkWriter(ctx context.Context) error {
	// Cancellation is not evidence that the lease was lost or retained.
	probe, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := s.verifyWriter(probe); err != nil {
		return fmt.Errorf("%w: confirm writer: %w", contextstore.ErrUnverified, err)
	}
	return nil
}

func (s *ContextStore) notApplied(ctx context.Context, cause error) error {
	// Even on a definite rollback only the owner may restart the old VMs.
	if err := s.checkWriter(ctx); err != nil {
		return err
	}
	return fmt.Errorf("%w: %w", contextstore.ErrNotApplied, cause)
}

func (s *ContextStore) restoreOutcome(ctx context.Context, xid string, cause error) error {
	if cause == nil {
		return nil
	}
	if errors.Is(cause, contextstore.ErrUnverified) {
		return cause
	}
	if xid == "" || errors.Is(cause, pgx.ErrTxCommitRollback) {
		return s.notApplied(ctx, cause)
	}
	// The caller may have disconnected during COMMIT. The original pool
	// connection has been released; never retry the write to learn the result.
	read, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	status, err := sqlc.New(s.pool).RestoreTransactionStatus(read, xid)
	if err != nil {
		return fmt.Errorf("%w: check transaction %s: %w", contextstore.ErrUnverified, xid, err)
	}
	switch status {
	case "committed":
		return nil
	case "aborted":
		return s.notApplied(ctx, cause)
	default:
		return fmt.Errorf("%w: transaction %s: %s", contextstore.ErrUnverified, xid, status)
	}
}
