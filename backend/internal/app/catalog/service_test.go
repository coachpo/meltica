package catalog_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coachpo/meltica/internal/app/catalog"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/marketplace"
	"github.com/coachpo/meltica/internal/infra/gitmarket"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/testutil/marketfixture"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

func TestMain(m *testing.M) { os.Exit(testpostgres.Run(m)) }

func immediate(publish func() error) error { return publish() }

func TestExplicitSync(t *testing.T) {
	ctx := t.Context()
	store := postgres.NewContextStore(testpostgres.New(t), func(ctx context.Context) error { return ctx.Err() })
	service := catalog.New(store, gitmarket.Fetcher{})
	repo := marketfixture.NewRepo(t)
	if _, err := service.Add(ctx, "https://operator:password@example.invalid/repo", ""); !errors.Is(err, marketplace.ErrAddress) || strings.Contains(err.Error(), "password") {
		t.Fatal(err)
	}
	if _, err := service.Add(ctx, repo.URL, "./x"); !errors.Is(err, marketplace.ErrRef) {
		t.Fatal(err)
	}
	src, err := service.Add(ctx, repo.URL, "main")
	if err != nil || src.SyncRevision != 0 || src.Commit != "" {
		t.Fatal(src, err)
	}
	id := src.ID
	if result, err := service.Sync(ctx, id, 0, immediate); err != nil || result.SyncRevision != 1 || result.SyncError == "" || result.Commit != "" {
		t.Fatal(result, err)
	}
	item := marketfixture.Script{Name: "cursor", Tag: "line", Aliases: []string{"latest"}, Contract: 1, Code: "// example\n"}
	marketfixture.Write(t, repo.Dir, "First", item)
	first := repo.Commit(t)
	if _, err := service.Sync(ctx, id, 0, immediate); !errors.Is(err, marketplace.ErrChanged) {
		t.Fatal(err)
	}
	ok, err := service.Sync(ctx, id, 1, immediate)
	if err != nil || ok.SyncRevision != 2 || ok.Commit != first || ok.SyncedAt == 0 || ok.SyncError != "" || ok.Ref != "refs/heads/main" {
		t.Fatal(ok, err)
	}
	if err := os.WriteFile(filepath.Join(repo.Dir, item.Path()), []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	repo.Commit(t)
	fail, err := service.Sync(ctx, id, 2, immediate)
	if err != nil || fail.SyncRevision != 3 || fail.Commit != first || fail.SyncedAt != ok.SyncedAt || !strings.Contains(fail.SyncError, "gateway validate") {
		t.Fatal(fail, err)
	}
	offline := catalog.New(store, nil)
	if list, err := offline.List(ctx); err != nil || len(list) != 1 || list[0] != fail {
		t.Fatal(list, err)
	}
	if err := offline.Visit(ctx, id, false, func(snapshot marketplace.Snapshot, _ func() error) error {
		if snapshot.Source != fail || len(snapshot.Revisions) != 1 || string(snapshot.Revisions[0].Body) != item.Code {
			t.Fatal("lost good snapshot")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	item.Code = "// second"
	marketfixture.Write(t, repo.Dir, "Next", item)
	second := repo.Commit(t)
	if result, err := service.Sync(ctx, id, 3, immediate); err != nil || result.SyncRevision != 4 || result.SyncError != "" || result.Commit != second || result.Name != "Next" {
		t.Fatal(result, err)
	}
	if err := service.Remove(ctx, id, 3); !errors.Is(err, marketplace.ErrChanged) {
		t.Fatal(err)
	}
	if err := service.Remove(ctx, id, 4); err != nil {
		t.Fatal(err)
	}
	locked, err := service.Add(ctx, repo.URL, "refs/heads/main")
	if err != nil {
		t.Fatal(err)
	}
	shorter, err := service.Add(ctx, repo.URL, "main")
	if err != nil {
		t.Fatal(err)
	}
	if result, err := service.Sync(ctx, shorter.ID, 0, immediate); err != nil || result.SyncRevision != 1 || result.SyncError != marketplace.ErrDuplicate.Error() {
		t.Fatal(result, err)
	}
	if err := service.Remove(ctx, locked.ID, 0); err != nil {
		t.Fatal(err)
	}
	if result, err := service.Sync(ctx, shorter.ID, 1, immediate); err != nil || result.Commit != second {
		t.Fatal(result, err)
	}
}

type fetchFunc func(context.Context, marketplace.Origin) (marketplace.Snapshot, error)

func (f fetchFunc) Fetch(ctx context.Context, origin marketplace.Origin) (marketplace.Snapshot, error) {
	return f(ctx, origin)
}

func TestSyncCoordination(t *testing.T) {
	ctx := t.Context()
	store := postgres.NewContextStore(testpostgres.New(t), func(ctx context.Context) error { return ctx.Err() })
	started, finish := make(chan string, 1), make(chan struct{})
	fake := fetchFunc(func(ctx context.Context, o marketplace.Origin) (marketplace.Snapshot, error) {
		started <- o.ID
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return marketplace.Snapshot{}, errors.New("private output")
	})
	service := catalog.New(store, fake)
	src, err := service.Add(ctx, "file:///one", "")
	if err != nil || src.Ref != "HEAD" {
		t.Fatal(src, err)
	}
	other, err := service.Add(ctx, "file:///two", "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := service.Sync(ctx, src.ID, 0, immediate); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatal(err)
	}
	if _, err := service.Sync(ctx, src.ID, 0, immediate); !errors.Is(err, marketplace.ErrBusy) {
		t.Fatal(err)
	}
	for _, alternate := range []string{strings.ToUpper(src.ID), strings.ReplaceAll(src.ID, "-", "")} {
		if _, err := service.Sync(ctx, alternate, 0, immediate); !errors.Is(err, marketplace.ErrBusy) {
			t.Fatal(alternate, err)
		}
	}
	if err := service.Remove(ctx, src.ID, 0); err != nil {
		t.Fatal(err)
	}
	close(finish)
	if err := <-done; !errors.Is(err, marketplace.ErrChanged) {
		t.Fatal("late fetch after delete", err)
	}
	changed := errors.New("control review expired")
	if _, err := service.Sync(ctx, other.ID, 0, func(func() error) error { return changed }); !errors.Is(err, changed) {
		t.Fatal(err)
	}
	<-started
	if got, err := service.List(ctx); err != nil || len(got) != 1 || got[0] != other {
		t.Fatal(got, err)
	}
	if result, err := service.Sync(ctx, other.ID, 0, immediate); err != nil || result.SyncError == "" || strings.Contains(result.SyncError, "private output") {
		t.Fatal(result, err)
	}
}

type unavailableStore struct {
	marketplace.Store
	cause    error
	attempts int
}

func (s *unavailableStore) SaveSync(ctx context.Context, snapshot marketplace.Snapshot) error {
	s.attempts++
	if snapshot.Source.SyncError != "" {
		return s.Store.SaveSync(ctx, snapshot)
	}
	return s.cause
}

func TestSyncOnlyRecordsFailureOnKnownRollback(t *testing.T) {
	ctx := t.Context()
	store := &unavailableStore{Store: postgres.NewContextStore(testpostgres.New(t), func(ctx context.Context) error { return ctx.Err() })}
	api := catalog.New(store, fetchFunc(func(_ context.Context, origin marketplace.Origin) (marketplace.Snapshot, error) {
		origin.Name = "candidate"
		origin.Commit = strings.Repeat("c", 40)
		return marketplace.Snapshot{Source: marketplace.Source{Origin: origin}}, nil
	}))
	src, err := api.Add(ctx, "file:///source", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{contextstore.ErrUnverified, errors.Join(contextstore.ErrNotApplied, marketplace.ErrChanged), errors.New("connection lost")} {
		store.cause = err
		store.attempts = 0
		if _, got := api.Sync(ctx, src.ID, 0, immediate); !errors.Is(got, err) || store.attempts != 1 {
			t.Fatal("retried uncertain or stale result", got, store.attempts)
		}
	}
	store.attempts = 0
	store.cause = errors.Join(contextstore.ErrNotApplied, errors.New("internal details"))
	result, err := api.Sync(ctx, src.ID, 0, immediate)
	if err != nil || result.SyncRevision != 1 || result.Commit != "" || result.Name != "" || result.SyncError == "" || strings.Contains(result.SyncError, "internal") || store.attempts != 2 {
		t.Fatal("rollback not recorded", result, err)
	}
	if got, err := store.SourceByID(ctx, src.ID); err != nil || got != result {
		t.Fatal(got, err)
	}
}
