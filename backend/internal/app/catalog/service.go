package catalog

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/marketplace"
	"github.com/google/uuid"
)

// Fetcher returns a validated snapshot. Only Sync may invoke it.
type Fetcher interface {
	Fetch(context.Context, marketplace.Origin) (marketplace.Snapshot, error)
}

// Service coordinates subscriptions, not installed or running strategies.
type Service struct {
	store   marketplace.Store
	remote  Fetcher
	syncing sync.Map
}

// New uses the persisted source list as-is, even when every remote is offline.
func New(store marketplace.Store, remote Fetcher) *Service {
	return &Service{store: store, remote: remote, syncing: sync.Map{}}
}

// Add records a subscription. Resolution and fetching require explicit Sync.
func (s *Service) Add(ctx context.Context, url, ref string) (marketplace.Source, error) {
	var src marketplace.Source
	protocol, err := marketplace.Transport(url)
	if err != nil {
		return src, fmt.Errorf("strategy source: %w", err)
	}
	if _, rest, ok := strings.Cut(url, "://"); ok {
		url = protocol + "://" + rest
	}
	if !marketplace.ValidRef(ref) {
		return src, marketplace.ErrRef
	}
	if ref == "" {
		ref = "HEAD"
	}
	if marketplace.ObjectFormat(ref) != "" {
		ref = strings.ToLower(ref)
	}
	src.ID, src.Kind, src.RepositoryURL, src.Ref = uuid.NewString(), "git", url, ref
	if err := s.store.AddSource(ctx, src); err != nil {
		return marketplace.Source{}, fmt.Errorf("add strategy source: %w", err)
	}
	return src, nil
}

// List includes failed attempts even when there is no previous snapshot.
func (s *Service) List(ctx context.Context) ([]marketplace.Source, error) {
	result, err := s.store.ListSources(ctx)
	if err != nil {
		return nil, fmt.Errorf("list strategy sources: %w", err)
	}
	return result, nil
}

// Remove rejects reviews predating the most recent sync attempt.
func (s *Service) Remove(ctx context.Context, id string, revision int64) error {
	if err := s.store.RemoveSource(ctx, id, revision); err != nil {
		return fmt.Errorf("remove strategy source: %w", err)
	}
	return nil
}

// Visit holds a consistent snapshot while reading or registering it.
func (s *Service) Visit(ctx context.Context, id string, write bool, visit marketplace.Visit) error {
	if err := s.store.UseSource(ctx, id, write, visit); err != nil {
		return fmt.Errorf("read strategy snapshot: %w", err)
	}
	return nil
}

// Sync fetches without holding a database connection or the global control
// lock. The caller must recheck the control review under its lock in guard.
// A recorded fetch failure returns a source with SyncError and no Go error.
func (s *Service) Sync(ctx context.Context, id string, revision int64, guard func(publish func() error) error) (marketplace.Source, error) {
	var empty marketplace.Source
	canonical, err := uuid.Parse(id)
	if err != nil {
		return empty, marketplace.ErrNotFound
	}
	id = canonical.String()
	if _, busy := s.syncing.LoadOrStore(id, struct{}{}); busy {
		return empty, marketplace.ErrBusy
	}
	defer s.syncing.Delete(id)
	before, err := s.store.SourceByID(ctx, id)
	if err != nil {
		return empty, fmt.Errorf("read strategy source: %w", err)
	}
	if before.SyncRevision != revision {
		return empty, marketplace.ErrChanged
	}
	next, err := s.remote.Fetch(ctx, before.Origin)
	if err != nil {
		next = marketplace.Snapshot{Source: before, Revisions: nil}
		next.Source.SyncError = syncDiagnosis(err)
	} else {
		next.Source.SyncedAt = time.Now().UnixMilli()
	}
	next.Source.SyncRevision = revision + 1
	// A peer disconnect may cancel Git. Retain the outcome, but only on the
	// same reviewed subscription and while still authorized to publish it.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err = guard(func() error {
		result := s.store.SaveSync(finish, next)
		// Only a confirmed rollback permits recording a separate failed attempt.
		// Never replay the snapshot or advance an unknown or changed version.
		if next.Source.SyncError == "" && errors.Is(result, contextstore.ErrNotApplied) && !errors.Is(result, contextstore.ErrUnverified) && !errors.Is(result, marketplace.ErrChanged) {
			next = marketplace.Snapshot{Source: before, Revisions: nil}
			next.Source.SyncRevision++
			next.Source.SyncError = "could not store the strategy snapshot"
			if errors.Is(result, marketplace.ErrDuplicate) {
				next.Source.SyncError = marketplace.ErrDuplicate.Error()
			}
			record, end := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer end()
			result = s.store.SaveSync(record, next)
		}
		if result != nil {
			return fmt.Errorf("save strategy source: %w", result)
		}
		return nil
	})
	if err != nil {
		return empty, err
	}
	return next.Source, nil
}

func syncDiagnosis(err error) string {
	var problems marketplace.Problems
	var diagnostic marketplace.Diagnostic
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "strategy source sync timed out"
	case errors.Is(err, context.Canceled):
		return "strategy source sync canceled"
	case errors.As(err, &problems):
		return "invalid strategy snapshot; run gateway validate on this commit"
	case errors.As(err, &diagnostic):
		return diagnostic.Error()
	default:
		return "could not synchronize the strategy source"
	}
}
