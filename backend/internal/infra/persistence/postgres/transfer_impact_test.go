package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

func TestTransferImpactRejectsUnsettledCommitOnlyForItsAlias(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	db := testpostgres.New(t)
	store := NewTransferStore(db)
	// Hold the original INSERT at COMMIT, where a different session cannot
	// see its row and the caller cannot tell whether it will be accepted.
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(73512883)`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `CREATE FUNCTION pause_claim() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
    PERFORM pg_advisory_xact_lock(73512883);
    RETURN NEW;
 END; $$;
 CREATE CONSTRAINT TRIGGER hold_transfer AFTER INSERT ON internal_transfers
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION pause_claim();`); err != nil {
		t.Fatal(err)
	}
	claim := funds.Record{Terms: funds.Terms{ID: uuid.NewString(), Intent: funds.Intent{Provider: "Desk", Asset: "BTC"}}, Owner: "isolated", Requested: 1}
	done := make(chan error, 1)
	go func() {
		accepted, err := store.ClaimWithWriter(ctx, claim, context.Context.Err)
		if !accepted && err == nil {
			err = errors.New("transfer not claimed")
		}
		done <- err
	}()
	for {
		var waiting bool
		if err = db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE database=(SELECT oid FROM pg_database WHERE datname=current_database()) AND locktype='advisory' AND objid=73512883 AND NOT granted)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-done:
			t.Fatal("claim ended before the deferred constraint", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	if _, err := store.Get(ctx, claim.ID); !errors.Is(err, funds.ErrMissing) {
		t.Fatalf("expected uncommitted row to be invisible: %v", err)
	}
	if rows, err := store.Unresolved(ctx, []string{"desk"}); err != nil || len(rows) != 0 {
		t.Errorf("unrelated alias blocked: %v", err)
	}
	if rows, err := store.Unresolved(ctx, []string{"unrelated", "Desk"}); err == nil {
		t.Errorf("pending commit mistaken for %d reviewed rows", len(rows))
	}
	// Another attempt must not wait on this transaction while holding
	// the control reader and blocking unrelated emergency cleanup.
	second := claim
	second.ID = uuid.NewString()
	budget, stop := context.WithTimeout(ctx, time.Second)
	accepted, reject := store.ClaimWithWriter(budget, second, context.Context.Err)
	stop()
	if accepted || !errors.Is(reject, funds.ErrStorage) {
		t.Errorf("same alias claim waited or ran: %v %v", accepted, reject)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if rows, err := store.Unresolved(ctx, []string{"Desk"}); err != nil || len(rows) != 1 || rows[0].ID != claim.ID || rows[0].Code != "awaiting_dispatch" {
		t.Fatal("missing committed claim", err)
	}
}
