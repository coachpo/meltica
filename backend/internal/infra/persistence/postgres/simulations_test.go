package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/coachpo/meltica/internal/domain/simulation"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres/sqlc"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestSimulationIndexCountsTheSavingHandoffOnce(t *testing.T) {
	ctx := t.Context()
	s := NewSimulationStore(testpostgres.New(t))
	old := simulation.Header{ID: uuid.NewString(), Mode: "paper", Key: "okx:SWAP:BTC-USDT-SWAP", Started: 10, Finished: 40, State: "stopped", Fills: 3}
	recent := simulation.Header{ID: uuid.NewString(), Mode: "backtest", Key: "binance:SPOT:BTCUSDT", Started: 20, Finished: 30, State: "complete", Fills: 1}
	for _, h := range []simulation.Header{old, recent} {
		if err := s.Save(ctx, simulation.Report{Header: h}); err != nil {
			t.Fatal(err)
		}
	}
	saving := old
	saving.State, saving.Finished = "saving", 0
	live := []simulation.Header{saving}
	filter := simulation.Search{Sort: "started", Descending: true, Offset: 1, Limit: 1}
	check := func(want simulation.Header, total, active int64) {
		t.Helper()
		page, err := s.List(ctx, filter, live)
		if err != nil || page.Total != total || page.Active != active || len(page.Runs) != 1 || page.Runs[0] != want {
			t.Fatalf("inconsistent run index %+v: %+v %v", filter, page, err)
		}
	}
	check(saving, 2, 1)
	filter.Offset, filter.State = 0, "active"
	check(saving, 1, 1)
	filter.State, filter.Sort = "", "market"
	check(saving, 2, 1)
	filter.Sort = "fills"
	live = nil
	check(old, 2, 0)
	filter.State = "complete"
	check(recent, 1, 0)
}

// The transaction has committed on the real test database but its command
// tag cannot reach the caller. A second INSERT would be a different action.
type missingSimulationReply struct {
	sqlc.DBTX
	writes int
	cancel context.CancelFunc
	before bool
}

func (q *missingSimulationReply) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	q.writes++
	if q.before {
		return pgconn.CommandTag{}, context.DeadlineExceeded
	}
	tag, err := q.DBTX.Exec(ctx, sql, args...)
	if err != nil {
		return tag, err
	}
	q.cancel()
	return pgconn.CommandTag{}, context.DeadlineExceeded
}

func TestSimulationLostReceiptReadsOriginalWithoutAnotherWrite(t *testing.T) {
	db := testpostgres.New(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	lost := &missingSimulationReply{DBTX: db, cancel: cancel}
	store := &SimulationStore{queries: sqlc.New(lost)}
	r := simulation.Report{Header: simulation.Header{ID: uuid.NewString(), Mode: "backtest", State: "complete", Started: 1, Finished: 2}, InputHash: "decimal-input", Logs: []string{"stored"}}
	if err := store.Save(ctx, r); err != nil {
		t.Fatalf("committed document reported as failed: %v", err)
	}
	found, err := store.Load(t.Context(), r.Header.ID)
	if err != nil || found.InputHash != r.InputHash || len(found.Logs) != 1 || found.Logs[0] != "stored" || lost.writes != 1 {
		t.Fatal("retried or missed original document", found.Header, lost.writes, err)
	}
	r.Logs = []string{"changed content under same ID"}
	if err := store.Save(t.Context(), r); err == nil {
		t.Fatal("acknowledged different document under same ID")
	}
}

func TestSimulationLostReceiptWithNoVisibleRowIsUnverified(t *testing.T) {
	db := testpostgres.New(t)
	lost := &missingSimulationReply{DBTX: db, before: true}
	store := &SimulationStore{queries: sqlc.New(lost)}
	report := simulation.Report{Header: simulation.Header{ID: uuid.NewString(), Mode: "paper", State: "complete", Started: 1, Finished: 2}}
	err := store.Save(t.Context(), report)
	if !errors.Is(err, simulation.ErrSaveUnverified) || lost.writes != 1 {
		t.Fatal("missing row is not a confirmed rollback", err, lost.writes)
	}
}
