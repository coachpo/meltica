package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/marketplace"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres/sqlc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var _ marketplace.Store = (*ContextStore)(nil)

func sourceRecord(row sqlc.StrategySource) marketplace.Source {
	return marketplace.Source{
		Origin: marketplace.Origin{
			Kind: "git", ID: row.SourceID.String(), Name: row.DisplayName, RepositoryURL: row.RepositoryUrl, Ref: row.GitRef, Commit: row.CommitID,
		},
		SyncedAt: row.SyncedMs, SyncRevision: row.SyncRevision, SyncError: row.SyncError,
	}
}

func sourceError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return marketplace.ErrNotFound
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" && pg.TableName == "strategy_sources" {
		return marketplace.ErrDuplicate
	}
	return fmt.Errorf("strategy sources: %w", err)
}

// ListSources lists subscriptions and the last sync result without loading scripts.
func (s *ContextStore) ListSources(ctx context.Context) ([]marketplace.Source, error) {
	q, err := s.ensureQueries()
	if err != nil {
		return nil, err
	}
	rows, err := q.ListStrategySources(ctx)
	if err != nil {
		return nil, sourceError(err)
	}
	result := make([]marketplace.Source, len(rows))
	for i, row := range rows {
		result[i] = sourceRecord(row)
	}
	return result, nil
}

// SourceByID reads one subscription, even if it has no successful snapshot.
func (s *ContextStore) SourceByID(ctx context.Context, id string) (marketplace.Source, error) {
	var empty marketplace.Source
	q, err := s.ensureQueries()
	if err != nil {
		return empty, err
	}
	row, err := q.StrategySource(ctx, id)
	if err != nil {
		return empty, sourceError(err)
	}
	return sourceRecord(row), nil
}

// AddSource records an unsynced subscription; no implicit network operation.
func (s *ContextStore) AddSource(ctx context.Context, src marketplace.Source) error {
	return s.write(ctx, func(q *sqlc.Queries) error {
		err := q.AddStrategySource(ctx, sqlc.AddStrategySourceParams{ID: src.ID, RepositoryUrl: src.RepositoryURL, GitRef: src.Ref})
		if err != nil {
			return sourceError(err)
		}
		return nil
	})
}

func appliedSourceChange(count int64, err error) error {
	if err != nil {
		return sourceError(err)
	}
	if count != 1 {
		return marketplace.ErrChanged
	}
	return nil
}

// RemoveSource deletes the reviewed subscription and its replaceable copy only.
func (s *ContextStore) RemoveSource(ctx context.Context, id string, revision int64) error {
	return s.write(ctx, func(q *sqlc.Queries) error {
		return appliedSourceChange(q.RemoveStrategySource(ctx, sqlc.RemoveStrategySourceParams{ID: id, Previous: revision}))
	})
}

// SaveSync advances syncRevision exactly once. A failed fetch has no authority
// to modify the last valid commit, name, successful sync time or file bytes.
func (s *ContextStore) SaveSync(ctx context.Context, snapshot marketplace.Snapshot) error {
	src := snapshot.Source
	return s.write(ctx, func(q *sqlc.Queries) error {
		if src.SyncError != "" {
			return appliedSourceChange(q.FailStrategySync(ctx, sqlc.FailStrategySyncParams{
				ID: src.ID, Previous: src.SyncRevision - 1, SyncError: src.SyncError,
			}))
		}
		if err := appliedSourceChange(q.SaveStrategySync(ctx, sqlc.SaveStrategySyncParams{
			ID: src.ID, Previous: src.SyncRevision - 1, DisplayName: src.Name, CommitID: src.Commit, GitRef: src.Ref, SyncedMs: src.SyncedAt,
		})); err != nil {
			return err
		}
		if err := q.ClearSourceRevisions(ctx, src.ID); err != nil {
			return sourceError(err)
		}
		for _, revision := range snapshot.Revisions {
			if err := q.AddSourceRevision(ctx, sqlc.AddSourceRevisionParams{
				ID: src.ID, Name: revision.Name, Hash: revision.Hash, Tag: revision.Tag, Contract: revision.Contract, Aliases: revision.Aliases, Script: revision.Body,
			}); err != nil {
				return sourceError(err)
			}
		}
		return nil
	})
}

// UseSource freezes one commit while the caller reads it or publishes to the
// gateway registry. This transaction owns only locks, never a pending database
// change that could disagree with the filesystem manifest after a crash.
func (s *ContextStore) UseSource(ctx context.Context, id string, write bool, visit marketplace.Visit) error {
	if _, err := s.ensureQueries(); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return sourceError(err)
	}
	defer func() {
		if tx == nil {
			return
		}
		release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = tx.Rollback(release)
	}()
	q := sqlc.New(tx)
	if write {
		lease, err := q.BeginContextWrite(ctx)
		if err != nil {
			return sourceError(err)
		}
		if !lease.Acquired {
			return contextstore.ErrUnverified
		}
	}
	row, err := q.HoldStrategySource(ctx, id)
	if err != nil {
		return sourceError(err)
	}
	items, err := q.SourceRevisions(ctx, id)
	if err != nil {
		return sourceError(err)
	}
	snapshot := marketplace.Snapshot{Source: sourceRecord(row), Revisions: make([]marketplace.Revision, len(items))}
	for i, item := range items {
		snapshot.Revisions[i] = marketplace.Revision{
			Selection: marketplace.Selection{Name: item.Name, Hash: item.Hash}, Tag: item.Tag, Contract: item.Contract, Aliases: item.Aliases, Body: item.Script,
		}
	}
	if !write {
		// Do not wait on a manager lock while holding a connection for a
		// read-only preview. Even a single-connection pool must make progress.
		if err := tx.Rollback(ctx); err != nil {
			return sourceError(err)
		}
		tx = nil
		return visit(snapshot, nil)
	}
	if err := s.checkWriter(ctx); err != nil {
		return err
	}
	return visit(snapshot, func() error {
		// Waiting for the registry lock and compiling can outlive a database
		// session. Confirm the original row lock as well as the writer lease.
		current, err := q.HoldStrategySource(ctx, id)
		if err != nil {
			return fmt.Errorf("%w: recheck strategy source: %w", contextstore.ErrUnverified, err)
		}
		if sourceRecord(current) != snapshot.Source {
			return marketplace.ErrChanged
		}
		return s.checkWriter(ctx)
	})
}
