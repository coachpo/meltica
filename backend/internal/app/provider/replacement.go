package provider

import (
	"context"
	"fmt"
	"sort"

	"github.com/google/uuid"

	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/infra/config"
)

// PlanReplacement validates the entire import, including removals, without
// exposing the stored connection secrets to a caller.
func (m *Manager) PlanReplacement(input []config.ProviderSpec, baseline map[string]struct{}) (contextstore.Replacement, error) {
	var plan contextstore.Replacement
	m.mu.RLock()
	defer m.mu.RUnlock()
	targets := make(map[string]string, len(input))
	for _, item := range input {
		spec := normalizeProviderSpec(SanitizeProviderSpec(item))
		if err := ValidateSpec(spec); err != nil {
			return plan, err
		}
		key := config.ResourceKey(spec.Name)
		if _, ok := baseline[key]; ok {
			return plan, fmt.Errorf("cannot replace baseline provider %s", spec.Name)
		}
		if _, dup := targets[key]; dup {
			return plan, fmt.Errorf("duplicate provider name %s", spec.Name)
		}
		if !m.registry.HasAdapter(spec.Adapter) {
			return plan, fmt.Errorf("provider adapter %q not registered", spec.Adapter)
		}
		if nested, exists := spec.Config["config"]; exists {
			if _, ok := nested.(map[string]any); !ok {
				return plan, fmt.Errorf("provider %s: config must be an object", spec.Name)
			}
		}
		if err := m.registry.wallet(spec.Adapter).normalize(spec.Config); err != nil {
			return plan, err
		}
		targets[key] = spec.Name
		plan.Providers = append(plan.Providers, snapshotFor(spec, StatusStopped))
	}
	for name, state := range m.states {
		key := config.ResourceKey(name)
		if _, skip := baseline[key]; skip {
			continue
		}
		if state.status == StatusStarting {
			return plan, fmt.Errorf("provider %s is starting: %w", name, ErrProviderStarting)
		}
		if target, keep := targets[key]; !keep {
			plan.RemoveProviders = append(plan.RemoveProviders, name)
		} else if target != name {
			return plan, fmt.Errorf("provider name differs only in case: %s", name)
		}
	}
	sort.Strings(plan.RemoveProviders)
	return plan, nil
}

// CommitReplacement publishes stopped providers only after the combined
// provider/instance transaction succeeds. The caller has drained dependents.
func (m *Manager) CommitReplacement(ctx context.Context, plan contextstore.Replacement, store contextstore.Store) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: replace providers: %w", contextstore.ErrNotApplied, err)
	}
	m.mu.RLock()
	for _, state := range m.states {
		if state.pendingStop {
			m.mu.RUnlock()
			return fmt.Errorf("%w: %w", contextstore.ErrNotApplied, ErrStopPending)
		}
	}
	for i, item := range plan.Providers {
		if state := m.states[item.Name]; state != nil && state.spec.Adapter == item.Adapter {
			plan.Providers[i].Config = preserveCredentials(state.spec.Config, item.Config)
		}
	}
	m.mu.RUnlock()
	if store != nil {
		if err := store.Replace(ctx, plan); err != nil {
			return fmt.Errorf("replace providers: %w", err)
		}
	} else if m.persistence != nil {
		return contextstore.ErrNotApplied
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, name := range plan.RemoveProviders {
		m.stopProviderLocked(m.states[name])
		delete(m.states, name)
	}
	for _, item := range plan.Providers {
		if store != nil {
			m.warnRawSecretProviderConfigPersisted(item)
		}
		m.stopProviderLocked(m.states[item.Name])
		state := new(providerState)
		state.revision = uuid.NewString()
		state.spec = config.ProviderSpec{Name: item.Name, Adapter: item.Adapter, Config: item.Config}
		state.status = StatusStopped
		m.states[item.Name] = state
	}
	return nil
}

// QuiesceReplacement drops the dynamic connections in the plan without
// writing to a database that may already belong to a different gateway.
func (m *Manager) QuiesceReplacement(plan contextstore.Replacement) {
	m.changes.Lock()
	defer m.changes.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, name := range plan.RemoveProviders {
		m.stopProviderLocked(m.states[name])
	}
	for _, item := range plan.Providers {
		m.stopProviderLocked(m.states[item.Name])
	}
}
