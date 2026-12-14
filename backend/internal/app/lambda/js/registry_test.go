package js

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	json "github.com/goccy/go-json"
)

func newRegistryLoader(t *testing.T) *Loader {
	t.Helper()
	l, err := NewLoader(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func storeModule(t *testing.T, l *Loader, source string) ModuleResolution {
	t.Helper()
	res, err := l.Store(t.Context(), []byte(source), Upload{})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestRegistryAliasCaseAndDeletingLatest(t *testing.T) {
	l := newRegistryLoader(t)
	first := storeModule(t, l, sampleModule)
	second := reviewedUpload(t, l, []byte(strings.ReplaceAll(sampleModule, "v1.0.0", "v2.0.0")), Upload{MoveLatest: true})
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := l.AssignTag("noop", "Channel", first.Hash, TagReview{Verify: t.Context().Err}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.AssignTag("noop", "channel", second.Hash, TagReview{Verify: t.Context().Err}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ selector, hash string }{{"noop:Channel", first.Hash}, {"noop:channel", second.Hash}} {
		got, err := l.ResolveReference(tc.selector)
		if err != nil || got.Hash != tc.hash {
			t.Errorf("%s returned %s instead of %s: %v", tc.selector, got.Hash, tc.hash, err)
		}
	}
	if err := l.Delete("noop@"+second.Hash, t.Context().Err); err != nil {
		t.Fatal(err)
	}
	reg, err := l.RegistrySnapshot()
	if err != nil || reg["noop"].Tags["latest"] != first.Hash {
		t.Fatalf("latest became unreachable: %+v %v", reg, err)
	}
	if _, err := l.Get(second.Hash); err == nil {
		t.Fatal("deleted revision still resolves")
	}
	if got, err := l.Get("noop"); err != nil || got.Hash != first.Hash {
		t.Fatalf("active selection did not change: %+v %v", got, err)
	}
}

func TestInvalidManifestDoesNotReplaceCurrentCatalog(t *testing.T) {
	l := newRegistryLoader(t)
	first := storeModule(t, l, sampleModule)
	other := storeModule(t, l, strings.ReplaceAll(sampleModule, "noop", "other"))
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	reg, err := l.RegistrySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	reg["noop"].Tags["another"] = other.Hash
	data, err := json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]byte{data, []byte("null"), {}, []byte(`{"noop":{"tags":{},"hashes":{}}}`)} {
		if err := os.WriteFile(filepath.Join(l.Root(), "registry.json"), invalid, 0600); err != nil {
			t.Fatal(err)
		}
		if err := l.Refresh(t.Context()); err == nil {
			t.Error("accepted a malformed manifest")
		}
		if _, err := l.ResolveReference("noop:another"); err == nil {
			t.Error("cross-strategy alias resolved")
		}
		if got, err := l.ResolveReference("noop"); err != nil || got.Hash != first.Hash {
			t.Fatalf("last valid catalog lost: %v", err)
		}
	}
}

func TestRegistryRefusesAmbiguousSelectorAndChangedContents(t *testing.T) {
	l := newRegistryLoader(t)
	res := storeModule(t, l, sampleModule)
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, selector := range []string{"noop@", "noop:", "noop@bad", "noop:tag:extra"} {
		if _, err := l.ResolveReference(selector); err == nil {
			t.Errorf("ambiguous selector %q resolved", selector)
		}
		if err := l.Delete(selector, t.Context().Err); err == nil {
			t.Fatalf("ambiguous selector %q deleted a strategy", selector)
		}
	}
	if err := os.WriteFile(filepath.Join(l.Root(), res.Module.Path), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Read("noop", false); err == nil {
		t.Error("served bytes not matching the revision digest")
	}
	if _, err := l.Store(t.Context(), []byte(sampleModule), Upload{}); err == nil {
		t.Error("reused an invalid existing revision")
	}
}

func TestConcurrentUploadsDoNotLoseRegistryEntries(t *testing.T) {
	l := newRegistryLoader(t)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 12 {
		wg.Go(func() {
			<-start
			source := strings.ReplaceAll(sampleModule, "noop", fmt.Sprintf("demo-%02d", i))
			if _, err := l.Store(t.Context(), []byte(source), Upload{}); err != nil {
				t.Errorf("store %d: %v", i, err)
			}
		})
	}
	close(start)
	wg.Wait()
	if err := l.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := len(l.List()); got != 12 {
		t.Errorf("only %d strategies after 12 independent uploads", got)
	}
}

func TestInvalidModuleExportsReturnDiagnostics(t *testing.T) {
	l := newRegistryLoader(t)
	for _, source := range []string{
		strings.Replace(sampleModule, `tag: "v1.0.0",`, "", 1),
		strings.Replace(sampleModule, `create: function()`, `missing: function()`, 1),
	} {
		_, err := l.Store(t.Context(), []byte(source), Upload{})
		if diag, ok := AsDiagnosticError(err); !ok || len(diag.Diagnostics()) == 0 {
			t.Errorf("expected actionable diagnostics, got %v", err)
		}
	}
}

func TestUpdateSelectorMustMatchSource(t *testing.T) {
	l := newRegistryLoader(t)
	first := storeModule(t, l, sampleModule)
	for _, selector := range []string{"missing", "noop:missing", "noop@" + first.Hash} {
		if _, err := l.Store(t.Context(), []byte(strings.ReplaceAll(sampleModule, "noop", "renamed")), Upload{Target: selector}); err == nil {
			t.Errorf("renamed or unknown update target %q accepted", selector)
		}
	}
	reg, err := l.RegistrySnapshot()
	if err != nil || len(reg) != 1 || reg["noop"].Tags["latest"] != first.Hash {
		t.Fatalf("invalid update changed manifest: %+v %v", reg, err)
	}
}

func TestLoaderKeepsLastGoodCatalogWhenManifestGoesMissing(t *testing.T) {
	l := newRegistryLoader(t)
	first := storeModule(t, l, sampleModule)
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(l.Root(), "registry.json"), filepath.Join(l.Root(), "aside.json")); err != nil {
		t.Fatal(err)
	}
	if err := l.Refresh(t.Context()); err == nil {
		t.Fatal("missing registry discarded catalog")
	}
	got, err := l.Get("noop")
	if err != nil || got.Hash != first.Hash {
		t.Fatalf("lost active selection: %v", err)
	}
}

func TestReuploadPreservesRecordedVersion(t *testing.T) {
	l := newRegistryLoader(t)
	first := storeModule(t, l, sampleModule)
	reg, err := l.RegistrySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	loc := reg[first.Name].Hashes[first.Hash]
	loc.Tag = "published"
	reg[first.Name].Hashes[first.Hash] = loc
	if err := l.commit(reg); err != nil {
		t.Fatal(err)
	}
	repeat := storeModule(t, l, sampleModule)
	if repeat.Tag != loc.Tag || repeat.Module.Tag != loc.Tag {
		t.Errorf("changed version of an existing pin: %s", repeat.Tag)
	}
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	recovered, err := l.ResolveReference(first.Name + "@" + first.Hash)
	if err != nil || recovered.Tag != loc.Tag {
		t.Fatalf("persisted pin no longer matches: %s: %v", recovered.Tag, err)
	}
}

func TestRejectInvalidMetadataDefaultsBeforeStaging(t *testing.T) {
	l := newRegistryLoader(t)
	for _, config := range []string{
		`[{name:"limit",type:"float",default:NaN}]`,
		`[{name:"settings",type:"json",default:{v:Infinity}}]`,
		`[{name:"flag",type:"bool"},{name:"flag",type:"string"}]`,
		`[{name:"__proto__",type:"string"}]`,
		`[{name:"dry_run",type:"bool",default:false}]`,
	} {
		source := strings.Replace(sampleModule, "config: []", "config: "+config, 1)
		_, err := l.Store(t.Context(), []byte(source), Upload{})
		if _, ok := AsDiagnosticError(err); !ok {
			t.Errorf("missing diagnostic for %s: %v", config, err)
		}
	}
}

func TestStagedRegistryCannotRetargetActiveMutations(t *testing.T) {
	l := newRegistryLoader(t)
	first := storeModule(t, l, sampleModule)
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	next := storeModule(t, l, sampleModule+"\n// different source, same version")
	if next.Hash == first.Hash {
		t.Fatal("missing staged revision")
	}
	before, err := l.RegistrySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	assertStale := func(err error) {
		t.Helper()
		if !errors.Is(err, ErrStaleReview) {
			t.Fatalf("expected a stale review, got %v", err)
		}
		after, err := l.RegistrySnapshot()
		if err != nil || !reflect.DeepEqual(before, after) {
			t.Fatal("staged manifest changed", err)
		}
	}
	_, err = l.DeleteTag(first.Name, first.Tag, true, t.Context().Err)
	assertStale(err)
	_, err = l.AssignTag(first.Name, "latest", first.Hash, TagReview{Verify: t.Context().Err})
	assertStale(err)
	assertStale(l.Delete(first.Name+"@"+first.Hash, t.Context().Err))
	assertStale(l.Delete(first.Name, t.Context().Err))
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DeleteTag(first.Name, first.Tag, true, t.Context().Err); err != nil {
		t.Fatal(err)
	}
	if err := l.Delete(first.Name+"@"+first.Hash, t.Context().Err); err != nil {
		t.Fatal(err)
	}
}

func TestAmbiguousDigestTagCannotEnterARegistry(t *testing.T) {
	loader := newRegistryLoader(t)
	ctx := t.Context()
	valid := strings.ReplaceAll(sampleModule, "noop", "sha256")
	entry := storeModule(t, loader, valid)
	tag := strings.Repeat("aB", 32)
	src := strings.ReplaceAll(valid, "v1.0.0", tag)
	for _, preview := range []bool{true, false} {
		if _, err := loader.Store(ctx, []byte(src), Upload{Preview: preview}); err == nil {
			t.Error("accepted a hash-like alias", preview)
		}
	}
	reg, err := loader.RegistrySnapshot()
	if err != nil || len(reg["sha256"].Hashes) != 1 {
		t.Fatal("bad alias wrote registry", err)
	}
	reg["sha256"].Tags[tag] = entry.Hash
	if err := reg.validate(); err == nil {
		t.Fatal("malformed external manifest accepted")
	}
	delete(reg["sha256"].Tags, tag)
	location := reg["sha256"].Hashes[entry.Hash]
	location.Tag = tag
	reg["sha256"].Hashes[entry.Hash] = location
	if err := reg.validate(); err == nil {
		t.Fatal("malformed version accepted")
	}
}

func TestCatalogReloadChecksTheExactManifestItCompiles(t *testing.T) {
	l := newRegistryLoader(t)
	ctx := t.Context()
	first := storeModule(t, l, sampleModule)
	if err := l.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	next := reviewedUpload(t, l, []byte(strings.ReplaceAll(sampleModule, "v1.0.0", "v2.0.0")), Upload{MoveLatest: true})
	staged, err := l.RegistrySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	review := staged.Revision()
	for range 10 {
		if staged.Revision() != review {
			t.Fatal("unstable review key")
		}
	}
	// A second local editor moves latest after the console's last GET.
	staged[first.Name].Tags["latest"] = first.Hash
	if err := l.commit(staged); err != nil {
		t.Fatal(err)
	}
	if err := l.RefreshCatalog(ctx, review, t.Context().Err); !errors.Is(err, ErrRegistryChanged) {
		t.Fatal("unreviewed registry published", err)
	}
	if _, err := l.ResolveReference(next.Hash); !errors.Is(err, ErrModuleNotFound) {
		t.Fatal("stale refresh activated staged code", err)
	}
	if err := l.RefreshCatalog(ctx, staged.Revision(), t.Context().Err); err != nil {
		t.Fatal(err)
	}
	assigned, err := l.AssignTag(first.Name, "latest", next.Hash, TagReview{Verify: t.Context().Err})
	if err != nil || assigned.Previous != first.Hash || assigned.Revision != review {
		t.Fatal(assigned, err)
	}
	if err := l.commit(staged); err != nil {
		t.Fatal(err)
	}
	if err := l.RefreshCatalog(ctx, assigned.Revision, t.Context().Err); !errors.Is(err, ErrRegistryChanged) {
		t.Fatal("tag refresh followed an unrelated edit", err)
	}
	if current, err := l.ResolveReference(first.Name); err != nil || current.Hash != next.Hash {
		t.Fatal(current.Hash, err)
	}
}

func TestAmbiguousManifestCannotActivateOrRewriteStagedCode(t *testing.T) {
	for name, change := range map[string][2]string{
		"invalid escape":            {`"latest":`, `"l\uZZ61test":`},
		"surrogate":                 {`"latest":`, `"\uD800":"PREVIOUS", "latest":`},
		"module":                    {`"noop":`, `"noop":{}, "no\u006fp":`},
		"alias":                     {`"latest":`, `"lat\u0065st":"PREVIOUS", "latest":`},
		"case":                      {`"hashes":`, `"Hashes":`},
		"unknown entry property":    {`"tags":`, `"revisions":{}, "tags":`},
		"unknown location property": {`"path":`, `"src":"alternate.js", "path":`},
		"non-UTF-8 tag":             {`"latest":`, "\"\xff\":\"PREVIOUS\",\"latest\":"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newRegistryLoader(t)
			before := storeModule(t, l, sampleModule)
			if err := l.Refresh(t.Context()); err != nil {
				t.Fatal(err)
			}
			staged := reviewedUpload(t, l, []byte(strings.ReplaceAll(sampleModule, "v1.0.0", "v2.0.0")), Upload{MoveLatest: true})
			path := filepath.Join(l.Root(), "registry.json")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			replacement := strings.ReplaceAll(change[1], "PREVIOUS", before.Hash)
			bad := strings.Replace(string(data), change[0], replacement, 1)
			if bad == string(data) {
				t.Fatal("fixture did not change")
			}
			if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
				t.Fatal(err)
			}
			if err := l.Refresh(t.Context()); err == nil {
				t.Error("ambiguous manifest accepted")
			}
			if got, err := l.ResolveReference(before.Name); err != nil || got.Hash != before.Hash {
				t.Errorf("last good catalog replaced by staged code: %s %v", got.Hash, err)
			}
			if _, err := l.AssignTag(before.Name, "latest", staged.Hash, TagReview{Verify: t.Context().Err}); err == nil {
				t.Error("overwrote an invalid manifest")
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != bad {
				t.Fatal("changed the original manifest", err)
			}
		})
	}
}

func TestRegistryBootstrapOnlyInitializesEmptyData(t *testing.T) {
	for _, name := range []string{"existing.js", ".git", "marketplace.json"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("existing"), 0600); err != nil {
			t.Fatal(err)
		}
		l, err := NewLoader(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Initialize(nil); err == nil {
			t.Fatal("overwrote a nonempty root", name)
		}
		if _, err := os.Stat(filepath.Join(dir, "registry.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if name == "existing.js" {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, "registry.json"), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := l.Refresh(t.Context()); err == nil {
			t.Fatal("read an external repository as local data")
		}
		if _, err := l.Store(t.Context(), []byte(sampleModule), Upload{}); err == nil {
			t.Fatal("wrote an external repository")
		}
	}
	dir := filepath.Join(t.TempDir(), "data", "strategies")
	l, err := NewLoader(dir)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := l.Initialize(nil); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(filepath.Join(dir, "registry.json")); err != nil || strings.TrimSpace(string(data)) != "{}" {
			t.Fatal(string(data), err)
		}
		if err := l.Refresh(t.Context()); err != nil || len(l.List()) != 0 {
			t.Fatal(l.List(), err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "registry.json"), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.Initialize(nil); err != nil {
		t.Fatal(err)
	}
	if err := l.Refresh(t.Context()); err == nil {
		t.Fatal("corrupt manifest silently reset")
	}
}

func TestUploadCannotTrimStrategyIdentityBeforeValidation(t *testing.T) {
	l := newRegistryLoader(t)
	m := storeModule(t, l, sampleModule)
	for _, change := range [][2]string{{"v1.0.0", "v1.0.0\\u0085"}, {"noop", "\\u0085noop"}, {"v1.0.0", "v1.0.0 "}} {
		bad := strings.Replace(sampleModule, change[0], change[1], 1)
		for _, preview := range []bool{true, false} {
			if _, err := l.Store(t.Context(), []byte(bad), Upload{Preview: preview}); err == nil {
				t.Errorf("accepted changed identity %q during preview=%t", change, preview)
			}
		}
	}
	reg, err := l.RegistrySnapshot()
	if err != nil || len(reg[m.Name].Hashes) != 1 || reg[m.Name].Tags["latest"] != m.Hash {
		t.Fatal("invalid source moved the reviewed version", err)
	}
}

func TestInvalidSourceEncodingCannotBeRegistered(t *testing.T) {
	l := newRegistryLoader(t)
	if _, err := l.Store(t.Context(), []byte("//\xff\n"+sampleModule), Upload{}); err == nil {
		t.Fatal("non-round-trippable source accepted")
	}
	if _, err := os.Stat(filepath.Join(l.Root(), "registry.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid source modified registry", err)
	}
}

func TestAliasChangesNeverTrimOrRepairTheReviewedTag(t *testing.T) {
	l := newRegistryLoader(t)
	m := storeModule(t, l, sampleModule)
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := l.AssignTag("noop", "稳定", m.Hash, TagReview{Verify: t.Context().Err}); err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"latest\u0085", "\ufefflatest", "latest ", "\xff", " \u7a33\u5b9a", "\u7a33\u5b9a\u0085"} {
		if _, err := ParseSelector("noop:" + tag); err == nil {
			t.Error("selector normalized", tag)
		}
		if _, err := l.AssignTag("noop", tag, m.Hash, TagReview{Verify: t.Context().Err}); err == nil {
			t.Error("alias normalized", tag)
		}
		if _, err := l.DeleteTag("noop", tag, true, t.Context().Err); err == nil {
			t.Error("deleted a different tag", tag)
		}
	}
	reg, err := l.RegistrySnapshot()
	if err != nil || reg["noop"].Tags["稳定"] != m.Hash || len(reg["noop"].Tags) != 3 {
		t.Fatal(reg, err)
	}
}

func TestRegistryAndRevisionFilesMustNotResolveThroughLinks(t *testing.T) {
	for _, name := range []string{"registry.json", "strategy", "revision", "source"} {
		t.Run(name, func(t *testing.T) {
			l := newRegistryLoader(t)
			m := storeModule(t, l, sampleModule)
			relative := m.Module.Path
			switch name {
			case "registry.json":
				relative = name
			case "strategy":
				relative = m.Name
			case "revision":
				relative = filepath.Dir(relative)
			}
			target := filepath.Join(l.Root(), relative)
			if err := os.Rename(target, target+".other"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Base(target)+".other", target); err != nil {
				t.Fatal(err)
			}
			if err := l.Refresh(t.Context()); err == nil {
				t.Error("loaded through link")
			}
			if _, err := l.Store(t.Context(), []byte(sampleModule), Upload{}); err == nil {
				t.Error("rewrote linked registry or revision")
			}
			if _, err := os.Readlink(target); err != nil {
				t.Fatal("link replaced", err)
			}
		})
	}
}

func TestAllRegistryWritersRecheckOwnershipDuringHandoff(t *testing.T) {
	dir := t.TempDir()
	l, err := NewLoader(dir)
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewLoader(dir)
	if err != nil {
		t.Fatal(err)
	}
	lost := errors.New("old writer")
	active := true
	check := func() error {
		if !active {
			return lost
		}
		return nil
	}
	if err := l.Initialize(check); err != nil {
		t.Fatal(err)
	}
	pin := storeModule(t, l, sampleModule)
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	release, err := l.lockDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Initialize(nil); err == nil {
		t.Fatal("replacement process observed in-progress cleanup")
	}
	release()
	if err := other.Initialize(nil); err != nil {
		t.Fatal(err)
	}
	if err := other.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	active = false
	before, err := other.RegistrySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Store(t.Context(), []byte(sampleModule+"// changed"), Upload{}); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	if _, err := l.AssignTag(pin.Name, "move", pin.Hash, TagReview{Verify: t.Context().Err}); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	if _, err := l.DeleteTag(pin.Name, pin.Tag, false, t.Context().Err); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	if err := l.Delete(pin.Name, t.Context().Err); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	if _, err := other.AssignTag(pin.Name, "fresh", pin.Hash, TagReview{Verify: t.Context().Err}); err != nil {
		t.Fatal(err)
	}
	if err := l.commitChecked(before, before.Revision(), nil); !errors.Is(err, ErrStaleReview) {
		t.Fatal("old manifest restored", err)
	}
	if data, err := other.Read(pin.Name+":fresh", false); err != nil || string(data) != sampleModule {
		t.Fatal("old writer removed committed files", err)
	}
}

func TestReservedModuleNamesCannotPoisonTheDirectory(t *testing.T) {
	for _, name := range []string{"marketplace.json", ".git", "registry.json", "MARKETPLACE.JSON"} {
		l := newRegistryLoader(t)
		if err := l.Initialize(nil); err != nil {
			t.Fatal(err)
		}
		bad := []byte(strings.ReplaceAll(sampleModule, "noop", name))
		for _, preview := range []bool{false, true} {
			if _, err := l.Store(t.Context(), bad, Upload{Preview: preview}); err == nil {
				t.Fatal(name)
			}
		}
		if entries, err := os.ReadDir(l.Root()); err != nil || len(entries) != 1 || entries[0].Name() != "registry.json" {
			t.Fatal(name, entries, err)
		}
		storeModule(t, l, sampleModule)
		if err := l.Refresh(t.Context()); err != nil {
			t.Fatal(name, err)
		}
	}
}

func TestRegistryRechecksControlBeforePublication(t *testing.T) {
	l := newRegistryLoader(t)
	pin := storeModule(t, l, sampleModule)
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	before, err := l.RegistrySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	changed := errors.New("changed control")
	verify := func() error { return changed }
	if _, err := l.AssignTag(pin.Name, "beta", pin.Hash, TagReview{Verify: verify}); !errors.Is(err, changed) {
		t.Fatal(err)
	}
	if _, err := l.DeleteTag(pin.Name, pin.Tag, false, verify); !errors.Is(err, changed) {
		t.Fatal(err)
	}
	if err := l.Delete(pin.Name, verify); !errors.Is(err, changed) {
		t.Fatal(err)
	}
	if _, err := l.Store(t.Context(), []byte(sampleModule+"// alternate"), Upload{Verify: verify}); !errors.Is(err, changed) {
		t.Fatal(err)
	}
	if after, err := l.RegistrySnapshot(); err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("applied stale control", after, err)
	}
	next := storeModule(t, l, strings.ReplaceAll(sampleModule, "noop", "new-probe"))
	if err := l.RefreshCatalog(t.Context(), "", verify); !errors.Is(err, changed) {
		t.Fatal(err)
	}
	if _, err := l.Get(next.Name); !errors.Is(err, ErrModuleNotFound) {
		t.Fatal("published expired refresh", err)
	}
}

func TestDeleteReportsAllPendingCleanupWithoutUndoingPublishedRemoval(t *testing.T) {
	l := newRegistryLoader(t)
	first := storeModule(t, l, sampleModule)
	second := storeModule(t, l, strings.ReplaceAll(sampleModule, "v1.0.0", "v2.0.0"))
	third := storeModule(t, l, strings.ReplaceAll(sampleModule, "v1.0.0", "v3.0.0"))
	other := storeModule(t, l, strings.ReplaceAll(sampleModule, "noop", "separate"))
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	file := func(version ModuleResolution) string {
		return filepath.Join(l.root, revisionPath(version.Name, version.Hash))
	}
	err := l.Delete("noop", func() error {
		// In the interval after validation, replace one path with a
		// nonempty directory and change another file's contents. This
		// fails deterministically even under a privileged test runner.
		moved := file(first) + ".saved"
		if err := os.Rename(file(first), moved); err != nil {
			return err
		}
		if err := os.Mkdir(file(first), 0o700); err != nil {
			return err
		}
		if err := os.Rename(moved, filepath.Join(file(first), "original")); err != nil {
			return err
		}
		return os.WriteFile(file(second), []byte("different bytes"), 0o600)
	})
	if err == nil {
		t.Fatal("cleanup failure reported as a complete deletion")
	}
	var pending *RevisionCleanupError
	want := []string{first.Hash, second.Hash}
	slices.Sort(want)
	if !errors.As(err, &pending) || pending.Selector != "noop" || !slices.Equal(pending.RemainingHashes, want) || errors.Unwrap(pending) == nil {
		t.Fatalf("incomplete cleanup not identified: %+v", err)
	}
	reg, readErr := l.RegistrySnapshot()
	if readErr != nil || len(reg) != 1 || reg[other.Name].Tags["latest"] != other.Hash {
		t.Fatalf("manifest removal: %v %v", reg, readErr)
	}
	if _, err := os.Stat(file(third)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("other eligible revision was not cleaned: %v", err)
	}
	if b, err := os.ReadFile(file(second)); err != nil || string(b) != "different bytes" {
		t.Errorf("changed file was removed: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(file(first), "original")); err != nil || string(b) != sampleModule {
		t.Errorf("original missing: %v", err)
	}
	restored, initErr := NewLoader(l.root)
	if initErr != nil {
		t.Fatal(initErr)
	}
	if err := restored.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, loader := range []*Loader{l, restored} {
		if _, err := loader.Get("noop"); err == nil {
			t.Fatal("deleted module is active")
		}
		if res, err := loader.Get(other.Name); err != nil || res.Hash != other.Hash {
			t.Fatalf("unrelated revision lost: %v %v", res, err)
		}
	}
}

func TestRemovalPreviewUsesTheSameSuccessorAsPublication(t *testing.T) {
	l := newRegistryLoader(t)
	first := storeModule(t, l, sampleModule)
	third := storeModule(t, l, strings.ReplaceAll(sampleModule, "v1.0.0", "v3.0.0"))
	second := storeModule(t, l, strings.ReplaceAll(sampleModule, "v1.0.0", "v2.0.0"))
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	preview := func(want string) {
		t.Helper()
		summary, err := l.Module("noop@" + third.Hash)
		if err != nil {
			t.Fatal(err)
		}
		if summary.LatestReplacementHash != want {
			t.Fatalf("expected replacement %q got %q", want, summary.LatestReplacementHash)
		}
	}
	preview(second.Hash)
	for _, alias := range []struct{ name, hash string }{{"Earliest", third.Hash}, {"A0", first.Hash}} {
		if _, err := l.AssignTag("noop", alias.name, alias.hash, TagReview{Verify: t.Context().Err}); err != nil {
			t.Fatal(err)
		}
	}
	preview(third.Hash)
	if err := l.Delete("noop:latest", t.Context().Err); err != nil {
		t.Fatal(err)
	}
	if got, err := l.Get("noop"); err != nil || got.Hash != third.Hash {
		t.Fatalf("predicted replacement not loaded: %v %v", got, err)
	}
	preview(second.Hash)
	if err := l.Delete("noop@"+second.Hash, t.Context().Err); err != nil {
		t.Fatal(err)
	}
	preview("")
}

func TestRemovalChoosesFirstDigestWhenOnlyUnlabelledRevisionsRemain(t *testing.T) {
	l := newRegistryLoader(t)
	first := storeModule(t, l, sampleModule)
	b := storeModule(t, l, sampleModule+"// alternate b")
	c := storeModule(t, l, sampleModule+"// alternate c")
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := l.Delete("noop@"+first.Hash, t.Context().Err); err != nil {
		t.Fatal(err)
	}
	got, err := l.Get("noop")
	if err != nil || got.Hash != min(b.Hash, c.Hash) {
		t.Fatalf("unlabelled replacement: %+v %v", got, err)
	}
}
