package js

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/coachpo/meltica/internal/domain/marketplace"
	json "github.com/goccy/go-json"
)

// ErrContract blocks staging and refreshing code written for another gateway API.
var ErrContract = errors.New("unsupported strategy contract")

// ErrContractChanged prevents an identical content pin from acquiring a different runtime API.
var ErrContractChanged = errors.New("registered script uses a different contract")

// OwnerConflict identifies the original publisher even after its subscription
// has been removed. Local uploads do not change this claim.
type OwnerConflict struct {
	Name  string
	Owner marketplace.Origin
}

func (e *OwnerConflict) Error() string {
	return fmt.Sprintf("strategy %q belongs to %s (%s, %s)", e.Name, e.Owner.Name, e.Owner.RepositoryURL, e.Owner.Ref)
}

// Offer is a source revision compared with the committed registry, not the
// active runtime. Body is excluded by Revision's JSON contract.
type Offer struct {
	marketplace.Revision
	RegisteredContract int32               `json:"registeredContract,omitempty"`
	AliasTargets       map[string]string   `json:"aliasTargets"`
	RequiresClaim      bool                `json:"requiresClaim"`
	Compatible         bool                `json:"compatible"`
	Registered         bool                `json:"registered"`
	LatestHash         string              `json:"latestHash,omitempty"`
	Conflict           *marketplace.Origin `json:"conflict,omitempty"`
}

// Offers annotates every revision without compiling or registering anything.
func (reg RegistrySnapshot) Offers(snapshot marketplace.Snapshot) []Offer {
	out := make([]Offer, 0, len(snapshot.Revisions))
	for _, rev := range snapshot.Revisions {
		entry := reg[rev.Name]
		location, installed := entry.Hashes[rev.Hash]
		var conflict *marketplace.Origin
		if entry.Owner != nil && !entry.Owner.SamePublisher(snapshot.Source.Origin) {
			owner := *entry.Owner
			conflict = &owner
		}
		targets := make(map[string]string)
		for _, alias := range rev.Aliases {
			if hash := entry.Tags[alias]; hash != "" {
				targets[alias] = hash
			}
		}
		rev.Body = nil
		rev.Aliases = slices.Clone(rev.Aliases)
		out = append(out, Offer{Revision: rev, AliasTargets: targets, RequiresClaim: entry.Owner == nil, Compatible: marketplace.Supports(rev.Contract) && (!installed || location.Contract == rev.Contract), Registered: installed, RegisteredContract: location.Contract,
			LatestHash: entry.Tags["latest"], Conflict: conflict})
	}
	return out
}

// Registration identifies an exact set of already synchronized scripts.
// MoveLatest names existing strategies whose source latest should be adopted.
type Registration struct {
	ControlRevision  string                  `json:"-"`
	Commit           string                  `json:"commit"`
	SyncRevision     int64                   `json:"syncRevision"`
	RegistryRevision string                  `json:"registryRevision"`
	Revisions        []marketplace.Selection `json:"revisions"`
	MoveLatest       []string                `json:"moveLatest"`
}

// AliasChange describes both sides of a single reviewed alias transition.
type AliasChange struct {
	Name     string `json:"name"`
	Tag      string `json:"tag"`
	Previous string `json:"previous,omitempty"`
	Hash     string `json:"hash"`
}

// Binding is a live or stopped definition, not an order or live position.
type Binding struct {
	ID       string `json:"id"`
	OriginID string `json:"originId"`
	Selector string `json:"selector"`
	Hash     string `json:"hash"`
	Running  bool   `json:"running"`
	DryRun   bool   `json:"dryRun"`
}

// Impact shows a possible future switch on refresh. Registration never
// changes a definition's current hash or its order origin.
type Impact struct {
	Binding
	NextHash string `json:"nextHash"`
}

func affected(bindings []Binding, aliases []AliasChange) []Impact {
	targets := make(map[string]string, len(aliases))
	for _, a := range aliases {
		targets[a.Name+":"+a.Tag] = a.Hash
		if a.Tag == "latest" {
			targets[a.Name] = a.Hash
		}
	}
	result := make([]Impact, 0)
	for _, b := range bindings {
		if next := targets[b.Selector]; next != "" {
			result = append(result, Impact{Binding: b, NextHash: next})
		}
	}
	return result
}

