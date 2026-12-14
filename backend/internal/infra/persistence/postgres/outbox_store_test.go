package postgres

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/coachpo/meltica/internal/domain/outboxstore"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

func TestMain(m *testing.M) { os.Exit(testpostgres.Run(m)) }

func TestOutboxStoreNilPool(t *testing.T) {
	store := NewOutboxStore(nil)
	ctx := context.Background()
	event := outboxstore.Event{
		AggregateType: "eventbus",
		AggregateID:   "evt-1",
		EventType:     "Trade",
		Payload:       json.RawMessage(`{"eventId":"evt-1"}`),
	}
	if _, err := store.Enqueue(ctx, event); err == nil {
		t.Fatalf("expected error when pool nil")
	}
	if _, err := store.ClaimPending(ctx, 1, time.Minute); err == nil {
		t.Fatalf("expected error when pool nil")
	}
	if err := store.MarkDelivered(ctx, 1); err == nil {
		t.Fatalf("expected error when pool nil")
	}
	if err := store.MarkFailed(ctx, 1, "error"); err == nil {
		t.Fatalf("expected error when pool nil")
	}
	if err := store.Delete(ctx, 1); err == nil {
		t.Fatalf("expected error when pool nil")
	}
}

func TestOutboxClaimPendingClaimsReadyRows(t *testing.T) {
	ctx := context.Background()
	store := NewOutboxStore(testpostgres.New(t))
	now := time.Now().Add(-time.Second)

	first := enqueueOutboxTestEvent(t, ctx, store, "first", now)
	second := enqueueOutboxTestEvent(t, ctx, store, "second", now.Add(time.Millisecond))
	enqueueOutboxTestEvent(t, ctx, store, "future", time.Now().Add(time.Hour))
	claimed, err := store.ClaimPending(ctx, 1, 2*time.Minute)
	if err != nil {
		t.Fatalf("claim pending: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != first {
		t.Fatalf("expected only first row claimed, got %+v", claimed)
	}
	if claimed[0].Status != "processing" || claimed[0].ClaimedAt == nil || claimed[0].Attempts != 1 {
		t.Fatalf("expected processing claim with claimed_at and attempt, got %+v", claimed[0])
	}

	claimed, err = store.ClaimPending(ctx, 10, 2*time.Minute)
	if err != nil {
		t.Fatalf("second claim pending: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != second {
		t.Fatalf("expected only second ready row claimed, got %+v", claimed)
	}
	if err := store.MarkDelivered(ctx, first); err != nil {
		t.Fatalf("mark delivered: %v", err)
	}
	if err := store.MarkFailed(ctx, second, "retry me"); err != nil {
		t.Fatalf("mark failed: %v", err)
	}
	claimed, err = store.ClaimPending(ctx, 10, 2*time.Minute)
	if err != nil {
		t.Fatalf("claim after terminal/retry transitions: %v", err)
	}
	if len(claimed) != 0 {
		t.Fatalf("expected delivered rows and delayed retry rows to be excluded, got %+v", claimed)
	}
}

func TestOutboxClaimPendingDoesNotReopenDeliveredRows(t *testing.T) {
	ctx := context.Background()
	store := NewOutboxStore(testpostgres.New(t))
	record := enqueueOutboxTestEvent(t, ctx, store, "delivered-race", time.Now().Add(-time.Second))

	claimed, err := store.ClaimPending(ctx, 1, time.Minute)
	if err != nil {
		t.Fatalf("claim pending: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != record {
		t.Fatalf("expected claimed row %d, got %+v", record, claimed)
	}
	if err := store.MarkDelivered(ctx, record); err != nil {
		t.Fatalf("mark delivered: %v", err)
	}
	if err := store.MarkFailed(ctx, record, "stale replay failed after delivery"); err != nil {
		t.Fatalf("stale mark failed should be idempotent after delivery: %v", err)
	}

	claimed, err = store.ClaimPending(ctx, 1, time.Minute)
	if err != nil {
		t.Fatalf("claim after stale reset: %v", err)
	}
	if len(claimed) != 0 {
		t.Fatalf("delivered row was reopened for replay: %+v", claimed)
	}
	status, delivered, claimedAt, lastError := loadOutboxState(t, ctx, store, record)
	if status != "delivered" || !delivered || claimedAt.Valid || lastError.Valid {
		t.Fatalf("expected delivered row to remain terminal and clean, got status=%s delivered=%t claimed_at=%v last_error=%v", status, delivered, claimedAt, lastError)
	}
}

func TestOutboxReclaimsStaleProcessingRows(t *testing.T) {
	ctx := context.Background()
	store := NewOutboxStore(testpostgres.New(t))
	record := enqueueOutboxTestEvent(t, ctx, store, "stale", time.Now().Add(-time.Second))

	claimed, err := store.ClaimPending(ctx, 1, time.Minute)
	if err != nil {
		t.Fatalf("initial claim: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != record {
		t.Fatalf("expected initial claim for row %d, got %+v", record, claimed)
	}
	claimed, err = store.ClaimPending(ctx, 1, time.Minute)
	if err != nil {
		t.Fatalf("fresh processing claim: %v", err)
	}
	if len(claimed) != 0 {
		t.Fatalf("fresh processing row should remain leased, got %+v", claimed)
	}

	_, err = store.pool.Exec(ctx, `
		UPDATE events_outbox
		SET claimed_at = NOW() - INTERVAL '5 minutes', available_at = NOW()
		WHERE id = $1
	`, record)
	if err != nil {
		t.Fatalf("age processing claim: %v", err)
	}
	claimed, err = store.ClaimPending(ctx, 1, time.Minute)
	if err != nil {
		t.Fatalf("stale processing reclaim: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != record {
		t.Fatalf("expected stale processing row to be reclaimed, got %+v", claimed)
	}
	if claimed[0].Status != "processing" || claimed[0].ClaimedAt == nil || claimed[0].Attempts != 2 {
		t.Fatalf("expected reclaimed row to stay processing with incremented attempt, got %+v", claimed[0])
	}
}

func loadOutboxState(t *testing.T, ctx context.Context, store *OutboxStore, id int64) (string, bool, pgtype.Timestamptz, pgtype.Text) {
	t.Helper()
	var status string
	var delivered bool
	var claimedAt pgtype.Timestamptz
	var lastError pgtype.Text
	err := store.pool.QueryRow(ctx, `
		SELECT status, delivered, claimed_at, last_error
		FROM events_outbox
		WHERE id = $1
	`, id).Scan(&status, &delivered, &claimedAt, &lastError)
	if err != nil {
		t.Fatalf("load outbox state: %v", err)
	}
	return status, delivered, claimedAt, lastError
}

func enqueueOutboxTestEvent(t *testing.T, ctx context.Context, store *OutboxStore, id string, availableAt time.Time) int64 {
	t.Helper()
	payload := json.RawMessage(fmt.Sprintf(`{"eventId":%q}`, id))
	record, err := store.Enqueue(ctx, outboxstore.Event{
		AggregateType: "eventbus",
		AggregateID:   id,
		EventType:     "Trade",
		Payload:       payload,
		Headers:       map[string]any{"test": id},
		AvailableAt:   availableAt,
	})
	if err != nil {
		t.Fatalf("enqueue %s: %v", id, err)
	}
	if len(record) != 1 || record[0] == 0 {
		t.Fatal("missing generated ID", record)
	}
	status, delivered, claimedAt, lastError := loadOutboxState(t, ctx, store, record[0])
	if status != "pending" || claimedAt.Valid || delivered || lastError.Valid {
		t.Fatalf("expected enqueued row pending and unclaimed, got status=%s claimed=%v delivered=%t error=%v", status, claimedAt, delivered, lastError)
	}
	return record[0]
}

func TestQuarantineSurvivesRetryAndRetainsEvidence(t *testing.T) {
	ctx := t.Context()
	store := NewOutboxStore(testpostgres.New(t))
	record := enqueueOutboxTestEvent(t, ctx, store, "conflict", time.Now().Add(-time.Hour))
	if err := store.Quarantine(ctx, record, "wrong order ID"); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkFailed(ctx, record, "stale worker"); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDelivered(ctx, record); err == nil {
		t.Fatal("stale worker published a quarantined event")
	}
	status, delivered, claimed, problem := loadOutboxState(t, ctx, store, record)
	if status != "quarantined" || delivered || claimed.Valid || problem.String != "wrong order ID" {
		t.Fatalf("evidence lost: %s %v %v %v", status, delivered, claimed, problem)
	}
	if claimed, err := store.ClaimPending(ctx, 10, time.Second); err != nil || len(claimed) != 0 {
		t.Fatal("retried conflict", claimed, err)
	}
}
