package runtime

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/domain/marketplace"
)

// Call with changes held: a stopped definition that follows a changed
// alias can also switch on a later refresh. Exclude only retired identities.
func (m *Manager) bindings() []js.Binding {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]js.Binding, 0, len(m.specs))
	for _, id := range slices.Sorted(maps.Keys(m.specs)) {
		spec := m.specs[id]
		_, running := m.instances[id]
		out = append(out, js.Binding{ID: id, OriginID: spec.OriginID, Selector: spec.Strategy.Selector, Hash: spec.Strategy.Hash, Running: running, DryRun: spec.Strategy.Config["dry_run"] != false})
	}
	return out
}

// ReviewRegistration previews the selected snapshot against the actual
// registry and instance selectors without activating code.
func (m *Manager) ReviewRegistration(snapshot marketplace.Snapshot, request js.Registration) (js.RegistrationReview, error) {
	m.changes.Lock()
	defer m.changes.Unlock()
	result, err := m.jsLoader.ReviewRegistration(snapshot, request, m.bindings())
	if err != nil {
		return result, fmt.Errorf("review strategy registration: %w", err)
	}
	return result, nil
}

// RegisterRevisions stages the reviewed batch but never resolves aliases
// for running or stopped instances. The source store holds the commit stable.
func (m *Manager) RegisterRevisions(ctx context.Context, snapshot marketplace.Snapshot, request js.Registration, key string, verify func() error) (js.RegistrationReview, error) {
	m.changes.Lock()
	defer m.changes.Unlock()
	result, err := m.jsLoader.Register(ctx, snapshot, request, m.bindings(), key, verify)
	if err != nil {
		return result, fmt.Errorf("register source revisions: %w", err)
	}
	return result, nil
}
