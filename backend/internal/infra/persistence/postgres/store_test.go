package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres/sqlc"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A plain transport error alone cannot distinguish any of these results.
// Use real top-level transactions on a separate connection for each status.
func TestRestoreCommitReadback(t *testing.T) {
	ctx := t.Context()
	db := testpostgres.New(t)
	store := NewContextStore(db, func(ctx context.Context) error { return ctx.Err() })
	lost := errors.New("lost receipt")
	disconnected, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.Replace(disconnected, contextstore.Replacement{}); !errors.Is(err, contextstore.ErrNotApplied) || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled before begin", err)
	}
	invalid := contextstore.Replacement{Providers: []providerstore.Snapshot{{}}}
	if err := store.Replace(ctx, invalid); !errors.Is(err, contextstore.ErrNotApplied) {
		t.Fatal("callback failed before commit", err)
	}
	if err := store.restoreOutcome(ctx, "1", pgx.ErrTxCommitRollback); !errors.Is(err, contextstore.ErrNotApplied) {
		t.Fatal("explicit rollback", err)
	}
	for _, commit := range []bool{false, true} {
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback(context.WithoutCancel(ctx)) })
		q := sqlc.New(tx)
		write, err := q.BeginContextWrite(ctx)
		if err != nil || !write.Acquired {
			t.Fatal("write barrier", err)
		}
		id := write.TxID
		if err := store.CheckRestoreSettled(ctx); !errors.Is(err, contextstore.ErrUnverified) {
			t.Fatal("startup raced an unfinished restore", err)
		}
		if err := store.restoreOutcome(disconnected, id, lost); !errors.Is(err, contextstore.ErrUnverified) {
			t.Fatal("pending commit reported a final outcome", err)
		}
		if commit {
			err = tx.Commit(ctx)
		} else {
			err = tx.Rollback(ctx)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := store.CheckRestoreSettled(ctx); err != nil {
			t.Fatal("restore barrier remained after transaction", err)
		}
		outcome := store.restoreOutcome(disconnected, id, lost)
		if commit && outcome != nil {
			t.Fatal("committed transaction not recognized", outcome)
		}
		if !commit && (!errors.Is(outcome, contextstore.ErrNotApplied) || !errors.Is(outcome, lost)) {
			t.Fatal("rollback was not confirmed", outcome)
		}
	}
	db.Close()
	if err := store.restoreOutcome(disconnected, "1", lost); !errors.Is(err, contextstore.ErrUnverified) {
		t.Fatal("no database proof", err)
	}
}

// A restore may be waiting for its own pool connection when the writer
// changes. Startup can legitimately observe no in-flight transaction.
func TestWaitingRestoreCannotOutliveItsWriter(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	db := testpostgres.New(t)
	open := func() *risk.Manager {
		gate, err := risk.Open(ctx, risk.Limits{}, NewRiskJournal(db))
		if err != nil {
			t.Fatal(err)
		}
		return gate
	}
	previous := open()
	waiting, allow := make(chan struct{}, 1), make(chan struct{})
	cfg := db.Config()
	cfg.PrepareConn = func(ctx context.Context, _ *pgx.Conn) (bool, error) {
		select {
		case waiting <- struct{}{}:
		default:
		}
		select {
		case <-allow:
			return true, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	delayed, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(delayed.Close)
	stale := NewContextStore(delayed, previous.VerifyWriter)
	done := make(chan error, 1)
	plan := contextstore.Replacement{Providers: []providerstore.Snapshot{{Name: "prior", Adapter: "stub", Status: "stopped"}}}
	go func() { done <- stale.Replace(ctx, plan) }()
	select {
	case <-waiting:
	case err := <-done:
		t.Fatal("restore did not wait for a connection", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := previous.Close(ctx, true); err != nil {
		t.Fatal(err)
	}
	next := open()
	defer func() {
		if err := next.Close(ctx, true); err != nil {
			t.Error(err)
		}
	}()
	current := NewContextStore(db, next.VerifyWriter)
	if err := current.CheckRestoreSettled(ctx); err != nil {
		t.Fatal(err)
	}
	close(allow)
	if err := <-done; !errors.Is(err, contextstore.ErrUnverified) {
		t.Error("previous writer still authorized a restore:", err)
	}
	if records, err := current.LoadProviders(ctx); err != nil || len(records) != 0 {
		t.Fatal("old writer changed the new gateway's durable context", err)
	}
	spec := strategystore.Snapshot{OriginID: uuid.NewString(), ID: "same", Strategy: strategystore.Strategy{Identifier: "noop", Config: map[string]any{"dry_run": true}}}
	plan.Instances = []strategystore.Snapshot{spec}
	if err := current.Replace(ctx, plan); err != nil {
		t.Fatal("new writer could not commit", err)
	}
	// Route registration can finish after writer handoff. Its compensating
	// saves must never be allowed to replace a newer owner's definitions.
	spec.Strategy.Config["dry_run"] = false
	if err := stale.Save(ctx, spec); !errors.Is(err, contextstore.ErrUnverified) {
		t.Error("allowed stale instance update", err)
	}
	if err := stale.Delete(ctx, spec.ID); !errors.Is(err, contextstore.ErrUnverified) {
		t.Error("allowed stale instance retirement", err)
	}
	if err := stale.SaveRoutes(ctx, "prior", []providerstore.RouteSnapshot{{}}); !errors.Is(err, contextstore.ErrUnverified) {
		t.Error("allowed stale subscription", err)
	}
	if err := stale.DeleteRoutes(ctx, "prior"); !errors.Is(err, contextstore.ErrUnverified) {
		t.Error("allowed stale unsubscribe", err)
	}
	if err := stale.SaveProvider(ctx, providerstore.Snapshot{Name: "prior", Adapter: "stub", Status: "running"}); !errors.Is(err, contextstore.ErrUnverified) {
		t.Error("allowed stale connection update", err)
	}
	if err := stale.DeleteProvider(ctx, "prior"); !errors.Is(err, contextstore.ErrUnverified) {
		t.Error("allowed stale connection deletion", err)
	}
	records, err := current.Load(ctx)
	if err != nil || len(records) != 1 || records[0].Strategy.Config["dry_run"] != true {
		t.Fatal("stale writer changed active instance", err)
	}
	if connections, err := current.LoadProviders(ctx); err != nil || len(connections) != 1 || connections[0].Status != "stopped" {
		t.Fatal("stale writer changed connection", err)
	}
}
