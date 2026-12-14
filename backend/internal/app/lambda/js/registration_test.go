package js

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coachpo/meltica/internal/domain/marketplace"
	json "github.com/goccy/go-json"
	"github.com/google/uuid"
)

func sourceRevision(name, version string, aliases ...string) marketplace.Revision {
	data := []byte("\ufeff" + strings.NewReplacer("noop", name, "v1.0.0", version, "\n", "\r\n").Replace(sampleModule))
	return marketplace.Revision{Selection: marketplace.Selection{Name: name, Hash: sourceHash(data)}, Tag: version, Aliases: aliases, Contract: 1, Body: data}
}

func syntheticSource(revisions ...marketplace.Revision) marketplace.Snapshot {
	src := marketplace.Source{Origin: marketplace.Origin{Kind: "git", Name: "Workshop", ID: uuid.NewString(), RepositoryURL: "file:///workshop", Ref: "refs/heads/main", Commit: strings.Repeat("a", 40)}, SyncRevision: 1, SyncedAt: 10}
	return marketplace.Snapshot{Source: src, Revisions: revisions}
}

func selection(t *testing.T, l *Loader, snapshot marketplace.Snapshot) Registration {
	t.Helper()
	reg, err := l.RegistrySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	input := Registration{Commit: snapshot.Source.Commit, SyncRevision: snapshot.Source.SyncRevision, RegistryRevision: reg.Revision()}
	for _, r := range snapshot.Revisions {
		input.Revisions = append(input.Revisions, r.Selection)
	}
	return input
}

func reviewedInstall(t *testing.T, l *Loader, snapshot marketplace.Snapshot, request Registration) RegistrationReview {
	t.Helper()
	plan, err := l.ReviewRegistration(snapshot, request, nil)
	if err != nil {
		t.Fatal(err)
	}
	done, err := l.Register(t.Context(), snapshot, request, nil, plan.Key, t.Context().Err)
	if err != nil || done.Key != plan.Key {
		t.Fatalf("register: %v", err)
	}
	reg, err := l.RegistrySnapshot()
	if err != nil || reg.Revision() != plan.NextRegistryRevision {
		t.Fatalf("different manifest was installed: %v", err)
	}
	return plan
}