// RevisionChange keeps the actual provenance of an existing pin even if
// another source happens to export exactly the same bytes.
type RevisionChange struct {
	marketplace.Selection
	Tag      string             `json:"tag"`
	Contract int32              `json:"contract"`
	Origin   marketplace.Origin `json:"origin"`
	Added    bool               `json:"added"`
}

// RegistrationReview binds the approved file set and its consequences. Kept
// lists collisions the source cannot overwrite automatically.
type RegistrationReview struct {
	ControlRevision      string             `json:"controlRevision"`
	Claims               []string           `json:"claims"`
	Key                  string             `json:"key"`
	Source               marketplace.Source `json:"source"`
	RegistryRevision     string             `json:"registryRevision"`
	NextRegistryRevision string             `json:"nextRegistryRevision"`
	Revisions            []RevisionChange   `json:"revisions"`
	Aliases              []AliasChange      `json:"aliases"`
	Kept                 []AliasChange      `json:"kept"`
	Affected             []Impact           `json:"affected"`
}

// ReviewRegistration calculates the changes using only the two manifests
// and verified bytes. No third-party code runs before explicit approval.
func (l *Loader) ReviewRegistration(snapshot marketplace.Snapshot, request Registration, bindings []Binding) (RegistrationReview, error) {
	l.writes.Lock()
	defer l.writes.Unlock()
	_, plan, _, err := l.planRegistration(snapshot, request, bindings)
	return plan, err
}

// Register rechecks all preconditions inside the registry's write boundary.
// The caller holds the source snapshot and instance definitions stable.
func (l *Loader) Register(ctx context.Context, snapshot marketplace.Snapshot, request Registration, bindings []Binding, key string, verify func() error) (RegistrationReview, error) {
	l.writes.Lock()
	defer l.writes.Unlock()
	var empty RegistrationReview
	release, err := l.lockDirectory()
	if err != nil {
		return empty, err
	}
	defer release()
	reg, plan, files, err := l.planRegistration(snapshot, request, bindings)
	if err != nil {
		return empty, err
	}
	if verify == nil || plan.Key != key {
		return empty, ErrStaleReview
	}
	for i, file := range files {
		module, err := compileModule(ctx, file.location.Path, file.data)
		if err != nil {
			return empty, fmt.Errorf("check selected revision: %w", err)
		}
		if module.Name != plan.Revisions[i].Name {
			return empty, marketplace.Diagnostic{Message: "module name does not match the selected strategy"}
		}
	}
	if err := l.publish(ctx, reg, request.RegistryRevision, files, verify); err != nil {
		return empty, err
	}
	// A name's access policy becomes effective at registration, even when
	// all its bytes were previously local. Do not activate pending aliases.
	l.mu.Lock()
	for _, name := range plan.Claims {
		if current, loaded := l.active[name]; loaded {
			current.Owner = reg[name].Owner
			l.active[name] = current
		}
	}
	l.mu.Unlock()
	return plan, nil
}

