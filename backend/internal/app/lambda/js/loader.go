package js

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"

	"github.com/coachpo/meltica/internal/app/lambda/strategies"
	"github.com/coachpo/meltica/internal/domain/marketplace"
)

// ErrModuleNotFound reports a selector that does not resolve in the catalog.
var ErrModuleNotFound = errors.New("strategy module not found")

// Loader maintains the active, compiled view of one registry. Filesystem
// mutations and refreshes are serialized, without blocking catalog readers
// during compilation. A registry directory has one gateway writer.
type Loader struct {
	writes      sync.Mutex
	verifyOwner func() error
	hasRegistry bool
	root        string

	mu     sync.RWMutex
	byHash map[string]*Module
	active RegistrySnapshot
}

// Module encapsulates the compiled program and metadata for a strategy.
type Module struct {
	Origin   marketplace.Origin
	Contract int32
	Name     string
	Filename string
	Path     string
	Hash     string
	Tag      string
	Tags     []string
	Metadata strategies.Metadata
	Program  *goja.Program
	Size     int64
}

// ModuleResolution captures the result of resolving a strategy reference.
type ModuleResolution struct {
	Review *UploadReview
	Name   string
	Hash   string
	Tag    string
	Alias  string
	Module *Module
}

// ModuleSummary exposes immutable module details for control APIs.
type ModuleSummary struct {
	LatestReplacementHash string              `json:"latestReplacementHash,omitempty"`
	SourceRestricted      bool                `json:"sourceRestricted"`
	Origin                marketplace.Origin  `json:"origin"`
	Contract              int32               `json:"contract"`
	Name                  string              `json:"name"`
	File                  string              `json:"file"`
	Path                  string              `json:"path"`
	Hash                  string              `json:"selectedRevisionHash"`
	Tag                   string              `json:"selectedRevisionTag"`
	Tags                  []string            `json:"tags"`
	TagAliases            map[string]string   `json:"tagAliases,omitempty"`
	Revisions             []ModuleRevision    `json:"revisions,omitempty"`
	Size                  int64               `json:"size"`
	Metadata              strategies.Metadata `json:"metadata"`
	Running               []ModuleUsage       `json:"-"`
}

// ModuleRevision describes a specific strategy revision available to the loader.
type ModuleRevision struct {
	Origin   marketplace.Origin `json:"origin"`
	Contract int32              `json:"contract"`
	Hash     string             `json:"hash"`
	Alias    string             `json:"alias,omitempty"`
	Path     string             `json:"path"`
	Tag      string             `json:"tag,omitempty"`
	Size     int64              `json:"size"`
	Retired  bool               `json:"retired,omitempty"`
}

// ModuleUsage captures runtime usage information for a module revision.
type ModuleUsage struct {
	Hash      string    `json:"hash"`
	Instances []string  `json:"instances"`
	Count     int       `json:"count"`
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
}

// ModuleUsageSnapshot conveys revision usage metrics to the loader.
type ModuleUsageSnapshot struct {
	Name      string
	Hash      string
	Instances []string
	Count     int
	FirstSeen time.Time
	LastSeen  time.Time
}

// NewLoader creates the registry directory if necessary.
func NewLoader(root string) (*Loader, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("strategy loader: root directory required")
	}
	clean := filepath.Clean(strings.TrimSpace(root))
	if err := os.MkdirAll(clean, 0700); err != nil {
		return nil, fmt.Errorf("strategy loader: ensure directory: %w", err)
	}
	l := new(Loader)
	l.root = clean
	l.byHash = make(map[string]*Module)
	// A nil catalog means no Refresh has published a view yet.
	return l, nil
}

// Initialize creates a first empty manifest, never a replacement for a
// missing manifest alongside existing files. Startup still validates and
// compiles the entire registry via Refresh.
func (l *Loader) Initialize(verifyOwner func() error) error {
	l.writes.Lock()
	defer l.writes.Unlock()
	l.verifyOwner = verifyOwner
	release, err := l.lockDirectory()
	if err != nil {
		return err
	}
	defer release()
	if _, err := os.Lstat(filepath.Join(l.root, "registry.json")); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect registry: %w", err)
	}
	entries, err := os.ReadDir(l.root)
	if err != nil {
		return fmt.Errorf("inspect registry directory: %w", err)
	}
	if l.hasRegistry || len(entries) != 0 {
		return errors.New("registry.json missing from a nonempty or initialized data directory")
	}
	return l.commit(RegistrySnapshot{})
}

// Root returns the configured registry directory.
func (l *Loader) Root() string { return l.root }

// Refresh compiles and checks the entire manifest before publishing a new catalog.
func (l *Loader) Refresh(ctx context.Context) error {
	return l.RefreshCatalog(ctx, "", nil)
}

