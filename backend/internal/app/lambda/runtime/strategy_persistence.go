package runtime

import (
	"errors"
	"fmt"
	"strings"

	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/infra/config"
)

// ErrPersistence distinguishes a failed durable mutation from invalid input.
var ErrPersistence = errors.New("instance persistence failed")

// UnverifiedChanges identifies individual writes, not a whole-context restore.
func (m *Manager) UnverifiedChanges() []string { return m.unverified.Names() }

func (m *Manager) save(spec config.LambdaSpec, running, dynamic, baseline bool) error {
	if m.RestoreUncertain() && !baseline || m.unverified.Contains(spec.ID) {
		return contextstore.ErrUnverified
	}
	if m.strategyStore == nil {
		return nil
	}
	snapshot := m.snapshot(spec, running, dynamic, baseline)
	if err := m.strategyStore.Save(m.lifecycleCtx, snapshot); err != nil {
		m.unverified.Observe(spec.ID, err)
		return fmt.Errorf("%w: save %s: %w", ErrPersistence, spec.ID, err)
	}
	return nil
}

func (m *Manager) snapshot(spec config.LambdaSpec, running, dynamic, baseline bool) strategystore.Snapshot {
	return strategystore.Snapshot{
		OriginID: spec.OriginID, ID: spec.ID, Strategy: strategystore.Strategy{
			Identifier: spec.Strategy.Identifier, Selector: spec.Strategy.Selector, Tag: spec.Strategy.Tag,
			Hash: spec.Strategy.Hash, Contract: spec.Strategy.Contract, Config: copyMap(spec.Strategy.Config),
		},
		Providers:       append([]string(nil), spec.Providers...),
		ProviderSymbols: cloneSymbolMap(spec.ProviderSymbols), Running: running,
		Dynamic: dynamic, Baseline: baseline, Metadata: map[string]any{}, UpdatedAt: m.clock(),
	}
}

func (m *Manager) saveState(spec config.LambdaSpec, running bool) error {
	return m.save(spec, running, m.IsDynamic(spec.ID), m.IsBaseline(spec.ID))
}

func (m *Manager) publishSpec(spec config.LambdaSpec, dynamic, baseline bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishSpecLocked(spec)
	key := config.ResourceKey(spec.ID)
	if dynamic {
		m.dynamicInstances[key] = struct{}{}
	} else {
		delete(m.dynamicInstances, key)
	}
	if baseline {
		m.baseline[key] = struct{}{}
	} else {
		delete(m.baseline, key)
	}
}

func (m *Manager) publishSpecLocked(spec config.LambdaSpec) {
	m.ensureRevisionUsageLocked(spec.Strategy.Identifier, spec.Strategy.Hash)
	m.specs[spec.ID] = cloneSpec(spec)
}

// RestoreSnapshot stages a committed definition at its exact pin. No VM can
// run until all startup definitions have been validated.
func (m *Manager) RestoreSnapshot(snapshot strategystore.Snapshot) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	spec, err := m.ResolveSnapshot(specFromSnapshot(snapshot))
	if err != nil {
		return err
	}
	if m.hasInstance(spec.ID) {
		return ErrInstanceExists
	}
	m.publishSpec(spec, snapshot.Dynamic, snapshot.Baseline)
	return nil
}

func specFromSnapshot(snapshot strategystore.Snapshot) config.LambdaSpec {
	spec := config.LambdaSpec{
		OriginID: snapshot.OriginID, ID: snapshot.ID,
		Strategy:        config.LambdaStrategySpec{Identifier: snapshot.Strategy.Identifier, Config: copyMap(snapshot.Strategy.Config), Selector: snapshot.Strategy.Selector, Tag: snapshot.Strategy.Tag, Hash: snapshot.Strategy.Hash, Contract: snapshot.Strategy.Contract},
		Providers:       append([]string(nil), snapshot.Providers...),
		ProviderSymbols: buildProviderSymbols(snapshot.ProviderSymbols),
	}
	return spec
}

func (m *Manager) hasInstance(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for key := range m.specs {
		if strings.EqualFold(key, id) {
			return true
		}
	}
	return false
}

// IsBaseline reports whether an instance is protected from context replacement.
func (m *Manager) IsBaseline(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.baseline[config.ResourceKey(id)]
	return ok
}

// IsDynamic reports whether an instance was created by the control plane.
func (m *Manager) IsDynamic(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.dynamicInstances[config.ResourceKey(id)]
	return ok
}
