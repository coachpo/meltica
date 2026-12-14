// Package contextstore defines the transaction boundary for context imports.
package contextstore

import (
	"context"
	"errors"

	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/domain/strategystore"
)

// ErrNotApplied certifies that a replacement was not committed. Only
// this outcome permits reactivation of the previous running definitions.
var ErrNotApplied = errors.New("context replacement not applied")

// ErrUnverified is deliberately safe to display. Neither replaying the
// request nor publishing either candidate is safe until the outcome is known.
var ErrUnverified = errors.New("context restore outcome unverified; check the database before restarting the gateway")

// ErrChangeUnverified describes one or more unknown lifecycle writes. Unlike
// an unresolved full restore, unrelated sessions can still be active.
var ErrChangeUnverified = errors.New("configuration write outcome unverified; check the database before restarting the gateway")

// Replacement contains only dynamic resources. Retained IDs are upserted,
// not deleted, because orders can reference their durable identity.
type Replacement struct {
	Providers       []providerstore.Snapshot
	Instances       []strategystore.Snapshot
	RemoveProviders []string
	RemoveInstances []string
}

// Store commits all provider, route and instance changes together. Replace
// returns nil for a confirmed commit, ErrNotApplied for a verified abort.
// Any other failure must be treated as an unknown outcome.
type Store interface {
	Replace(context.Context, Replacement) error
}
