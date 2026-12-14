package js

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/coachpo/meltica/internal/domain/marketplace"
	"github.com/coachpo/meltica/internal/infra/jsondoc"
	json "github.com/goccy/go-json"
)

// RegistrySnapshot captures the current registry manifest for audit and tooling exports.
type RegistrySnapshot map[string]RegistryEntry

// Revision identifies the reviewed aliases and immutable source paths,
// independent of whitespace or object order in the manifest file.
func (reg RegistrySnapshot) Revision() string {
	// Registry keys and leaves are strings; encoding cannot fail.
	data, _ := json.Marshal(reg)
	return sourceHash(data)
}

// ErrRegistryChanged means the approved manifest is no longer the
// manifest the loader would compile.
var ErrRegistryChanged = errors.New("strategy registry changed; review this refresh again")

// RegistryEntry describes the tags and hashes available for a module.
type RegistryEntry struct {
	Owner  *marketplace.Origin         `json:"owner,omitempty"`
	Tags   map[string]string           `json:"tags"`
	Hashes map[string]RegistryLocation `json:"hashes"`
}

// RegistryLocation records the origin of a module revision inside the registry.
type RegistryLocation struct {
	Origin   marketplace.Origin `json:"origin"`
	Contract int32              `json:"contract"`
	Tag      string             `json:"tag"`
	Path     string             `json:"path"`
}

// Selector distinguishes a floating name, an alias and a content pin.
type Selector struct{ Name, Tag, Hash string }

func (s Selector) String() string {
	if s.Hash != "" {
		if s.Name == "" {
			return s.Hash
		}
		return s.Name + "@" + s.Hash
	}
	if s.Tag != "" {
		return s.Name + ":" + s.Tag
	}
	return s.Name
}

// ParseSelector rejects ambiguous forms rather than widening an invalid
// revision selector into a whole-strategy operation.
func ParseSelector(raw string) (Selector, error) {
	var ref Selector
	if isHashIdentifier(raw) {
		ref.Hash = normalizeHash(raw)
		return ref, nil
	}
	name, hash, pinned := strings.Cut(raw, "@")
	if pinned {
		if !isHashIdentifier(hash) {
			return ref, fmt.Errorf("invalid strategy hash %q", hash)
		}
		ref.Hash = normalizeHash(hash)
	} else if base, tag, tagged := strings.Cut(raw, ":"); tagged {
		if !validSegment(tag) {
			return ref, fmt.Errorf("invalid strategy tag %q", tag)
		}
		name, ref.Tag = base, tag
	}
	if !validSegment(name) {
		return ref, fmt.Errorf("invalid strategy name %q", name)
	}
	ref.Name = strings.ToLower(name)
	return ref, nil
}

func validSegment(s string) bool {
	// ECMAScript trims the byte-order mark and Go trims U+0085.
	// Reject both at boundaries so an alias is identical in each runtime.
	return s != "" && s != "__proto__" && s != "." && utf8.ValidString(s) &&
		strings.TrimSpace(s) == s && strings.Trim(s, "\ufeff") == s &&
		!strings.Contains(s, "..") && !strings.ContainsAny(s, "\\/:@\x00")
}

// Module names double as top-level data directories. Reject collisions
// before creating a directory that would prevent even a future restart.
func validName(name string) bool {
	return validSegment(name) && strings.ToLower(name) == name && !isHashIdentifier(name) &&
		name != ".git" && name != "registry.json" && name != marketplace.Index
}

// A named alias must round trip through the selector grammar. In
// particular, sha256:<64 hex digits> always denotes a bare content pin.
func validAlias(name, tag string) bool {
	return validSegment(tag) && !isHashIdentifier(name+":"+tag)
}

func sourceHash(data []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(data)) }

func revisionPath(name, hash string) string {
	return name + "/" + strings.TrimPrefix(hash, "sha256:") + "/" + name + ".js"
}

func newEntry() RegistryEntry {
	return RegistryEntry{Owner: nil, Tags: make(map[string]string), Hashes: make(map[string]RegistryLocation)}
}

