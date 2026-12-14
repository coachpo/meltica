package postgres

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/marketplace"
	"github.com/coachpo/meltica/internal/testutil/marketfixture"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestStrategySourceTransactions(t *testing.T) {
	ctx := t.Context()
	db := testpostgres.New(t)
	store := NewContextStore(db, func(ctx context.Context) error { return ctx.Err() })
	fresh := marketplace.Source{Origin: marketplace.Origin{ID: uuid.NewString(), Kind: "git", RepositoryURL: "file:///test", Ref: "main"}}
	if list, err := store.ListSources(ctx); err != nil || len(list) != 0 || list == nil {
		t.Fatal(list, err)
	}
	if err := store.AddSource(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	if s, err := store.SourceByID(ctx, fresh.ID); err != nil || s != fresh {
		t.Fatal(s, err)
	}
	duplicate := fresh
	duplicate.ID = uuid.NewString()
	if err := store.AddSource(ctx, duplicate); !errors.Is(err, marketplace.ErrDuplicate) {
		t.Fatal(err)
	}

	item := marketfixture.Script{Name: "metric", Code: "\ufeff// example\r\n"}
	rev := marketplace.Revision{Selection: item.Selection(), Tag: "1", Aliases: []string{"1", "latest"}, Contract: 1, Body: []byte(item.Code)}
	saved := marketplace.Snapshot{Source: fresh, Revisions: []marketplace.Revision{rev}}
	saved.Source.Ref, saved.Source.Name = "refs/heads/main", "Fixture"
	saved.Source.Commit, saved.Source.SyncedAt, saved.Source.SyncRevision = strings.Repeat("c", 40), 1000, 1
	if err := store.SaveSync(ctx, saved); err != nil {
		t.Fatal(err)
	}
	duplicate.Ref = saved.Source.Ref
	if err := store.AddSource(ctx, duplicate); !errors.Is(err, marketplace.ErrDuplicate) {
		t.Fatal(err)
	}
	check := func(expected marketplace.Snapshot) {
		t.Helper()
		if got, err := store.ListSources(ctx); err != nil || !reflect.DeepEqual(got, []marketplace.Source{expected.Source}) {
			t.Fatal(got, err)
		}
		if err := store.UseSource(ctx, fresh.ID, false, func(current marketplace.Snapshot, _ func() error) error {
			if !reflect.DeepEqual(current, expected) {
				t.Fatalf("partial snapshot: %#v", current)
			}
			current.Revisions[0].Body[0] = 42
			current.Revisions[0].Aliases[0] = "changed"
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check(saved)
	// A failed second insert must not publish the new head or remove old files.
	invalid := saved
	invalid.Source.SyncRevision++
	invalid.Source.Commit = strings.Repeat("e", 40)
	broken := rev
	broken.Hash = "sha256:" + strings.Repeat("0", 64)
	invalid.Revisions = []marketplace.Revision{rev, broken}
	if err := store.SaveSync(ctx, invalid); !errors.Is(err, contextstore.ErrNotApplied) {
		t.Fatal(err)
	}
	check(saved)
	failed := saved
	failed.Source.SyncRevision++
	failed.Source.SyncError = "not found"
	if err := store.SaveSync(ctx, marketplace.Snapshot{Source: failed.Source}); err != nil {
		t.Fatal(err)
	}
	check(failed)
	if err := store.SaveSync(ctx, saved); !errors.Is(err, marketplace.ErrChanged) {
		t.Fatal(err)
	}
	if err := store.RemoveSource(ctx, fresh.ID, 1); !errors.Is(err, marketplace.ErrChanged) {
		t.Fatal(err)
	}
	if err := store.UseSource(ctx, fresh.ID, true, func(current marketplace.Snapshot, verify func() error) error {
		if !reflect.DeepEqual(current, failed) {
			t.Fatal(current)
		}
		_, err := db.Exec(ctx, "SELECT 1 FROM strategy_sources WHERE source_id=$1 FOR UPDATE NOWAIT", fresh.ID)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "55P03" {
			t.Fatalf("reviewed source was not locked: %v", err)
		}
		return verify()
	}); err != nil {
		t.Fatal(err)
	}
	lost := false
	changing := NewContextStore(db, func(context.Context) error {
		if lost {
			return errors.New("lease lost")
		}
		return nil
	})
	if err := changing.UseSource(ctx, fresh.ID, true, func(_ marketplace.Snapshot, verify func() error) error { lost = true; return verify() }); !errors.Is(err, contextstore.ErrUnverified) {
		t.Fatal("writer changed during staging", err)
	}
	stale := NewContextStore(db, func(context.Context) error { return errors.New("lease lost") })
	if err := stale.UseSource(ctx, fresh.ID, true, func(marketplace.Snapshot, func() error) error { t.Fatal("old writer published"); return nil }); !errors.Is(err, contextstore.ErrUnverified) {
		t.Fatal(err)
	}
	if err := stale.RemoveSource(ctx, fresh.ID, 2); !errors.Is(err, contextstore.ErrUnverified) {
		t.Fatal(err)
	}
	check(failed)
	if err := store.RemoveSource(ctx, fresh.ID, 2); err != nil {
		t.Fatal(err)
	}
	invalid.Source.SyncRevision = 3
	invalid.Revisions = []marketplace.Revision{rev}
	if err := store.SaveSync(ctx, invalid); !errors.Is(err, marketplace.ErrChanged) {
		t.Fatal(err)
	}
	if _, err := store.SourceByID(ctx, fresh.ID); !errors.Is(err, marketplace.ErrNotFound) {
		t.Fatal(err)
	}
	if err := store.UseSource(ctx, fresh.ID, true, func(marketplace.Snapshot, func() error) error { t.Fatal("removed source"); return nil }); !errors.Is(err, marketplace.ErrNotFound) {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM strategy_source_revisions").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
