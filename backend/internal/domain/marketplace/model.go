// Package marketplace defines the public distribution format and snapshot
// boundary. It has no provider, account or execution dependencies.
package marketplace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	// QuoteContract adds explicit, market-scoped decimal quotes.
	QuoteContract = 2
	// Contract is used for new console uploads. Existing pins keep their original API.
	Contract = QuoteContract
	// Index is relative to the source repository root.
	Index = "marketplace.json"
	// MaxFileBytes bounds both the manifests and each individual module.
	MaxFileBytes = 1 << 20
	// MaxSnapshotBytes bounds the raw script data held for one atomic import.
	MaxSnapshotBytes = 64 << 20
)

// Contracts enumerates supported script APIs; later numbers do not imply
// compatibility with every earlier version.
func Contracts() []int32 { return []int32{1, QuoteContract} }

// Supports reports whether an exact script API is implemented.
func Supports(version int32) bool { return slices.Contains(Contracts(), version) }

var (
	// ErrNotFound identifies a source that is no longer available.
	ErrNotFound = errors.New("strategy source not found")
	// ErrDuplicate prevents multiple identities for the same repository and ref.
	ErrDuplicate = errors.New("strategy repository and ref already configured")
	// ErrChanged requires a new review after synchronization or removal.
	ErrChanged = errors.New("strategy source changed; review its snapshot again")
	// ErrBusy means another explicit sync is already running.
	ErrBusy = errors.New("strategy source sync already in progress")
)

// Diagnostic is an operator-safe sync failure. Never build it from Git output.
type Diagnostic struct{ Message string }

func (e Diagnostic) Error() string { return e.Message }

// Origin is copied by value into the gateway manifest. ID is the original
// subscription, while repository and canonical ref identify the publisher.
type Origin struct {
	Kind          string `json:"kind"`
	ID            string `json:"id,omitempty"`
	Name          string `json:"name,omitempty"`
	RepositoryURL string `json:"repositoryUrl,omitempty"`
	Ref           string `json:"ref,omitempty"`
	Commit        string `json:"commit,omitempty"`
}

// Local identifies a revision submitted through the upload API.
func Local() Origin {
	var o Origin
	o.Kind = "local"
	return o
}

// SamePublisher survives removing and adding the same source. A fork,
// another branch or another transport does not silently acquire its names.
func (o Origin) SamePublisher(other Origin) bool {
	return o.Kind == "git" && other.Kind == "git" && o.RepositoryURL == other.RepositoryURL && o.Ref == other.Ref
}

// Source is one independently synchronized subscription. Before the first
// successful sync it has neither a commit nor a synchronization timestamp.
type Source struct {
	Origin
	SyncedAt     int64  `json:"syncedAt,omitempty"`
	SyncError    string `json:"syncError,omitempty"`
	SyncRevision int64  `json:"syncRevision"`
}

// Selection addresses one immutable script within a reviewed snapshot.
type Selection struct {
	Name string `json:"name"`
	Hash string `json:"hash"`
}

// Revision contains exact script bytes; no normalization is permitted.
type Revision struct {
	Selection
	Tag      string   `json:"tag"`
	Contract int32    `json:"contract"`
	Aliases  []string `json:"aliases"`
	Body     []byte   `json:"-"`
}

// Distribution is the validated content of one tree, without any
// self-reported repository identity or installation information.
type Distribution struct {
	Name      string
	Revisions []Revision
}

// Snapshot pairs a single source row with its complete set of revisions.
type Snapshot struct {
	Source    Source
	Revisions []Revision
}

// Visit receives a stable snapshot. For a write, verify must be called
// immediately before the final publication, after validation and staging.
type Visit func(snapshot Snapshot, verify func() error) error

// Store maintains the source catalog. UseSource holds the selected snapshot
// stable for the callback. A writer must also own the gateway's write lease.
type Store interface {
	ListSources(context.Context) ([]Source, error)
	SourceByID(context.Context, string) (Source, error)
	AddSource(context.Context, Source) error
	RemoveSource(context.Context, string, int64) error
	SaveSync(context.Context, Snapshot) error
	UseSource(ctx context.Context, id string, write bool, visit Visit) error
}

// ReadFile returns the bytes of a regular file. Missing, linked or oversized
// entries are Problems; repository or I/O failures prevent validation.
type ReadFile func(string) ([]byte, error)

// Problem is a format or file-level defect in a distribution.
type Problem struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (p Problem) Error() string { return p.Path + ": " + p.Message }

// Problems is an ordered list of validation errors, not a transport failure.
type Problems []Problem

func (p Problems) Error() string {
	if len(p) == 0 {
		return "invalid strategy source"
	}
	if len(p) == 1 {
		return p[0].Error()
	}
	return fmt.Sprintf("%s (+%d more)", p[0].Error(), len(p)-1)
}

// CheckDisplayName validates UTF-8 byte length against the index contract.
func CheckDisplayName(name string) bool {
	return name != "" && name == strings.TrimSpace(name) && len(name) <= 128 && !strings.ContainsAny(name, "\x00\r\n")
}
