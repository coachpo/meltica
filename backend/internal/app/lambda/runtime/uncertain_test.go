package runtime

import (
	"context"
	"errors"
	"testing"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/strategystore"
)

// The write is visible in storage but its confirmation was lost.
type lostInstanceWrite struct {
	recordingStrategyStore
	lose func(strategystore.Snapshot) bool
}

func (s *lostInstanceWrite) Save(ctx context.Context, snap strategystore.Snapshot) error {
	if err := s.recordingStrategyStore.Save(ctx, snap); err != nil {
		return err
	}
	if s.lose != nil && s.lose(snap) {
		s.lose = nil
		return contextstore.ErrUnverified
	}
	return nil
}

func TestUnknownActivationDoesNotRestartOrOverwritePreviousSettings(t *testing.T) {
	store := new(lostInstanceWrite)
	m, _, _, spec := managedRoutes(t, store)
	t.Cleanup(m.Wait)
	store.lose = func(row strategystore.Snapshot) bool { return row.Running }
	spec.Strategy.Config["logger_prefix"] = "changed"
	before := len(store.saved)
	err := m.Update(t.Context(), spec)
	if !errors.Is(err, contextstore.ErrUnverified) {
		t.Fatalf("activation not reported as unknown: %v", err)
	}
	state, ok := m.Instance(spec.ID)
	if !ok || state.Running {
		t.Error("previous VM restarted after an unverified activation")
	}
	latest := store.saved[len(store.saved)-1]
	if len(store.saved) != before+2 || !latest.Running || latest.Strategy.Config["logger_prefix"] != "changed" {
		t.Errorf("unknown commit overwritten: %d writes after edit, stored setting %v", len(store.saved)-before, latest.Strategy.Config["logger_prefix"])
	}
}

func TestRollbackCannotRestartAfterUnverifiedRouteCleanup(t *testing.T) {
	store := new(recordingStrategyStore)
	m, reg, _, spec := managedRoutes(t, store)
	t.Cleanup(m.Wait)
	reg.stopErr = contextstore.ErrUnverified
	before := len(store.saved)
	err := m.ReplaceDynamic(t.Context(), nil, contextstore.Replacement{}, func(contextstore.Replacement) error {
		t.Fatal("commit entered after unverified cleanup")
		return nil
	})
	if !errors.Is(err, contextstore.ErrUnverified) || !m.RestoreUncertain() {
		t.Errorf("unverified restore not isolated: %v", err)
	}
	if state, _ := m.Instance(spec.ID); state.Running || len(store.saved) != before {
		t.Fatal("reactivated a strategy with unknown routes")
	}
}

func TestStopDoesNotFollowUnverifiedCleanupWithAWrite(t *testing.T) {
	store := new(recordingStrategyStore)
	m, reg, _, spec := managedRoutes(t, store)
	t.Cleanup(m.Wait)
	reg.stopErr = contextstore.ErrUnverified
	before := len(store.saved)
	if err := m.Stop(spec.ID); !errors.Is(err, contextstore.ErrUnverified) {
		t.Fatal(err)
	}
	if state, _ := m.Instance(spec.ID); state.Running || !state.PendingStop || len(store.saved) != before {
		t.Errorf("unknown route persisted as stopped: running=%t pending=%t writes=%d", state.Running, state.PendingStop, len(store.saved)-before)
	}
}

func TestVerifiedRollbackCanRestartPreviousSettings(t *testing.T) {
	store := new(failingStrategyStore)
	m, reg, _, spec := managedRoutes(t, store)
	t.Cleanup(m.Wait)
	first, _ := m.Instance(spec.ID)
	fail := new(failedRegistration)
	fail.RouteRegistrar = reg
	m.registrar = fail
	spec.Strategy.Config["logger_prefix"] = "changed"
	if err := m.Update(t.Context(), spec); err == nil || !errors.Is(err, contextstore.ErrNotApplied) {
		t.Fatal(err)
	}
	if active, ok := m.Instance(spec.ID); !ok || !active.Running || active.OriginID != first.OriginID || active.Strategy.Config["logger_prefix"] != "[test]" {
		t.Fatal("a confirmed rejection did not restore the old VM")
	}
}

type failedRegistration struct {
	RouteRegistrar
	rejected bool
}

func (f *failedRegistration) RegisterLambdaBatch(ctx context.Context, batch []dispatcher.LambdaBatchRegistration) error {
	if !f.rejected {
		f.rejected = true
		return contextstore.ErrNotApplied
	}
	return f.RouteRegistrar.RegisterLambdaBatch(ctx, batch)
}
