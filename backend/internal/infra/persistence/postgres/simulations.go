package postgres

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/coachpo/meltica/internal/domain/simulation"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres/sqlc"
	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SimulationStore keeps virtual runs separate from private order projections.
type SimulationStore struct{ queries *sqlc.Queries }

// NewSimulationStore returns the local run report repository.
func NewSimulationStore(db *pgxpool.Pool) *SimulationStore {
	return &SimulationStore{queries: sqlc.New(db)}
}

// Save writes the summary and full immutable report in a single insert.
func (s *SimulationStore) Save(ctx context.Context, r simulation.Report) error {
	summary, err := json.Marshal(r.Header)
	if err != nil {
		return fmt.Errorf("encode simulation summary: %w", err)
	}
	var buf bytes.Buffer
	out := gzip.NewWriter(&buf)
	if err := json.NewEncoder(out).Encode(r); err != nil {
		return fmt.Errorf("encode simulation details: %w", err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("compress simulation: %w", err)
	}
	if err := s.queries.SaveSimulation(ctx, sqlc.SaveSimulationParams{ID: r.Header.ID, StartedMs: r.Header.Started, Summary: summary, Report: buf.Bytes()}); err != nil {
		if pgconn.SafeToRetry(err) {
			return fmt.Errorf("save simulation: %w", err)
		}
		// A lost response to an autocommit INSERT is not a rollback. Use a
		// fresh bounded read and compare the exact submitted document. A
		// missing row may still be in flight, so never retry the write here.
		read, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		stored, readErr := s.Gzip(read, r.Header.ID)
		if readErr != nil {
			return fmt.Errorf("%w: insert: %w; read: %w", simulation.ErrSaveUnverified, err, readErr)
		}
		if !bytes.Equal(stored, buf.Bytes()) {
			return fmt.Errorf("different simulation report under the same ID: %w", err)
		}
	}
	return nil
}

// Gzip loads the already encoded JSON document.
func (s *SimulationStore) Gzip(ctx context.Context, id string) ([]byte, error) {
	data, err := s.queries.Simulation(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, simulation.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read simulation: %w", err)
	}
	return data, nil
}

// Load reads one simulation by local ID.
func (s *SimulationStore) Load(ctx context.Context, id string) (simulation.Report, error) {
	var r simulation.Report
	data, err := s.Gzip(ctx, id)
	if err != nil {
		return r, err
	}
	in, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return r, fmt.Errorf("open simulation: %w", err)
	}
	defer func() { _ = in.Close() }()
	if err := json.NewDecoder(in).Decode(&r); err != nil {
		return r, fmt.Errorf("decode simulation: %w", err)
	}
	return r, nil
}

// List searches only summary data. A run present in both snapshots is
// represented by the live header until the next index read.
func (s *SimulationStore) List(ctx context.Context, search simulation.Search, live []simulation.Header) (simulation.Index, error) {
	var result simulation.Index
	if live == nil {
		live = []simulation.Header{}
	}
	overlay, err := json.Marshal(live)
	if err != nil {
		return result, fmt.Errorf("encode active simulations: %w", err)
	}
	row, err := s.queries.Simulations(ctx, sqlc.SimulationsParams{
		SkipRows: int64(search.Offset), EndRow: int64(search.Offset) + int64(search.Limit),
		ActiveRuns: overlay, Mode: search.Mode, State: search.State, Search: search.Text,
		SortBy: search.Sort, Descending: search.Descending,
	})
	if err != nil {
		return result, fmt.Errorf("list simulations: %w", err)
	}
	if err := json.Unmarshal(row.Runs, &result.Runs); err != nil {
		return result, fmt.Errorf("decode simulation summaries: %w", err)
	}
	result.Total, result.Active = row.Total, row.Active
	return result, nil
}
