// Package outboxstore defines persistence contracts for durable event publishing.
package outboxstore

import (
	"context"
	"errors"
	"time"

	json "github.com/goccy/go-json"
)

// ErrQuarantine marks immutable evidence which contradicts a verified
// record. Retain the payload but never resubmit it to the projection.
var ErrQuarantine = errors.New("conflicting event")

// Event encapsulates a single outbox entry ready to be enqueued.
type Event struct {
	AggregateType string
	AggregateID   string
	EventType     string
	Payload       json.RawMessage
	Headers       map[string]any
	AvailableAt   time.Time
}

// EventRecord captures the persisted state of an outbox entry.
type EventRecord struct {
	ID            int64
	AggregateType string
	AggregateID   string
	EventType     string
	Payload       json.RawMessage
	Headers       map[string]any
	AvailableAt   time.Time
	PublishedAt   *time.Time
	ClaimedAt     *time.Time
	Attempts      int
	LastError     string
	Status        string
	Delivered     bool
	CreatedAt     time.Time
}

// ErrInvalidBatch means the inputs were rejected without committing any row.
// Only this result permits a publisher to isolate malformed input.
var ErrInvalidBatch = errors.New("outbox batch rejected")

// ErrNotSent means no insert reached the database. The failed request is
// not retried, but later members of a queued group may still be offered.
var ErrNotSent = errors.New("outbox insert not sent")

// Store abstracts persistence operations for the outbox.
type Store interface {
	// Enqueue atomically stores events with distinct aggregate IDs and
	// returns the assigned IDs in input order. An error may follow a commit.
	Enqueue(ctx context.Context, events ...Event) ([]int64, error)
	ClaimPending(ctx context.Context, limit int, lease time.Duration) ([]EventRecord, error)
	// MarkDelivered acknowledges the supplied distinct rows. An error is not
	// permission to redeliver live: one or more markers may have committed.
	MarkDelivered(ctx context.Context, ids ...int64) error
	Quarantine(ctx context.Context, id int64, lastError string) error
	MarkFailed(ctx context.Context, id int64, lastError string) error
	Delete(ctx context.Context, id int64) error
}