func (reg RegistrySnapshot) validate() error {
	if reg == nil {
		return fmt.Errorf("registry must be an object")
	}
	seen := make(map[string]bool)
	for name, entry := range reg {
		if !validName(name) {
			return fmt.Errorf("invalid registry name %q", name)
		}
		if entry.Owner != nil {
			if !entry.Owner.ValidGit() {
				return fmt.Errorf("invalid publisher for %s", name)
			}
			// The name remains bound even if the last installed hash was retired.
			if entry.Hashes != nil && entry.Tags != nil && len(entry.Hashes) == 0 && len(entry.Tags) == 0 {
				continue
			}
		}
		if len(entry.Hashes) == 0 || entry.Tags["latest"] == "" {
			return fmt.Errorf("registry %s requires revisions and latest", name)
		}
		for tag, hash := range entry.Tags {
			if _, ok := entry.Hashes[hash]; !ok || !validAlias(name, tag) {
				return fmt.Errorf("invalid alias %s:%s for %s", name, tag, hash)
			}
		}
		for hash, loc := range entry.Hashes {
			if !marketplace.Supports(loc.Contract) {
				return fmt.Errorf("%w: %s@%s requires %d", ErrContract, name, hash, loc.Contract)
			}
			if loc.Origin != marketplace.Local() && (!loc.Origin.ValidGit() || entry.Owner == nil || !loc.Origin.SamePublisher(*entry.Owner)) {
				return fmt.Errorf("invalid origin for %s@%s", name, hash)
			}
			if seen[hash] || !isHashIdentifier(hash) || normalizeHash(hash) != hash || !validAlias(name, loc.Tag) || loc.Path != revisionPath(name, hash) {
				return fmt.Errorf("invalid registry revision %s@%s", name, hash)
			}
			seen[hash] = true
		}
	}
	return nil
}

// The PostgreSQL session can end while an old process is staging files.
// Keep the replacement writer out of this directory through publication
// and cleanup; an earlier lease check alone cannot close this gap.
func (l *Loader) lockDirectory() (func(), error) {
	dir, err := os.Open(l.root)
	if err != nil {
		return nil, fmt.Errorf("open registry lock: %w", err)
	}
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = dir.Close()
		return nil, fmt.Errorf("registry directory unavailable: %w", err)
	}
	return func() { _ = dir.Close() }, nil
}

// RegistrySnapshot reads the committed manifest, including staged uploads.
func (l *Loader) RegistrySnapshot() (RegistrySnapshot, error) {
	l.writes.Lock()
	defer l.writes.Unlock()
	return l.loadRegistry()
}

