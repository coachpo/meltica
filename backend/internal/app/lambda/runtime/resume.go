package runtime

import (
	"context"
	"fmt"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/infra/config"
)

// Resume restores startup intent only after all VMs and the combined route
// set have been prepared. On failure the gateway tears down the composition.
func (m *Manager) Resume(ctx context.Context, ids []string, commitRoutes func() error) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	var active, stopped []config.LambdaSpec
	for _, id := range ids {
		spec, err := m.specForID(id)
		if err != nil {
			return err
		}
		ready := true
		for _, name := range spec.Providers {
			if _, ok := m.providers.Provider(name); !ok {
				ready = false
				break
			}
		}
		if ready {
			active = append(active, spec)
		} else {
			stopped = append(stopped, spec)
		}
	}

	prepared := make([]*lambdaInstance, 0, len(active))
	defer func() {
		for _, instance := range prepared {
			instance.close()
		}
	}()
	regs := make([]dispatcher.LambdaBatchRegistration, 0, len(active))
	for _, spec := range active {
		instance, err := m.prepare(ctx, spec)
		if err != nil {
			return err
		}
		prepared = append(prepared, instance)
		regs = append(regs, dispatcher.LambdaBatchRegistration{ID: spec.ID, Routes: buildRouteDeclarations(instance.strat, spec)})
	}
	if len(regs) > 0 {
		if err := m.registrar.RegisterLambdaBatch(ctx, regs); err != nil {
			return fmt.Errorf("restore routes: %w", err)
		}
	}
	if err := commitRoutes(); err != nil {
		return fmt.Errorf("reconcile routes: %w", err)
	}
	// A dynamically added provider is never started implicitly.
	for _, spec := range stopped {
		if err := m.saveState(spec, false); err != nil {
			return err
		}
		m.logger.Printf("strategy %s restored stopped: provider not running", spec.ID)
	}
	for i, spec := range active {
		if err := m.run(spec, prepared[i]); err != nil {
			return err
		}
	}
	prepared = nil
	return nil
}