func TestSourceRegistrationDoesNotPublishOrRewriteProvenance(t *testing.T) {
	ctx := t.Context()
	l := newRegistryLoader(t)
	older := sourceRevision("measure", "one", "one")
	newer := sourceRevision("measure", "two", "latest", "two", "stable")
	newer.Tag = "release"
	snapshot := syntheticSource(older, newer)
	input := selection(t, l, snapshot)
	partial := input
	partial.Revisions = input.Revisions[:1]
	if _, err := l.ReviewRegistration(snapshot, partial, nil); err == nil {
		t.Fatal("silently imported an unselected source latest")
	}
	partial.Revisions = input.Revisions[1:]
	plan := reviewedInstall(t, l, snapshot, partial)
	if len(plan.Revisions) != 1 || len(plan.Aliases) != 3 || len(plan.Affected) != 0 || plan.Source != snapshot.Source {
		t.Fatal(plan)
	}
	if len(l.List()) != 0 {
		t.Fatal("registration published the runtime")
	}
	if err := l.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Get(older.Hash); !errors.Is(err, ErrModuleNotFound) {
		t.Fatal("unreviewed revision appeared", err)
	}
	mod, err := l.Module("measure")
	if err != nil || mod.Tag != "release" || mod.Metadata.Tag != "release" || mod.Contract != 1 || mod.Origin != snapshot.Source.Origin || len(mod.Revisions) != 1 || mod.Revisions[0].Origin != mod.Origin {
		t.Fatal(mod, err)
	}
	if _, err := l.Read("measure:stable", false); !errors.Is(err, ErrSourceRestricted) {
		t.Fatal(err)
	}
	if got, err := l.Read("measure:stable", true); err != nil || string(got) != string(newer.Body) {
		t.Fatal("changed BOM/line endings", err)
	}
	// The same repository has a different subscription and no longer publishes
	// the old latest. A prior pin retains the commit that supplied its bytes.
	replacement := syntheticSource(older)
	replacement.Source.Commit = strings.Repeat("b", 40)
	replacement.Revisions[0].Aliases = []string{"one", "latest", "stable"}
	plan = reviewedInstall(t, l, replacement, selection(t, l, replacement))
	if len(plan.Kept) != 2 || len(plan.Aliases) != 1 || plan.Aliases[0].Tag != "one" {
		t.Fatal(plan)
	}
	reg, err := l.RegistrySnapshot()
	if err != nil || reg["measure"].Tags["latest"] != newer.Hash || reg["measure"].Tags["stable"] != newer.Hash || reg["measure"].Hashes[older.Hash].Origin.ID != replacement.Source.ID {
		t.Fatal(reg, err)
	}
	if _, err := l.Get(older.Hash); err == nil {
		t.Fatal("implicit refresh")
	}
	input = selection(t, l, replacement)
	input.MoveLatest = []string{"measure"}
	plan = reviewedInstall(t, l, replacement, input)
	if len(plan.Kept) != 1 || len(plan.Aliases) != 1 || plan.Aliases[0].Tag != "latest" || plan.Revisions[0].Added {
		t.Fatal(plan)
	}
	other, err := NewLoader(l.Root())
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if now, err := other.Module("measure"); err != nil || now.Hash != older.Hash || now.Origin != replacement.Source.Origin {
		t.Fatal(now, err)
	}
	if pin, err := other.Module("measure:stable"); err != nil || pin.Origin != snapshot.Source.Origin || pin.Tag != "release" {
		t.Fatal(pin, err)
	}
	res, err := other.ResolveReference(newer.Hash)
	if err != nil || res.Alias == "" || mod.TagAliases[res.Alias] != newer.Hash {
		t.Fatal("not a real alias", res, err)
	}
	if _, err := other.AssignTag("measure", "prior", newer.Hash, TagReview{Verify: t.Context().Err}); err != nil {
		t.Fatal(err)
	}
}

func TestSourceNameRemainsBoundAcrossDeletionAndLocalEdit(t *testing.T) {
	l := newRegistryLoader(t)
	item := sourceRevision("cursor", "first", "latest", "first")
	src := syntheticSource(item)
	reviewedInstall(t, l, src, selection(t, l, src))
	other := syntheticSource(sourceRevision("cursor", "next", "latest"))
	other.Source.RepositoryURL = "file:///independent"
	check := func() {
		t.Helper()
		reg, err := l.RegistrySnapshot()
		if err != nil {
			t.Fatal(err)
		}
		offers := reg.Offers(other)
		if len(offers) != 1 || offers[0].Conflict == nil || *offers[0].Conflict != src.Source.Origin || offers[0].Body != nil {
			t.Fatal(offers)
		}
		_, err = l.ReviewRegistration(other, selection(t, l, other), nil)
		var conflict *OwnerConflict
		if !errors.As(err, &conflict) || !strings.Contains(err.Error(), src.Source.RepositoryURL) || !strings.Contains(err.Error(), src.Source.Name) {
			t.Fatal(err)
		}
	}
	check()
	local := storeModule(t, l, string(sourceRevision("cursor", "local").Body))
	if local.Module.Origin != marketplace.Local() {
		t.Fatal("new upload inherited a Git origin")
	}
	same := storeModule(t, l, string(item.Body))
	if same.Module.Origin != src.Source.Origin {
		t.Fatal("re-upload rewrote existing provenance")
	}
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := l.Delete("cursor@"+item.Hash, t.Context().Err); err != nil {
		t.Fatal(err)
	}
	check()
	if err := l.Delete("cursor", t.Context().Err); err != nil {
		t.Fatal(err)
	}
	var err error
	l, err = NewLoader(l.Root())
	if err != nil {
		t.Fatal(err)
	}
	if err = l.Refresh(t.Context()); err != nil || len(l.List()) != 0 {
		t.Fatal(l.List(), err)
	}
	check()
	reviewedInstall(t, l, src, selection(t, l, src))
}