func (l *Loader) loadRegistry() (RegistrySnapshot, error) {
	root, err := os.OpenRoot(l.root)
	if err != nil {
		return nil, fmt.Errorf("open strategy directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	// A distribution root and the gateway's writable data directory have
	// different owners. Do not initialize, load or update a Git checkout.
	for _, name := range []string{".git", marketplace.Index} {
		if _, err := root.Lstat(name); err == nil {
			return nil, errors.New("use a dedicated registry directory, not a Git source")
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("inspect registry root: %w", err)
		}
	}
	data, err := readRegistryFile(root, "registry.json")
	if errors.Is(err, fs.ErrNotExist) && !l.hasRegistry {
		return make(RegistrySnapshot), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read registry: %w", err)
	}
	l.hasRegistry = true
	var reg RegistrySnapshot
	if err := jsondoc.Decode(data, &reg); err != nil {
		return nil, fmt.Errorf("decode registry: %w", err)
	}
	if err := reg.validate(); err != nil {
		return nil, err
	}
	return reg, nil
}

// Registry files must not redirect a read, removal or replacement through
// a link, even when the target would remain within the registry root.
func readRegistryFile(root *os.Root, path string) ([]byte, error) {
	var prefix string
	for part := range strings.SplitSeq(path, "/") {
		prefix += part
		info, err := root.Lstat(prefix)
		if err != nil {
			return nil, fmt.Errorf("inspect %s: %w", prefix, err)
		}
		if prefix == path && !info.Mode().IsRegular() || prefix != path && !info.IsDir() {
			return nil, fmt.Errorf("expected registry path without links or special files: %s", prefix)
		}
		prefix += "/"
	}
	data, err := root.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return data, nil
}

func readRevision(root *os.Root, loc RegistryLocation, hash string) ([]byte, error) {
	data, err := readRegistryFile(root, loc.Path)
	if err != nil {
		return nil, fmt.Errorf("read revision %s: %w", loc.Path, err)
	}
	if sourceHash(data) != hash {
		return nil, fmt.Errorf("strategy revision hash mismatch at %s", loc.Path)
	}
	return data, nil
}

// Upload selects a new module or edit target. Preview never writes. A
// subsequent stage can require the reviewed alias transitions to still match.
type Upload struct {
	Verify          func() error
	Target          string
	Preview         bool
	Review          string
	MoveLatest      bool
	MoveTag         bool
	ControlRevision string
	Bindings        []Binding
}

// UploadReview binds a proposed revision to the aliases it would change.
type UploadReview struct {
	Aliases    []AliasChange `json:"aliases"`
	Affected   []Impact      `json:"affected"`
	Key        string        `json:"key"`
	LatestHash string        `json:"latestHash"`
	TagHash    string        `json:"tagHash"`
}

// ErrStaleReview reports that a previously previewed change no longer matches.
var ErrStaleReview = errors.New("source or registry changed; review the module again")

// Store validates a source-only upload. A non-empty target must identify
// an existing revision of the same strategy. New code is staged until refresh.
func (l *Loader) Store(ctx context.Context, source []byte, request Upload) (ModuleResolution, error) {
	target := request.Target
	var empty ModuleResolution
	module, err := compileModule(ctx, "upload.js", source)
	if err != nil {
		return empty, err
	}
	name, tag, hash := module.Name, module.Tag, module.Hash
	if !validName(name) {
		return empty, validationError("metadata.name", "invalid strategy name")
	}
	if !validAlias(name, tag) {
		return empty, validationError("metadata.tag", "a valid version tag is required")
	}

	l.writes.Lock()
	defer l.writes.Unlock()
	if !request.Preview {
		release, err := l.lockDirectory()
		if err != nil {
			return empty, err
		}
		defer release()
	}
	if err := ctx.Err(); err != nil {
		return empty, fmt.Errorf("store revision: %w", err)
	}
	reg, err := l.loadRegistry()
	if err != nil {
		return empty, err
	}
	before := reg.Revision()
	if target != "" {
		ref, err := ParseSelector(target)
		if err != nil {
			return empty, err
		}
		if _, err := reg.resolve(ref); err != nil {
			return empty, err
		}
		if ref.Name != name {
			return empty, validationError("metadata.name", "must match the strategy being edited")
		}
	}
	entry, exists := reg[name]
	if !exists {
		entry = newEntry()
	}
	// A pin records the registry's version, which need not equal the tag
	// embedded in the original source. Re-uploading identical bytes must
	// not make a committed snapshot fail validation at the next boot.
	loc, registered := entry.Hashes[hash]
	if !registered {
		loc = RegistryLocation{Tag: tag, Path: revisionPath(name, hash), Origin: marketplace.Local(), Contract: marketplace.Contract}
	} else {
		tag = loc.Tag
		module.Tag = tag
		module.Metadata.Tag = tag
	}
	module.Origin, module.Contract = loc.Origin, loc.Contract
	module.Path = loc.Path
	module.Filename = name + ".js"
	result := ModuleResolution{Name: name, Tag: tag, Alias: "", Hash: hash, Module: module, Review: nil}
	latest, previous := entry.Tags["latest"], entry.Tags[tag]
	changes := make([]AliasChange, 0, 2)
	change := func(alias, old string, move bool) {
		if old == hash || old != "" && !move {
			return
		}
		changes = append(changes, AliasChange{Name: name, Tag: alias, Previous: old, Hash: hash})
	}
	if tag != "latest" {
		change(tag, previous, request.MoveTag)
	}
	change("latest", latest, request.MoveLatest)
	if previous == hash || previous == "" || tag != "latest" && request.MoveTag || tag == "latest" && request.MoveLatest {
		result.Alias = tag
	}
	// A deleted alias can still be followed by an existing, pinned
	// definition. Adding that alias back can be as significant as moving it.
	impact := affected(request.Bindings, changes)
	if request.Preview || request.Review != "" || request.MoveLatest || request.MoveTag || len(impact) > 0 {
		plan := UploadReview{Key: "", LatestHash: latest, TagHash: previous, Aliases: changes, Affected: impact}
		data, err := json.Marshal([]any{request.ControlRevision, before, target, name, tag, hash, request.MoveLatest, request.MoveTag, plan})
		if err != nil {
			return empty, fmt.Errorf("encode upload review: %w", err)
		}
		plan.Key = sourceHash(data)
		if request.Preview {
			result.Review = &plan
			return result, nil
		}
		if plan.Key != request.Review {
			return empty, ErrStaleReview
		}
	}
	for _, item := range changes {
		entry.Tags[item.Tag] = item.Hash
	}
	entry.Hashes[hash] = loc
	reg[name] = entry
	if err := l.publish(ctx, reg, before, []scriptFile{{location: loc, data: source, registered: registered}}, request.Verify); err != nil {
		return empty, err
	}
	return result, nil
}

func (reg RegistrySnapshot) resolve(ref Selector) (string, error) {
	entry, ok := reg[ref.Name]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrModuleNotFound, ref.Name)
	}
	hash := ref.Hash
	if hash == "" {
		tag := ref.Tag
		if tag == "" {
			tag = "latest"
		}
		hash = entry.Tags[tag]
	}
	if _, ok := entry.Hashes[hash]; !ok {
		return "", fmt.Errorf("%w: %s", ErrModuleNotFound, ref)
	}
	return hash, nil
}

