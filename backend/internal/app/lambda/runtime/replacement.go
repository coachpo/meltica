package runtime

import (
	"context"
	"errors"
	"fmt"

	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/infra/config"
)

// ErrResume identifies an import rollback that could not resume a running instance.
var ErrResume = errors.New("failed to resume strategy after restore")

// RestoreUncertain marks this process's dynamic definitions as unsuitable
// for export, execution or new approvals. A fresh gateway reads the settled
// database, not the last-known in-memory settings.
func (m *Manager) RestoreUncertain() bool { return m.restoreUncertain.Load() }

// WithLedger binds an executing gateway to its writer. Both unsubscribing
// before the transaction and resubscribing after a rollback can block.
func (m *Manager) verifyRestoreWriter() error {
	if m.spot == nil {
		return nil
	}
	if err := m.riskManager.VerifyWriter(m.lifecycleCtx); err != nil {
		return fmt.Errorf("%w: %w", contextstore.ErrUnverified, err)
	}
	return nil
}

// ReplaceDynamic resolves every revision before interrupting any callbacks.
// commit installs the provider side and writes the combined plan atomically.
// Only an explicit ErrNotApplied permits restarting the previous pins.
func (m *Manager) ReplaceDynamic(ctx context.Context, input []config.LambdaSpec, plan contextstore.Replacement, commit func(contextstore.Replacement) error) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	if m.RestoreUncertain() || m.unverified.Any() {
		return contextstore.ErrUnverified
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	targets := make(map[string]string, len(input))
	specs := make([]config.LambdaSpec, 0, len(input))
	for _, item := range input {
		spec, err := m.ResolveSnapshot(item)
		if err != nil {
			return err
		}
		key := config.ResourceKey(spec.ID)
		if m.IsBaseline(spec.ID) {
			return fmt.Errorf("cannot replace baseline instance %s", spec.ID)
		}
		if _, exists := targets[key]; exists {
			return fmt.Errorf("duplicate lambda id %s", spec.ID)
		}
		targets[key] = spec.ID
		previous, _ := m.specForID(spec.ID)
		spec.OriginID = originFor(previous, &spec)
		specs = append(specs, spec)
		plan.Instances = append(plan.Instances, m.snapshot(spec, false, true, false))
	}
	var running []config.LambdaSpec
	for _, current := range m.Instances() {
		if m.IsBaseline(current.ID) {
			continue
		}
		key := config.ResourceKey(current.ID)
		if target, keep := targets[key]; !keep {
			plan.RemoveInstances = append(plan.RemoveInstances, current.ID)
		} else if target != current.ID {
			return fmt.Errorf("instance id differs only in case: %s", current.ID)
		}
		old, _ := m.specForID(current.ID)
		if m.pendingStops[current.ID] {
			return fmt.Errorf("retry pending stop for %s first", current.ID)
		}
		if current.Running {
			running = append(running, old)
		}
	}
	hold := func(cause error) error {
		m.restoreUncertain.Store(true)
		// A detach failure can leave later VMs running. Stop them in
		// memory only: unregistering routes also writes to persistence.
		for _, spec := range running {
			m.drainCallbacks(spec.ID)
		}
		return fmt.Errorf("%w: %w", contextstore.ErrUnverified, cause)
	}
	restart := func(cause error, paused []config.LambdaSpec) error {
		if errors.Is(cause, contextstore.ErrUnverified) {
			return hold(cause)
		}
		for _, spec := range paused {
			if err := m.verifyRestoreWriter(); err != nil {
				return hold(errors.Join(cause, err))
			}
			if err := m.start(m.lifecycleCtx, spec, false); err != nil {
				if errors.Is(err, contextstore.ErrUnverified) {
					return hold(errors.Join(cause, err))
				}
				if lost := m.verifyRestoreWriter(); lost != nil {
					return hold(errors.Join(cause, err, lost))
				}
				// Reconcile the previous running intent with the actual stopped state.
				// Stop remains retryable if either cleanup or persistence is unavailable.
				m.setPendingStop(spec.ID, true)
				cause = errors.Join(cause, fmt.Errorf("%w: %s: %w", ErrResume, spec.ID, err), m.stop(spec))
				if errors.Is(cause, contextstore.ErrUnverified) {
					return hold(cause)
				}
			}
		}
		return cause
	}
	for i, old := range running {
		if err := m.detach(old.ID); err != nil {
			return restart(err, running[:i+1])
		}
	}
	if err := commit(plan); err != nil {
		if errors.Is(err, contextstore.ErrNotApplied) && !errors.Is(err, contextstore.ErrUnverified) {
			return restart(err, running)
		}
		return hold(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range plan.RemoveInstances {
		delete(m.specs, id)
		delete(m.dynamicInstances, config.ResourceKey(id))
	}
	for _, spec := range specs {
		m.publishSpecLocked(spec)
		m.dynamicInstances[config.ResourceKey(spec.ID)] = struct{}{}
	}
	return nil
}