func TestSourceBatchReviewAndFailureAtomicity(t *testing.T) {
	l := newRegistryLoader(t)
	ctx := t.Context()
	first, other := sourceRevision("alpha", "one", "latest"), sourceRevision("beta", "two", "latest")
	snapshot := syntheticSource(first, other)
	request := selection(t, l, snapshot)
	review, err := l.ReviewRegistration(snapshot, request, nil)
	if err != nil {
		t.Fatal(err)
	}
	for label, alter := range map[string]func(*Registration){
		"commit":           func(r *Registration) { r.Commit = strings.Repeat("b", 40) },
		"failed sync":      func(r *Registration) { r.SyncRevision++ },
		"different set":    func(r *Registration) { r.Revisions = r.Revisions[:1] },
		"bad alias action": func(r *Registration) { r.MoveLatest = []string{"beta"} },
		"duplicate":        func(r *Registration) { r.Revisions = []marketplace.Selection{first.Selection, first.Selection} },
		"missing":          func(r *Registration) { r.Revisions = []marketplace.Selection{{Name: "gone", Hash: first.Hash}} },
		"none":             func(r *Registration) { r.Revisions = nil },
	} {
		r := request
		alter(&r)
		if _, err := l.Register(ctx, snapshot, r, nil, review.Key, t.Context().Err); err == nil {
			t.Fatal(label)
		}
	}
	if _, err := l.Register(ctx, snapshot, request, nil, "", t.Context().Err); !errors.Is(err, ErrStaleReview) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(l.Root(), "registry.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unapproved manifest")
	}
	snapshot.Revisions[1].Contract = 3
	if offers := (RegistrySnapshot{}).Offers(snapshot); !offers[0].Compatible || offers[1].Compatible {
		t.Fatal(offers)
	}
	if _, err := l.Register(ctx, snapshot, request, nil, review.Key, t.Context().Err); !errors.Is(err, ErrContract) {
		t.Fatal(err)
	}
	snapshot.Revisions[1] = other
	snapshot.Revisions[1].Body = []byte("wrong bytes")
	if _, err := l.Register(ctx, snapshot, request, nil, review.Key, t.Context().Err); err == nil {
		t.Fatal("digest not checked")
	}
	// Preview has no side effects even for syntactically valid code which
	// cannot be initialized. A later bad item must prevent the entire write.
	invalid := other
	invalid.Body = []byte("throw new Error('registration only');")
	invalid.Hash = sourceHash(invalid.Body)
	snapshot.Revisions[1] = invalid
	batch := selection(t, l, snapshot)
	bad, err := l.ReviewRegistration(snapshot, batch, nil)
	if err != nil {
		t.Fatal("script ran during preview", err)
	}
	if _, err := l.Register(ctx, snapshot, batch, nil, bad.Key, t.Context().Err); err == nil {
		t.Fatal("accepted unusable module")
	}
	if files, err := os.ReadDir(l.Root()); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	snapshot.Revisions[1] = other
	storeModule(t, l, sampleModule)
	if _, err := l.Register(ctx, snapshot, request, nil, review.Key, t.Context().Err); !errors.Is(err, ErrRegistryChanged) {
		t.Fatal(err)
	}
	current, err := l.RegistrySnapshot()
	if err != nil || len(current) != 1 {
		t.Fatal(err)
	}
	request = selection(t, l, snapshot)
	review, err = l.ReviewRegistration(snapshot, request, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.Root(), "beta"), []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Register(ctx, snapshot, request, nil, review.Key, t.Context().Err); err == nil {
		t.Fatal("missing second file published")
	}
	if actual, err := l.RegistrySnapshot(); err != nil || actual.Revision() != current.Revision() {
		t.Fatal("partially installed source", actual, err)
	}
}