// Once a catalog has been published, an operator acts on its aliases and
// complete revision set, not any newer staged edits. Check under writes
// before mutating either map, even for an operation on a single hash.
func (l *Loader) matchesCatalog(name string, entry RegistryEntry) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.active == nil {
		return true
	}
	current, ok := l.active[name]
	sameOwner := current.Owner == entry.Owner || current.Owner != nil && entry.Owner != nil && *current.Owner == *entry.Owner
	return ok && sameOwner && maps.Equal(current.Tags, entry.Tags) && maps.Equal(current.Hashes, entry.Hashes)
}

// TagChange binds a requested runtime reload to the manifest actually written.
type TagChange struct {
	Previous string
	Revision string
}

// TagReview binds a control check and, for full reloads, the manifest
// that the operator inspected before changing the alias.
type TagReview struct {
	RegistryRevision string
	Verify           func() error
}

// AssignTag moves an alias without changing the revision's own version tag.
func (l *Loader) AssignTag(name, tag, hash string, review TagReview) (TagChange, error) {
	hash = normalizeHash(hash)
	if !isHashIdentifier(hash) {
		return TagChange{}, fmt.Errorf("invalid revision hash")
	}
	return l.updateTag(name, tag, hash, false, review)
}

// DeleteTag removes an alias, keeping the underlying revision intact.
func (l *Loader) DeleteTag(name, tag string, allowOrphan bool, verify func() error) (string, error) {
	result, err := l.updateTag(name, tag, "", allowOrphan, TagReview{RegistryRevision: "", Verify: verify})
	return result.Previous, err
}