// RefreshCatalog checks a non-empty operator revision against the exact
// in-memory manifest it will compile. Startup loads have no prior review.
func (l *Loader) RefreshCatalog(ctx context.Context, expected string, verify func() error) error {
	l.writes.Lock()
	defer l.writes.Unlock()
	reg, err := l.loadRegistry()
	if err != nil {
		return err
	}
	if expected != "" && reg.Revision() != expected {
		return ErrRegistryChanged
	}
	root, err := os.OpenRoot(l.root)
	if err != nil {
		return fmt.Errorf("open strategy directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	modules := make(map[string]*Module)
	for name, entry := range reg {
		for hash, loc := range entry.Hashes {
			data, err := readRevision(root, loc, hash)
			if err != nil {
				return err
			}
			module, err := compileModule(ctx, loc.Path, data)
			if err != nil {
				return err
			}
			if module.Name != name {
				return fmt.Errorf("module name %q does not match registry entry %q", module.Name, name)
			}
			module.Origin, module.Contract = loc.Origin, loc.Contract
			module.Tag = loc.Tag
			module.Metadata.Tag = loc.Tag
			modules[hash] = module
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("refresh canceled: %w", err)
	}
	if verify != nil {
		if err := verify(); err != nil {
			return err
		}
	}
	l.mu.Lock()
	for hash, module := range modules {
		if loaded := l.byHash[hash]; loaded != nil && loaded.Contract != module.Contract {
			l.mu.Unlock()
			return fmt.Errorf("%w: %s@%s", ErrContractChanged, module.Name, hash)
		}
	}
	l.byHash, l.active = modules, reg
	l.mu.Unlock()
	return nil
}

// ResolveReference resolves names, case-sensitive tags, immutable hashes and bare digests.
func (l *Loader) ResolveReference(identifier string) (ModuleResolution, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.resolveLocked(identifier)
}

func (l *Loader) resolveLocked(identifier string) (ModuleResolution, error) {
	var empty ModuleResolution
	ref, err := ParseSelector(identifier)
	if err != nil {
		return empty, err
	}
	hash := ref.Hash
	if hash == "" {
		alias := ref.Tag
		if alias == "" {
			alias = "latest"
		}
		hash = l.active[ref.Name].Tags[alias]
	}
	mod := l.byHash[hash]
	if mod == nil || ref.Name != "" && ref.Name != mod.Name {
		return empty, fmt.Errorf("%w: %s", ErrModuleNotFound, identifier)
	}
	snapshot := *mod
	snapshot.Metadata = strategies.CloneMetadata(mod.Metadata)
	snapshot.Tags = tagsForHash(l.active[mod.Name].Tags, hash)
	alias := ref.Tag
	if alias == "" {
		alias = pickDefaultTag(&snapshot)
	}
	return ModuleResolution{Name: mod.Name, Hash: hash, Tag: mod.Tag, Alias: alias, Module: &snapshot, Review: nil}, nil
}

// Get returns an isolated metadata snapshot and the immutable compiled program.
func (l *Loader) Get(identifier string) (*Module, error) {
	res, err := l.ResolveReference(identifier)
	return res.Module, err
}

// ErrSourceRestricted means this name belongs to a Git publisher, including
// any local edit of the same script. Check access before inspecting files.
var ErrSourceRestricted = errors.New("source requires gateway authentication")

// Read checks access and the exact bytes under the same revision lock.
func (l *Loader) Read(identifier string, authorized bool) ([]byte, error) {
	l.writes.Lock()
	defer l.writes.Unlock()
	res, err := l.ResolveReference(identifier)
	if err != nil {
		return nil, err
	}
	if !authorized && l.active[res.Name].Owner != nil {
		return nil, ErrSourceRestricted
	}
	root, err := os.OpenRoot(l.root)
	if err != nil {
		return nil, fmt.Errorf("open strategy directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	return readRevision(root, l.active[res.Name].Hashes[res.Hash], res.Hash)
}

// List returns the active catalog, sorted by strategy name.
func (l *Loader) List() []ModuleSummary { return l.ListWithUsage(nil) }

// ListWithUsage annotates revisions for internal consumers, not the public listing.
func (l *Loader) ListWithUsage(usages []ModuleUsageSnapshot) []ModuleSummary {
	l.mu.RLock()
	defer l.mu.RUnlock()
	index := indexModuleUsage(usages)
	out := make([]ModuleSummary, 0, len(l.active))
	for name := range l.active {
		res, err := l.resolveLocked(name)
		if err == nil {
			out = append(out, l.summaryLocked(res.Module, index))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Module returns the active metadata of the selected revision.
func (l *Loader) Module(identifier string) (ModuleSummary, error) {
	return l.ModuleWithUsage(identifier, nil)
}

// ModuleWithUsage combines a catalog entry with its live usage for internal consumers.
func (l *Loader) ModuleWithUsage(identifier string, usages []ModuleUsageSnapshot) (ModuleSummary, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	res, err := l.resolveLocked(identifier)
	if err != nil {
		return ModuleSummary{}, err
	}
	return l.summaryLocked(res.Module, indexModuleUsage(usages)), nil
}

func (l *Loader) summaryLocked(module *Module, index moduleUsageIndex) ModuleSummary {
	name := module.Name
	entry := l.active[name]
	summary := module.toSummary(name)
	summary.SourceRestricted = entry.Owner != nil
	summary.LatestReplacementHash = replacementLatest(entry, entry.Tags["latest"])
	summary.TagAliases = maps.Clone(entry.Tags)
	summary.Running = buildModuleRunningUsage(index[name])
	for hash := range entry.Hashes {
		rev := l.byHash[hash]
		aliases := tagsForHash(entry.Tags, hash)
		alias := ""
		for _, tag := range aliases {
			if alias == "" || alias == "latest" {
				alias = tag
			}
		}
		summary.Revisions = append(summary.Revisions, ModuleRevision{
			Hash: hash, Alias: alias, Tag: rev.Tag, Path: rev.Path, Size: rev.Size, Origin: rev.Origin, Contract: rev.Contract,
			Retired: len(aliases) == 0 && index[name][hash].Count == 0,
		})
	}
	sort.Slice(summary.Revisions, func(i, j int) bool {
		a, b := summary.Revisions[i], summary.Revisions[j]
		if a.Tag != b.Tag {
			return a.Tag < b.Tag
		}
		if a.Alias != b.Alias {
			return a.Alias < b.Alias
		}
		return a.Hash < b.Hash
	})
	return summary
}

func tagsForHash(tags map[string]string, hash string) []string {
	var result []string
	for tag, h := range tags {
		if h == hash {
			result = append(result, tag)
		}
	}
	sort.Strings(result)
	return result
}

func (m *Module) toSummary(name string) ModuleSummary {
	clone := strategies.CloneMetadata(m.Metadata)
	return ModuleSummary{
		LatestReplacementHash: "", SourceRestricted: false,
		Origin: m.Origin, Contract: m.Contract,
		Name:       name,
		File:       m.Filename,
		Path:       m.Path,
		Hash:       m.Hash,
		Tag:        m.Tag,
		Tags:       append([]string{}, m.Tags...),
		TagAliases: nil,
		Revisions:  nil,
		Size:       m.Size,
		Metadata:   clone,
		Running:    nil,
	}
}

type moduleUsageIndex map[string]map[string]ModuleUsageSnapshot

func indexModuleUsage(usages []ModuleUsageSnapshot) moduleUsageIndex {
	if len(usages) == 0 {
		return nil
	}
	index := make(moduleUsageIndex)
	for _, snapshot := range usages {
		name := strings.ToLower(strings.TrimSpace(snapshot.Name))
		hash := normalizeHash(snapshot.Hash)
		if name == "" || hash == "" {
			continue
		}
		if _, ok := index[name]; !ok {
			index[name] = make(map[string]ModuleUsageSnapshot)
		}
		copySnapshot := snapshot
		copySnapshot.Name = name
		copySnapshot.Hash = hash
		copySnapshot.Instances = append([]string(nil), snapshot.Instances...)
		sort.Strings(copySnapshot.Instances)
		index[name][hash] = copySnapshot
	}
	return index
}

func buildModuleRunningUsage(entries map[string]ModuleUsageSnapshot) []ModuleUsage {
	if len(entries) == 0 {
		return nil
	}
	out := make([]ModuleUsage, 0, len(entries))
	for hash, snapshot := range entries {
		if snapshot.Count <= 0 {
			continue
		}
		usage := ModuleUsage{
			Hash:      hash,
			Instances: append([]string(nil), snapshot.Instances...),
			Count:     snapshot.Count,
			FirstSeen: snapshot.FirstSeen,
			LastSeen:  snapshot.LastSeen,
		}
		out = append(out, usage)
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Hash < out[j].Hash
	})
	return out
}

func pickDefaultTag(module *Module) string {
	if module == nil {
		return ""
	}
	for _, tag := range module.Tags {
		if tag == "latest" {
			return tag
		}
	}
	if slices.Contains(module.Tags, module.Tag) {
		return module.Tag
	}
	if len(module.Tags) > 0 {
		return module.Tags[0]
	}
	return ""
}