func TestRefreshIncompleteContractKeepsWorkingCatalog(t *testing.T) {
	l := newRegistryLoader(t)
	created := storeModule(t, l, sampleModule)
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	reg, err := l.RegistrySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	entry := reg[created.Name]
	loc := entry.Hashes[created.Hash]
	for _, unsupported := range []int32{0, 3} {
		loc.Contract = unsupported
		entry.Hashes[created.Hash] = loc
		data, err := json.Marshal(reg)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(l.Root(), "registry.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := l.Refresh(t.Context()); !errors.Is(err, ErrContract) {
			t.Fatal(err)
		}
		active, err := l.Get(created.Name)
		if err != nil || active.Hash != created.Hash || active.Contract != 2 {
			t.Fatal(active, err)
		}
	}
}

func reviewedUpload(t *testing.T, l *Loader, code []byte, request Upload) ModuleResolution {
	t.Helper()
	request.Preview = true
	preview, err := l.Store(t.Context(), code, request)
	if err != nil {
		t.Fatal(err)
	}
	request.Preview, request.Review = false, preview.Review.Key
	result, err := l.Store(t.Context(), code, request)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestUploadOnlyMovesReviewedAliases(t *testing.T) {
	l := newRegistryLoader(t)
	first := storeModule(t, l, sampleModule)
	changed := sampleModule + "// changed"
	second := storeModule(t, l, changed)
	entry, err := l.RegistrySnapshot()
	if err != nil || entry[first.Name].Tags["latest"] != first.Hash || entry[first.Name].Tags[first.Tag] != first.Hash || len(entry[first.Name].Hashes) != 2 {
		t.Fatal(entry, err)
	}
	if _, err := l.Store(t.Context(), []byte(changed), Upload{MoveLatest: true}); !errors.Is(err, ErrStaleReview) {
		t.Fatal("unreviewed latest move", err)
	}
	pending := Upload{MoveLatest: true, Preview: true, ControlRevision: "first", Bindings: []Binding{{ID: "floating", Selector: first.Name, Hash: first.Hash}, {ID: "pinned", Selector: first.Name + "@" + first.Hash, Hash: first.Hash}}}
	preview, err := l.Store(t.Context(), []byte(changed), pending)
	if err != nil || len(preview.Review.Affected) != 1 || preview.Review.Affected[0].ID != "floating" || preview.Review.Affected[0].NextHash != second.Hash {
		t.Fatal(preview, err)
	}
	pending.Review = preview.Review.Key
	pending.Preview = false
	pending.ControlRevision = "changed"
	if _, err := l.Store(t.Context(), []byte(changed), pending); !errors.Is(err, ErrStaleReview) {
		t.Fatal(err)
	}
	pending.ControlRevision = "first"
	pending.Bindings[0].Running = true
	if _, err := l.Store(t.Context(), []byte(changed), pending); !errors.Is(err, ErrStaleReview) {
		t.Fatal(err)
	}
	pending.Bindings[0].Running = false
	pending.MoveTag = true
	if _, err := l.Store(t.Context(), []byte(changed), pending); !errors.Is(err, ErrStaleReview) {
		t.Fatal(err)
	}
	pending.MoveTag = false
	if _, err := l.Store(t.Context(), []byte(changed), pending); err != nil {
		t.Fatal(err)
	}
	entry, err = l.RegistrySnapshot()
	if err != nil || entry[first.Name].Tags["latest"] != second.Hash || entry[first.Name].Tags[first.Tag] != first.Hash {
		t.Fatal(entry, err)
	}
	// Metadata named "latest" is not a second path to overwrite the alias.
	latest := strings.ReplaceAll(changed, first.Tag, "latest")
	result := storeModule(t, l, latest)
	entry, err = l.RegistrySnapshot()
	if err != nil || result.Alias != "" || entry[first.Name].Tags["latest"] != second.Hash {
		t.Fatal(result, entry, err)
	}
}

func TestIdenticalLocalPinDisclosesFirstNameClaim(t *testing.T) {
	l := newRegistryLoader(t)
	item := sourceRevision("cursor", "first", "latest", "first")
	item.Contract = 2
	storeModule(t, l, string(item.Body))
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Read(item.Name, false); err != nil {
		t.Fatal(err)
	}
	src := syntheticSource(item)
	input := selection(t, l, src)
	first := reviewedInstall(t, l, src, input)
	if _, err := l.Read(item.Name, false); !errors.Is(err, ErrSourceRestricted) {
		t.Fatal("claim not enforced before refresh", err)
	}
	if m, err := l.Module(item.Name); err != nil || !m.SourceRestricted || m.Hash != item.Hash || m.Origin.Kind != "local" {
		t.Fatal(m, err)
	}
	if len(first.Claims) != 1 || first.Claims[0] != "cursor" || first.Revisions[0].Added || first.Revisions[0].Origin.Kind != "local" || len(first.Aliases) != 0 {
		t.Fatal(first)
	}
	repeat, err := l.ReviewRegistration(src, selection(t, l, src), nil)
	if err != nil || len(repeat.Claims) != 0 || repeat.NextRegistryRevision != repeat.RegistryRevision {
		t.Fatal(repeat, err)
	}
	if _, err := l.Register(t.Context(), src, selection(t, l, src), nil, first.Key, t.Context().Err); !errors.Is(err, ErrStaleReview) {
		t.Fatal(err)
	}
}

func TestRestoringFollowedAliasNeedsReview(t *testing.T) {
	l := newRegistryLoader(t)
	first := storeModule(t, l, sampleModule)
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DeleteTag(first.Name, first.Tag, false, t.Context().Err); err != nil {
		t.Fatal(err)
	}
	binding := Binding{ID: "sleeping", Selector: first.Name + ":" + first.Tag, Hash: first.Hash}
	request := Upload{Bindings: []Binding{binding}}
	if _, err := l.Store(t.Context(), []byte(sampleModule), request); !errors.Is(err, ErrStaleReview) {
		t.Fatal("restored same followed target without review", err)
	}
	code := []byte(sampleModule + "// changed")
	if _, err := l.Store(t.Context(), code, request); !errors.Is(err, ErrStaleReview) {
		t.Fatal("revived alias without review", err)
	}
	reg, err := l.RegistrySnapshot()
	if err != nil || len(reg[first.Name].Hashes) != 1 || reg[first.Name].Tags[first.Tag] != "" {
		t.Fatal("unreviewed mutation", reg, err)
	}
	result := reviewedUpload(t, l, code, request)
	reg, err = l.RegistrySnapshot()
	if err != nil || reg[first.Name].Tags[first.Tag] != result.Hash || reg[first.Name].Tags["latest"] != first.Hash {
		t.Fatal(reg, err)
	}
}

func TestLostSourceLeaseAfterFilesStagedDoesNotPublishManifest(t *testing.T) {
	l := newRegistryLoader(t)
	first := storeModule(t, l, sampleModule)
	item := sourceRevision("cursor", "first", "latest", "first")
	src := syntheticSource(item)
	request := selection(t, l, src)
	plan, err := l.ReviewRegistration(src, request, nil)
	if err != nil {
		t.Fatal(err)
	}
	lost := errors.New("source lease lost")
	_, err = l.Register(t.Context(), src, request, nil, plan.Key, func() error {
		if _, err := os.Stat(filepath.Join(l.Root(), revisionPath(item.Name, item.Hash))); err != nil {
			t.Fatalf("expected staged source: %v", err)
		}
		return lost
	})
	if !errors.Is(err, lost) {
		t.Fatal(err)
	}
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Get(item.Name); !errors.Is(err, ErrModuleNotFound) {
		t.Fatal(err)
	}
	if got, err := l.Get(first.Name); err != nil || got.Hash != first.Hash {
		t.Fatal(err)
	}
	reviewedInstall(t, l, src, request)
}

func TestRegistrationNeverRestoresVisibleFilesBeforeCommit(t *testing.T) {
	l := newRegistryLoader(t)
	old := sourceRevision("view", "first", "latest", "first")
	src := syntheticSource(old)
	reviewedInstall(t, l, src, selection(t, l, src))
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(l.Root(), revisionPath(old.Name, old.Hash))
	if err := os.Rename(file, file+".saved"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Read(old.Name, true); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	next := sourceRevision("additional", "new", "latest")
	src.Revisions = append(src.Revisions, next)
	request := selection(t, l, src)
	plan, err := l.ReviewRegistration(src, request, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = l.Register(t.Context(), src, request, nil, plan.Key, func() error { return errors.New("review expired") })
	if err == nil || !strings.Contains(err.Error(), "registered script missing") {
		t.Fatal(err)
	}
	if _, err := l.Store(t.Context(), old.Body, Upload{}); err == nil {
		t.Fatal("unreviewed repair of visible file")
	}
	if _, err := l.Read(old.Name, true); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old pin restored during failed staging", err)
	}
	if reg, err := l.RegistrySnapshot(); err != nil || reg.Revision() != request.RegistryRevision {
		t.Fatal("unexpected manifest", err)
	}
}

func TestFixedContractSurvivesReloadAndAnotherPublisherDeclaration(t *testing.T) {
	l := newRegistryLoader(t)
	old := sourceRevision("price-editor", "one", "latest", "one")
	newer := sourceRevision("price-editor", "two", "two")
	newer.Contract = 2
	source := syntheticSource(old, newer)
	reviewedInstall(t, l, source, selection(t, l, source))
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, rev := range source.Revisions {
		actual, err := l.Get(rev.Name + "@" + rev.Hash)
		if err != nil || actual.Contract != rev.Contract {
			t.Fatal(rev.Tag, actual, err)
		}
		upload, err := l.Store(t.Context(), rev.Body, Upload{Preview: true})
		if err != nil || upload.Module.Contract != rev.Contract {
			t.Fatal("upload rebound script API", rev.Tag, err)
		}
	}
	before, err := l.RegistrySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	source.Revisions[0].Contract = 2
	offers := before.Offers(source)
	if offers[0].Compatible || offers[0].RegisteredContract != 1 || !offers[0].Registered || !offers[1].Compatible || offers[1].RegisteredContract != 2 {
		t.Fatal(offers)
	}
	if _, err := l.ReviewRegistration(source, selection(t, l, source), nil); !errors.Is(err, ErrContractChanged) {
		t.Fatal("changed the API of an existing pin", err)
	}
	after, err := l.RegistrySnapshot()
	if err != nil || after.Revision() != before.Revision() {
		t.Fatal(after, err)
	}
}

func TestRefreshRejectsDifferentSupportedContractForLoadedBytes(t *testing.T) {
	l := newRegistryLoader(t)
	upload := storeModule(t, l, sampleModule)
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	reg, err := l.RegistrySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	entry := reg[upload.Name]
	loc := entry.Hashes[upload.Hash]
	if loc.Contract != 2 {
		t.Fatal(loc)
	}
	loc.Contract = 1
	entry.Hashes[upload.Hash] = loc
	data, err := json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.Root(), "registry.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.Refresh(t.Context()); !errors.Is(err, ErrContractChanged) {
		t.Fatal("changed the API for an active pin", err)
	}
	active, err := l.Get(upload.Name)
	if err != nil || active.Hash != upload.Hash || active.Contract != 2 {
		t.Fatal("discarded active script API", active, err)
	}
}