func (l *Loader) planRegistration(snapshot marketplace.Snapshot, request Registration, bindings []Binding) (RegistrySnapshot, RegistrationReview, []scriptFile, error) {
	var empty RegistrationReview
	src := snapshot.Source
	if !src.ValidGit() || src.Commit != request.Commit || src.SyncRevision != request.SyncRevision {
		return nil, empty, nil, marketplace.ErrChanged
	}
	reg, err := l.loadRegistry()
	if err != nil {
		return nil, empty, nil, err
	}
	if reg.Revision() != request.RegistryRevision {
		return nil, empty, nil, ErrRegistryChanged
	}
	if len(request.Revisions) == 0 {
		return nil, empty, nil, marketplace.Diagnostic{Message: "select at least one source revision"}
	}

	selected := make(map[marketplace.Selection]bool, len(request.Revisions))
	fresh := make(map[string]bool)
	for _, key := range request.Revisions {
		if selected[key] {
			return nil, empty, nil, marketplace.Diagnostic{Message: "duplicate source revision"}
		}
		selected[key] = true
		entry := reg[key.Name]
		if entry.Owner != nil && !entry.Owner.SamePublisher(src.Origin) {
			return nil, empty, nil, &OwnerConflict{Name: key.Name, Owner: *entry.Owner}
		}
		fresh[key.Name] = len(entry.Hashes) == 0
	}
	moves := make(map[string]bool, len(request.MoveLatest))
	for _, name := range request.MoveLatest {
		isNew, ok := fresh[name]
		if !ok || isNew || moves[name] {
			return nil, empty, nil, marketplace.Diagnostic{Message: "choose one latest move per existing selected strategy"}
		}
		moves[name] = true
	}
	var plan RegistrationReview
	plan.Source, plan.RegistryRevision, plan.ControlRevision = src, request.RegistryRevision, request.ControlRevision
	plan.Aliases, plan.Kept = []AliasChange{}, []AliasChange{}
	plan.Claims = []string{}
	files := make([]scriptFile, 0, len(selected))
	for _, rev := range snapshot.Revisions {
		if !selected[rev.Selection] {
			continue
		}
		delete(selected, rev.Selection)
		if !marketplace.Supports(rev.Contract) {
			return nil, empty, nil, fmt.Errorf("%w: %s requires %d", ErrContract, rev.Name, rev.Contract)
		}
		if sourceHash(rev.Body) != rev.Hash {
			return nil, empty, nil, marketplace.Diagnostic{Message: "stored source bytes do not match the selected hash"}
		}
		entry, exists := reg[rev.Name]
		if !exists {
			entry = newEntry()
		}
		if entry.Owner == nil {
			plan.Claims = append(plan.Claims, rev.Name)
			owner := src.Origin
			entry.Owner = &owner
		}
		loc, registered := entry.Hashes[rev.Hash]
		if registered && loc.Contract != rev.Contract {
			return nil, empty, nil, ErrContractChanged
		}
		if !registered {
			loc = RegistryLocation{Origin: src.Origin, Contract: rev.Contract, Tag: rev.Tag, Path: revisionPath(rev.Name, rev.Hash)}
			entry.Hashes[rev.Hash] = loc
		}
		files = append(files, scriptFile{location: loc, data: rev.Body, registered: registered})
		plan.Revisions = append(plan.Revisions, RevisionChange{Selection: rev.Selection, Tag: loc.Tag, Origin: loc.Origin, Contract: loc.Contract, Added: !registered})
		for _, tag := range rev.Aliases {
			previous := entry.Tags[tag]
			move := tag == "latest" && moves[rev.Name]
			if move {
				delete(moves, rev.Name)
			}
			if previous == rev.Hash {
				continue
			}
			change := AliasChange{Name: rev.Name, Tag: tag, Previous: previous, Hash: rev.Hash}
			if previous != "" && !move {
				plan.Kept = append(plan.Kept, change)
				continue
			}
			entry.Tags[tag] = rev.Hash
			plan.Aliases = append(plan.Aliases, change)
		}
		reg[rev.Name] = entry
	}
	if len(selected) != 0 {
		return nil, empty, nil, marketplace.Diagnostic{Message: "selected revision is absent from the source snapshot"}
	}
	if len(moves) != 0 {
		return nil, empty, nil, marketplace.Diagnostic{Message: "include the source latest in the selected revisions"}
	}
	for name, isNew := range fresh {
		if isNew && reg[name].Tags["latest"] == "" {
			return nil, empty, nil, marketplace.Diagnostic{Message: fmt.Sprintf("include the source latest when first registering %q", name)}
		}
	}
	if err := reg.validate(); err != nil {
		return nil, empty, nil, err
	}
	plan.NextRegistryRevision = reg.Revision()
	plan.Affected = affected(bindings, plan.Aliases)
	data, err := json.Marshal(plan)
	if err != nil {
		return nil, empty, nil, fmt.Errorf("encode registration review: %w", err)
	}
	plan.Key = sourceHash(data)
	return reg, plan, files, nil
}