func (l *Loader) updateTag(name, tag, hash string, allowOrphan bool, review TagReview) (TagChange, error) {
	l.writes.Lock()
	defer l.writes.Unlock()
	if !validSegment(name) || !validAlias(name, tag) {
		return TagChange{}, fmt.Errorf("invalid registry tag %q", tag)
	}
	name = strings.ToLower(name)
	release, err := l.lockDirectory()
	if err != nil {
		return TagChange{}, err
	}
	defer release()
	reg, err := l.loadRegistry()
	if err != nil {
		return TagChange{}, err
	}
	before := reg.Revision()
	if review.RegistryRevision != "" && before != review.RegistryRevision {
		return TagChange{}, ErrRegistryChanged
	}
	entry, ok := reg[name]
	if !ok || len(entry.Hashes) == 0 {
		return TagChange{}, ErrModuleNotFound
	}
	if !l.matchesCatalog(name, entry) {
		return TagChange{}, ErrStaleReview
	}
	previous := entry.Tags[tag]
	if hash != "" {
		if _, ok := entry.Hashes[hash]; !ok {
			return TagChange{}, fmt.Errorf("%w: %s@%s", ErrModuleNotFound, name, hash)
		}
		entry.Tags[tag] = hash
	} else {
		if tag == "latest" {
			return TagChange{}, fmt.Errorf("latest cannot be removed; reassign it instead")
		}
		if previous == "" {
			return TagChange{}, fmt.Errorf("%w: %s:%s", ErrModuleNotFound, name, tag)
		}
		if !allowOrphan && len(tagsForHash(entry.Tags, previous)) == 1 {
			return TagChange{}, fmt.Errorf("removing tag %q would orphan hash %s", tag, previous)
		}
		delete(entry.Tags, tag)
	}
	if err := l.commitChecked(reg, before, review.Verify); err != nil {
		return TagChange{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if active, ok := l.active[name]; ok {
		if hash == "" {
			delete(active.Tags, tag)
		} else if _, loaded := active.Hashes[hash]; loaded {
			active.Tags[tag] = hash
		}
	}
	return TagChange{Previous: previous, Revision: reg.Revision()}, nil
}

// Delete removes one revision (including its aliases), or a whole named strategy.
// Commit the manifest first: a cleanup failure must never leave it pointing at
// a missing file. Unreferenced files can be pruned independently.
func (l *Loader) Delete(raw string, verify func() error) error {
	ref, err := ParseSelector(raw)
	if err != nil {
		return err
	}
	l.writes.Lock()
	defer l.writes.Unlock()
	release, err := l.lockDirectory()
	if err != nil {
		return err
	}
	defer release()
	reg, err := l.loadRegistry()
	if err != nil {
		return err
	}
	before := reg.Revision()
	hash, err := reg.resolve(ref)
	if err != nil {
		return err
	}
	entry := reg[ref.Name]
	if !l.matchesCatalog(ref.Name, entry) {
		return ErrStaleReview
	}
	remove := entry.Hashes
	var replacement string
	if ref.Tag != "" || ref.Hash != "" {
		remove = map[string]RegistryLocation{hash: entry.Hashes[hash]}
		for _, tag := range tagsForHash(entry.Tags, hash) {
			delete(entry.Tags, tag)
		}
		delete(entry.Hashes, hash)
		if len(entry.Hashes) > 0 && entry.Tags["latest"] == "" {
			replacement = replacementLatest(entry, hash)
			entry.Tags["latest"] = replacement
		}
	}
	if len(entry.Hashes) == 0 || ref.Tag == "" && ref.Hash == "" {
		if entry.Owner == nil {
			delete(reg, ref.Name)
		} else {
			reserved := newEntry()
			reserved.Owner = entry.Owner
			reg[ref.Name] = reserved
		}
	}
	root, err := os.OpenRoot(l.root)
	if err != nil {
		return fmt.Errorf("open strategy directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	for digest, loc := range remove {
		if _, err := readRevision(root, loc, digest); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := l.commitChecked(reg, before, verify); err != nil {
		return err
	}
	l.mu.Lock()
	if active, ok := l.active[ref.Name]; ok {
		for digest := range remove {
			delete(l.byHash, digest)
			delete(active.Hashes, digest)
			for _, tag := range tagsForHash(active.Tags, digest) {
				delete(active.Tags, tag)
			}
		}
		if len(active.Hashes) == 0 {
			delete(l.active, ref.Name)
		} else if active.Tags["latest"] == "" {
			active.Tags["latest"] = replacement
		}
	}
	l.mu.Unlock()

	return pruneRetired(root, ref.String(), remove)
}

// RevisionCleanupError reports files whose cleanup could not be confirmed.
// The corresponding entries are already absent from both catalogs.
type RevisionCleanupError struct {
	Selector        string
	RemainingHashes []string
	Cause           error
}

func (e *RevisionCleanupError) Error() string {
	return fmt.Sprintf("removed %s from registry; incomplete source cleanup: %v", e.Selector, e.Cause)
}

func (e *RevisionCleanupError) Unwrap() error { return e.Cause }

func pruneRetired(root *os.Root, selector string, remove map[string]RegistryLocation) error {
	var failures []error
	var pending []string
	for digest, loc := range remove {
		// Publication cannot be rolled back. Do not remove changed bytes,
		// and keep cleaning independent files after a failure.
		_, err := readRevision(root, loc, digest)
		if err == nil {
			err = root.Remove(loc.Path)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			pending = append(pending, digest)
			failures = append(failures, err)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	sort.Strings(pending)
	return &RevisionCleanupError{Selector: selector, RemainingHashes: pending, Cause: errors.Join(failures...)}
}

// Predict the successor without mutating the catalog. Ignore every alias
// of the outgoing revision, including aliases that sort before "latest".
func replacementLatest(entry RegistryEntry, outgoing string) string {
	var first string
	for tag, hash := range entry.Tags {
		if hash != outgoing && (first == "" || tag < first) {
			first = tag
		}
	}
	if first != "" {
		return entry.Tags[first]
	}
	for hash := range entry.Hashes {
		if hash != outgoing && (first == "" || hash < first) {
			first = hash
		}
	}
	return first
}

type scriptFile struct {
	registered bool
	location   RegistryLocation
	data       []byte
}

// Check all existing files before staging exact script bytes. A new
// revision becomes reachable only by the single final manifest rename.
func (l *Loader) publish(ctx context.Context, reg RegistrySnapshot, before string, files []scriptFile, verify func() error) error {
	if err := reg.validate(); err != nil {
		return err
	}
	root, err := os.OpenRoot(l.root)
	if err != nil {
		return fmt.Errorf("open strategy directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	pending := make([]scriptFile, 0, len(files))
	for _, file := range files {
		data, readErr := readRegistryFile(root, file.location.Path)
		switch {
		case errors.Is(readErr, fs.ErrNotExist):
			if file.registered {
				return marketplace.Diagnostic{Message: "registered script missing; restore verified registry data first"}
			}
			pending = append(pending, file)
		case readErr != nil:
			return fmt.Errorf("read existing revision: %w", readErr)
		case !bytes.Equal(data, file.data):
			return fmt.Errorf("strategy revision hash mismatch at %s", file.location.Path)
		}
	}
	for _, file := range pending {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("stage script: %w", err)
		}
		if err := root.MkdirAll(filepath.Dir(file.location.Path), 0750); err != nil {
			return fmt.Errorf("prepare revision: %w", err)
		}
		if err := writeAtomic(root, l.root, file.location.Path, file.data, nil); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("stage manifest: %w", err)
	}
	return l.commitChecked(reg, before, func() error {
		if verify != nil {
			if err := verify(); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("publish manifest: %w", err)
		}
		return nil
	})
}

func (l *Loader) commit(reg RegistrySnapshot) error { return l.commitChecked(reg, "", nil) }

func (l *Loader) commitChecked(reg RegistrySnapshot, before string, verify func() error) error {
	if err := reg.validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return fmt.Errorf("encode registry: %w", err)
	}
	root, err := os.OpenRoot(l.root)
	if err != nil {
		return fmt.Errorf("open strategy directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	check := func() error {
		if before != "" {
			current, err := l.loadRegistry()
			if err != nil {
				return err
			}
			if current.Revision() != before {
				return ErrStaleReview
			}
		}
		if l.verifyOwner != nil {
			if err := l.verifyOwner(); err != nil {
				return err
			}
		}
		if verify != nil {
			return verify()
		}
		return nil
	}
	if err := writeAtomic(root, l.root, "registry.json", append(data, '\n'), check); err != nil {
		return err
	}
	l.hasRegistry = true
	return nil
}

func writeAtomic(root *os.Root, dir, name string, data []byte, verify func() error) error {
	f, err := os.CreateTemp(dir, ".meltica-*")
	if err != nil {
		return fmt.Errorf("stage %s: %w", name, err)
	}
	tmp := filepath.Base(f.Name())
	defer func() { _ = root.Remove(tmp) }()
	_, writeErr := f.Write(data)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	if verify != nil {
		if err := verify(); err != nil {
			return err
		}
	}
	if err := root.Rename(tmp, name); err != nil {
		return fmt.Errorf("publish %s: %w", name, err)
	}
	return nil
}

func normalizeHash(hash string) string {
	trimmed := strings.TrimSpace(strings.ToLower(hash))
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, ":") {
		return trimmed
	}
	if len(trimmed) == 64 && isHex(trimmed) {
		return "sha256:" + trimmed
	}
	return trimmed
}

func isHashIdentifier(identifier string) bool {
	trimmed := strings.ToLower(identifier)
	if strings.HasPrefix(trimmed, "sha256:") {
		digest := strings.TrimPrefix(trimmed, "sha256:")
		return len(digest) == 64 && isHex(digest)
	}
	if len(trimmed) == 64 && isHex(trimmed) {
		return true
	}
	return false
}

func isHex(text string) bool {
	for _, r := range text {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		default:
			return false
		}
	}
	return true
}
