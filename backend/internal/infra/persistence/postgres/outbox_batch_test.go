package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/coachpo/meltica/internal/domain/outboxstore"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres/sqlc"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
	json "github.com/goccy/go-json"
)

func TestOutboxReturnedKeysDetermineOrder(t *testing.T) {
	positions := map[string]int{"x": 0, "y": 1, "z": 2}
	rows := []sqlc.EnqueueEventsRow{{ID: 72, AggregateID: "y"}, {ID: 121, AggregateID: "z"}, {ID: 25, AggregateID: "x"}}
	ids, err := matchOutboxIDs(positions, rows)
	if err != nil || !slices.Equal(ids, []int64{25, 72, 121}) {
		t.Fatal(ids, err)
	}
	for _, bad := range [][]sqlc.EnqueueEventsRow{
		rows[:2], {rows[0], rows[1], rows[0]}, {rows[0], rows[1], {ID: 5, AggregateID: "unknown"}},
	} {
		if _, err := matchOutboxIDs(positions, bad); err == nil || errors.Is(err, outboxstore.ErrInvalidBatch) || errors.Is(err, outboxstore.ErrNotSent) {
			t.Fatalf("unverified result must not invite resubmission: %v, %v", bad, err)
		}
	}
}
func TestOutboxBatchMatchesRowsAndPreservesQuarantine(t *testing.T) {
	ctx := t.Context()
	store := NewOutboxStore(testpostgres.New(t))
	var events []outboxstore.Event
	for _, key := range []string{"z", "x", "y"} {
		events = append(events, outboxstore.Event{AggregateType: "local", AggregateID: key, EventType: "Trade", Payload: json.RawMessage(fmt.Sprintf(`{"sequence":%q,"volume":"0.001"}`, key)), Headers: map[string]any{"source": key}, AvailableAt: time.Now().Add(time.Hour)})
	}
	if _, err := store.Enqueue(ctx, events[0], events[0]); !errors.Is(err, outboxstore.ErrInvalidBatch) {
		t.Fatal("ambiguous request", err)
	}
	bad := events[1]
	bad.Payload = json.RawMessage(`{"id":"invalid\u0000data"}`)
	if _, err := store.Enqueue(ctx, events[0], bad, events[2]); !errors.Is(err, outboxstore.ErrInvalidBatch) {
		t.Fatal("data rejection not identified", err)
	}
	var initial int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM events_outbox`).Scan(&initial); err != nil || initial != 0 {
		t.Fatal(initial, err)
	}
	ids, err := store.Enqueue(ctx, events...)
	if err != nil || len(ids) != len(events) {
		t.Fatal(ids, err)
	}
	for i, id := range ids {
		var key, sequence, source string
		var at time.Time
		if err := store.pool.QueryRow(ctx, `SELECT aggregate_id,payload->>'sequence',headers->>'source',available_at FROM events_outbox WHERE id=$1`, id).Scan(&key, &sequence, &source, &at); err != nil {
			t.Fatal(err)
		}
		if key != events[i].AggregateID || sequence != key || source != key || at.UnixMicro() != events[i].AvailableAt.UnixMicro() {
			t.Fatal(key, sequence, source, at)
		}
	}
	if err := store.Quarantine(ctx, ids[1], "discarded"); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDelivered(ctx, ids...); err == nil {
		t.Fatal("claimed complete delivery")
	}
	for i, id := range ids {
		status, delivered, _, _ := loadOutboxState(t, ctx, store, id)
		if i == 1 && (delivered || status != "quarantined") || i != 1 && (!delivered || status != "delivered") {
			t.Fatalf("id %d: %s %t", id, status, delivered)
		}
	}
}

// An INSERT can have sent its returned IDs before a deferred constraint
// fails. None of those provisional IDs may reach the publisher.
func TestOutboxBatchRejectsAnErrorAfterReturning(t *testing.T) {
	ctx := t.Context()
	store := NewOutboxStore(testpostgres.New(t))
	_, err := store.pool.Exec(ctx, `
 CREATE FUNCTION fail_at_commit() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
    RAISE EXCEPTION 'fixture deferred rejection';
 END;
 $$;
 CREATE CONSTRAINT TRIGGER confirm_at_commit AFTER INSERT ON events_outbox
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_at_commit();`)
	if err != nil {
		t.Fatal(err)
	}
	a := outboxstore.Event{AggregateID: "first", AggregateType: "stream", EventType: "Trade", Payload: json.RawMessage(`{}`)}
	b := a
	b.AggregateID = "second"
	ids, err := store.Enqueue(ctx, a, b)
	if err == nil || errors.Is(err, outboxstore.ErrInvalidBatch) || errors.Is(err, outboxstore.ErrNotSent) || len(ids) != 0 {
		t.Fatal("premature handoff", ids, err)
	}
	var n int
	if err := store.pool.QueryRow(ctx, "SELECT count(*) FROM events_outbox").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestOutboxBatchAcquisitionFailureIsNotAnUnknownInsert(t *testing.T) {
	ctx := t.Context()
	cfg := testpostgres.New(t).Config()
	cfg.MinConns, cfg.MinIdleConns = 0, 0
	var attempts atomic.Int64
	cfg.BeforeConnect = func(context.Context, *pgx.ConnConfig) error {
		if attempts.Add(1) == 1 {
			return errors.New("fixture connection unavailable")
		}
		return nil
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := NewOutboxStore(db)
	first := outboxstore.Event{AggregateType: "local", AggregateID: "first", EventType: "Trade", Payload: json.RawMessage(`{}`)}
	next := first
	next.AggregateID = "next"
	if ids, err := store.Enqueue(ctx, first, next); len(ids) != 0 || !errors.Is(err, outboxstore.ErrNotSent) {
		t.Fatalf("expected no statement sent: %v, %v", ids, err)
	}
	if ids, err := store.Enqueue(ctx, next); err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
	var ids []string
	if err := db.QueryRow(ctx, "SELECT array_agg(aggregate_id) FROM events_outbox").Scan(&ids); err != nil || !slices.Equal(ids, []string{"next"}) {
		t.Fatal(ids, err)
	}
}
