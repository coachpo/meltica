package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/app/spending"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/riskstore"
	"github.com/coachpo/meltica/internal/domain/schema"

	"github.com/coachpo/meltica/internal/app/lambda/js"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"

	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/infra/config"
)

func TestExplicitSelectorAndStoppedRefreshSurviveRestart(t *testing.T) {
	store := &recordingStrategyStore{}
	m := newTestManager(t, WithStrategyStore(store))
	ctx := t.Context()
	first, err := m.UpsertStrategy(t.Context(), []byte(managerTagModule), js.Upload{})
	if err != nil {
		t.Fatal(err)
	}
	next, err := stageLatest(t.Context(), m, []byte(strings.ReplaceAll(managerTagModule, "v1.0.0", "v2.0.0")), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RefreshJavaScriptStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AssignStrategyTag(ctx, "tagdemo", "Canary", first.Hash, false, js.TagReview{Verify: t.Context().Err}); err != nil {
		t.Fatal(err)
	}
	spec := baseLambdaSpec()
	spec.Strategy = config.LambdaStrategySpec{Identifier: "tagdemo", Selector: "tagdemo:Canary", Tag: "Canary", Config: map[string]any{"dry_run": true}}
	if _, err := m.Create(spec); err != nil {
		t.Fatal(err)
	}
	snap, ok := m.Instance(spec.ID)
	if !ok || snap.Strategy.Hash != first.Hash || snap.Strategy.Contract != 2 || snap.Strategy.Tag != first.Tag || snap.Strategy.Selector != "tagdemo:Canary" {
		t.Fatalf("wrong selection: %+v", snap.Strategy)
	}
	if len(store.saved) != 1 || !store.saved[0].Dynamic || store.saved[0].Running {
		t.Fatalf("incomplete or duplicate snapshot: %+v", store.saved)
	}
	spec.ID = "pinned"
	spec.Strategy = config.LambdaStrategySpec{Identifier: "tagdemo", Selector: "tagdemo@" + first.Hash, Hash: first.Hash}
	if _, err := m.Create(spec); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AssignStrategyTag(ctx, "tagdemo", "Canary", next.Hash, false, js.TagReview{Verify: t.Context().Err}); err != nil {
		t.Fatal(err)
	}
	recoveredStore := &recordingStrategyStore{}
	recovered, err := NewManager(ctx, config.AppConfig{Risk: managerTestRiskConfig(), Strategies: config.StrategiesConfig{Directory: m.StrategyDirectory()}}, nil, nil, nil, nil, nil, WithStrategyStore(recoveredStore))
	if err != nil {
		t.Fatal(err)
	}
	for _, saved := range store.saved {
		if err := recovered.RestoreSnapshot(saved); err != nil {
			t.Fatal(err)
		}
	}
	restored, ok := recovered.Instance("alpha")
	if !ok || restored.Strategy.Hash != first.Hash || restored.Strategy.Contract != 2 || !recovered.IsDynamic("alpha") || len(recoveredStore.saved) != 0 {
		t.Fatalf("recovery moved or rewrote selection: %+v, writes: %+v", restored, recoveredStore.saved)
	}
	changed := baseLambdaSpec()
	changed.Strategy.Identifier = "tagdemo"
	changed.Strategy.Config = map[string]any{"dry_run": true, "other": 2}
	if err := recovered.Update(ctx, changed); err != nil {
		t.Fatal(err)
	}
	if got, _ := recovered.Instance("alpha"); got.Strategy.Hash != first.Hash || got.Strategy.Selector != "tagdemo:Canary" {
		t.Fatalf("config edit changed selection: %+v", got.Strategy)
	}
	results, err := recovered.RefreshJavaScriptStrategiesWithTargets(ctx, RefreshTargets{Strategies: []string{"tagdemo:Canary"}})
	if err != nil || len(results) != 1 || results[0].Reason != "refreshed" {
		t.Fatalf("targeted refresh %+v: %v", results, err)
	}
	after, _ := recovered.Instance("alpha")
	pinned, _ := recovered.Instance("pinned")
	if after.Strategy.Hash != next.Hash || pinned.Strategy.Hash != first.Hash || recoveredStore.saved[len(recoveredStore.saved)-1].Strategy.Hash != next.Hash {
		t.Fatalf("stopped update lost: %+v, %+v", after, pinned)
	}
	if err := recovered.RemoveStrategy("tagdemo@"+first.Hash, t.Context().Err); err == nil {
		t.Fatal("removed a stopped pin")
	}
}

func TestRejectMismatchedSelectorsBeforeRegistering(t *testing.T) {
	m := newTestManager(t)
	for _, reference := range []string{"noop", "logging:unknown", "logging@sha256:" + strings.Repeat("b", 64), "logging:"} {
		spec := baseLambdaSpec()
		spec.Strategy.Selector = reference
		if _, err := m.Create(spec); err == nil {
			t.Errorf("accepted mismatched or missing selector %q", reference)
		}
		if _, ok := m.Instance(spec.ID); ok {
			t.Fatalf("invalid spec visible after %q", reference)
		}
	}
}

type failingStrategyStore struct {
	recordingStrategyStore
	failure error
}

func (s *failingStrategyStore) Save(ctx context.Context, snap strategystore.Snapshot) error {
	if s.failure != nil {
		return s.failure
	}
	return s.recordingStrategyStore.Save(ctx, snap)
}
func (s *failingStrategyStore) Delete(ctx context.Context, id string) error {
	if s.failure != nil {
		return s.failure
	}
	return s.recordingStrategyStore.Delete(ctx, id)
}

func TestFailedStrategyWritesDoNotPublishState(t *testing.T) {
	offline := errors.New("offline")
	store := &failingStrategyStore{failure: offline}
	m := newTestManager(t, WithStrategyStore(store))
	spec := baseLambdaSpec()
	if _, err := m.Create(spec); !errors.Is(err, offline) {
		t.Fatalf("create did not report failure: %v", err)
	}
	if _, ok := m.Instance(spec.ID); ok {
		t.Fatal("unpersisted instance visible")
	}
	store.failure = nil
	if _, err := m.Create(spec); err != nil {
		t.Fatal(err)
	}
	store.failure = offline
	spec.Strategy.Config = map[string]any{"logger_prefix": "new"}
	if err := m.Update(t.Context(), spec); !errors.Is(err, offline) {
		t.Fatalf("update did not report failure: %v", err)
	}
	if err := m.Remove(spec.ID); !errors.Is(err, offline) {
		t.Fatalf("delete did not report failure: %v", err)
	}
	if got, ok := m.Instance(spec.ID); !ok || got.Strategy.Config["logger_prefix"] != "[test]" {
		t.Fatalf("failed writes leaked: %+v", got)
	}
}

func TestConcurrentStartAndRejectedHotUpdate(t *testing.T) {
	m := newTestManager(t)
	m.providers = testProviderCatalog{}
	m.bus = eventbus.NewMemoryBus(eventbus.MemoryConfig{})
	t.Cleanup(m.bus.Close)
	ctx := t.Context()
	spec := baseLambdaSpec()
	initial, err := m.Create(spec)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for range cap(results) {
		wg.Go(func() { <-start; results <- m.Start(ctx, spec.ID) })
	}
	close(start)
	wg.Wait()
	close(results)
	count := 0
	for err := range results {
		if err == nil {
			count++
		} else if !errors.Is(err, ErrInstanceAlreadyRunning) {
			t.Errorf("start: %v", err)
		}
	}
	if count != 1 {
		t.Fatalf("started the same strategy %d times", count)
	}
	t.Cleanup(func() { _ = m.Stop(spec.ID) })
	bad := strings.ReplaceAll(managerTagModule, "tagdemo", "logging")
	bad = strings.Replace(bad, "return {};", "throw new Error('cannot initialize this revision');", 1)
	if _, err := stageLatest(ctx, m, []byte(bad), "logging"); err != nil {
		t.Fatal(err)
	}
	if err := m.RefreshJavaScriptStrategies(ctx); err == nil || !strings.Contains(err.Error(), "cannot initialize") {
		t.Fatalf("failed refresh was reported as success: %v", err)
	}
	current, _ := m.Instance(spec.ID)
	if !current.Running || current.Strategy.Hash != initial.Strategy.Hash {
		t.Fatalf("bad refresh disconnected running revision: %+v", current)
	}
	good := strings.ReplaceAll(managerTagModule, "tagdemo", "logging")
	res, err := stageLatest(ctx, m, []byte(good), "logging")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RefreshJavaScriptStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	latest, _ := m.Instance(spec.ID)
	if !latest.Running || latest.Strategy.Hash != res.Hash || latest.Usage.Count != 1 {
		t.Fatalf("successful refresh did not move pin: %+v", latest)
	}
	if err := m.Stop(spec.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(spec.ID); !errors.Is(err, ErrInstanceNotRunning) {
		t.Fatalf("second stop: %v", err)
	}
}

func TestReplaceDynamicRetainsIdentityAndRejectsBadPin(t *testing.T) {
	store := &recordingStrategyStore{}
	m := newTestManager(t, WithStrategyStore(store))
	spec := baseLambdaSpec()
	if _, err := m.Create(spec); err != nil {
		t.Fatal(err)
	}
	spec.Strategy.Selector = "logging@sha256:" + strings.Repeat("b", 64)
	commit := func(plan contextstore.Replacement) error {
		if len(plan.RemoveInstances) > 0 || len(plan.Instances) != 1 {
			t.Fatal("restore did not upsert single instance")
		}
		return store.Save(t.Context(), plan.Instances[0])
	}
	if err := m.ReplaceDynamic(t.Context(), []config.LambdaSpec{spec}, contextstore.Replacement{}, commit); err == nil {
		t.Fatal("missing hash replaced instance")
	}
	spec.Strategy.Selector = ""
	spec.ProviderSymbols = map[string]config.ProviderSymbols{"new": {Symbols: []string{"ETH-USDT"}}}
	if err := m.ReplaceDynamic(t.Context(), []config.LambdaSpec{spec}, contextstore.Replacement{}, commit); err != nil {
		t.Fatal(err)
	}
	if len(store.deleted) > 0 || len(store.saved) != 2 || store.saved[1].Running || store.saved[1].Providers[0] != "new" {
		t.Fatal("same-ID restore deleted or restarted a previous instance")
	}
}

func TestStopCanRetryOnlyTheFailedPersistence(t *testing.T) {
	store := &failingStrategyStore{}
	m := newTestManager(t, WithStrategyStore(store))
	m.providers = testProviderCatalog{}
	m.bus = eventbus.NewMemoryBus(eventbus.MemoryConfig{})
	t.Cleanup(m.bus.Close)
	spec := baseLambdaSpec()
	if _, err := m.Create(spec); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(t.Context(), spec.ID); err != nil {
		t.Fatal(err)
	}
	store.failure = errors.New("offline")
	if err := m.Stop(spec.ID); !errors.Is(err, store.failure) {
		t.Fatalf("expected persistence failure: %v", err)
	}
	if snap, _ := m.Instance(spec.ID); snap.Running || !snap.PendingStop || !m.Instances()[0].PendingStop {
		t.Fatal("failed durable stop not exposed", snap)
	}
	store.failure = nil
	if err := m.Stop(spec.ID); err != nil {
		t.Fatalf("retry durable stop: %v", err)
	}
	if store.saved[len(store.saved)-1].Running || m.Instances()[0].PendingStop {
		t.Fatal("retry did not persist stopped state")
	}
	if err := m.Stop(spec.ID); !errors.Is(err, ErrInstanceNotRunning) {
		t.Fatalf("normal duplicate stop: %v", err)
	}
}

func TestRefreshAliasRetryAndLatestIsolation(t *testing.T) {
	m := newTestManager(t)
	ctx := t.Context()
	one, err := m.UpsertStrategy(ctx, []byte(managerTagModule), js.Upload{})
	if err != nil {
		t.Fatal(err)
	}
	two, err := stageLatest(ctx, m, []byte(strings.ReplaceAll(managerTagModule, "v1.0.0", "v2.0.0")), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RefreshJavaScriptStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AssignStrategyTag(ctx, "tagdemo", "stable", two.Hash, false, js.TagReview{Verify: t.Context().Err}); err != nil {
		t.Fatal(err)
	}
	for id, selector := range map[string]string{"stable": "tagdemo:stable", "latest": "tagdemo:latest", "bare": "tagdemo"} {
		spec := baseLambdaSpec()
		spec.ID = id
		spec.Strategy = config.LambdaStrategySpec{Identifier: "tagdemo", Selector: selector}
		if _, err := m.Create(spec); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.AssignStrategyTag(ctx, "tagdemo", "stable", one.Hash, false, js.TagReview{Verify: t.Context().Err}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AssignStrategyTag(ctx, "tagdemo", "latest", one.Hash, true, reviewForTag(t, m)); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"stable": two.Hash, "bare": one.Hash, "latest": one.Hash} {
		if got, _ := m.Instance(id); got.Strategy.Hash != want {
			t.Errorf("%s unexpectedly selected %s", id, got.Strategy.Hash)
		}
	}
	if _, err := m.AssignStrategyTag(ctx, "tagdemo", "stable", one.Hash, true, reviewForTag(t, m)); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Instance("stable"); got.Strategy.Hash != one.Hash {
		t.Fatal("same-target refresh did not move pin")
	}
}

type retryRegistrar struct {
	*dispatcher.Registrar
	stopErr, startErr error
}

func (r *retryRegistrar) RegisterLambdaBatch(ctx context.Context, regs []dispatcher.LambdaBatchRegistration) error {
	if r.startErr != nil {
		return r.startErr
	}
	return r.Registrar.RegisterLambdaBatch(ctx, regs)
}

func (r *retryRegistrar) UnregisterLambda(ctx context.Context, id string) error {
	if r.stopErr != nil {
		return r.stopErr
	}
	return r.Registrar.UnregisterLambda(ctx, id)
}

func managedRoutes(t *testing.T, store strategystore.Store) (*Manager, *retryRegistrar, *dispatcher.Table, config.LambdaSpec) {
	t.Helper()
	m := newTestManager(t, WithStrategyStore(store))
	m.providers = testProviderCatalog{}
	m.bus = eventbus.NewMemoryBus(eventbus.MemoryConfig{})
	t.Cleanup(m.bus.Close)
	table := dispatcher.NewTable()
	reg := &retryRegistrar{Registrar: dispatcher.NewRegistrar(table, nil)}
	m.registrar = reg
	spec := baseLambdaSpec()
	if _, err := m.Create(spec); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(t.Context(), spec.ID); err != nil {
		t.Fatal(err)
	}
	if len(table.Routes()) == 0 {
		t.Fatal("expected a registered route")
	}
	return m, reg, table, spec
}

func TestPendingRouteCleanupCannotBeLostOnUpdate(t *testing.T) {
	m, reg, table, spec := managedRoutes(t, &recordingStrategyStore{})
	reg.stopErr = errors.New("route busy")
	if err := m.Stop(spec.ID); !errors.Is(err, reg.stopErr) {
		t.Fatalf("missing route failure: %v", err)
	}
	if err := m.Update(t.Context(), spec); err == nil {
		t.Error("allowed update with pending stop")
	}
	if err := m.Remove(spec.ID); !errors.Is(err, reg.stopErr) {
		t.Errorf("removed with unacknowledged cleanup: %v", err)
	}
	reg.stopErr = nil
	if err := m.Remove(spec.ID); err != nil {
		t.Fatal(err)
	}
	if len(table.Routes()) != 0 {
		t.Fatal("orphaned subscription")
	}
}

func TestFailedRestoreCanReconcileFailedResume(t *testing.T) {
	store := &failingStrategyStore{}
	m, reg, _, spec := managedRoutes(t, store)
	broken := errors.New("connection down")
	err := m.ReplaceDynamic(t.Context(), nil, contextstore.Replacement{}, func(contextstore.Replacement) error {
		store.failure = broken
		reg.startErr = errors.New("failed reconnect")
		return contextstore.ErrNotApplied
	})
	if !errors.Is(err, reg.startErr) || !errors.Is(err, broken) {
		t.Errorf("lost restart failure: %v", err)
	}
	store.failure = nil
	if err := m.Stop(spec.ID); err != nil {
		t.Fatal(err)
	}
	if store.saved[len(store.saved)-1].Running {
		t.Fatal("stale running intent")
	}
}

func TestFailedStartRetriesRegistrationCompensation(t *testing.T) {
	m, reg, _, spec := managedRoutes(t, &recordingStrategyStore{})
	if err := m.Stop(spec.ID); err != nil {
		t.Fatal(err)
	}
	reg.startErr = errors.New("route failed midway")
	reg.stopErr = errors.New("undo not acknowledged")
	err := m.Start(t.Context(), spec.ID)
	if !errors.Is(err, reg.startErr) || !errors.Is(err, reg.stopErr) {
		t.Fatalf("incomplete compensation failure: %v", err)
	}
	if err := m.Remove(spec.ID); !errors.Is(err, reg.stopErr) {
		t.Fatalf("orphan route allowed: %v", err)
	}
	reg.stopErr = nil
	if err := m.Remove(spec.ID); err != nil {
		t.Fatal(err)
	}
}

func TestNoVMActiveUntilRouteProjectionCommits(t *testing.T) {
	m, _, table, spec := managedRoutes(t, &recordingStrategyStore{})
	if err := m.Stop(spec.ID); err != nil {
		t.Fatal(err)
	}
	offline := errors.New("route projection offline")
	err := m.Resume(t.Context(), []string{spec.ID}, func() error {
		item, ok := m.Instance(spec.ID)
		if !ok || item.Running || len(table.Routes()) == 0 {
			t.Fatal("expected prepared routes without active VM")
		}
		return offline
	})
	if !errors.Is(err, offline) {
		t.Fatalf("missing projection failure: %v", err)
	}
	if item, _ := m.Instance(spec.ID); item.Running {
		t.Fatal("running after failed boot")
	}
}

func TestWorkingOrderRemainsWithOriginalOwnerOnRefreshAndRecreation(t *testing.T) {
	ctx := t.Context()
	m := newTestManager(t)
	first, err := m.UpsertStrategy(ctx, []byte(managerTagModule), js.Upload{})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RefreshJavaScriptStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	spec := baseLambdaSpec()
	spec.Strategy = config.LambdaStrategySpec{Identifier: "tagdemo", Config: map[string]any{}}
	if _, err := m.Create(spec); err != nil {
		t.Fatal(err)
	}
	original, _ := m.Instance(spec.ID)
	if err := m.riskManager.Restore(orderstore.Exposure{Open: []orderstore.Reservation{
		{Key: orderstore.Key{ClientOrderID: "order-1", Provider: "okx-spot", Symbol: "BTC-USDT"}, OriginID: original.OriginID, StrategyInstance: spec.ID, Side: "Buy", Quantity: "1", Filled: "0", Price: "10", State: "PENDING"},
	}}); err != nil {
		t.Fatal(err)
	}
	spec.Strategy.Config["key"] = "value"
	if err := m.Update(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if snap, _ := m.Instance(spec.ID); snap.OriginID != original.OriginID || snap.OpenOrders != 1 || snap.Strategy.Hash != first.Hash || snap.Strategy.Config["key"] != "value" {
		t.Fatal(snap)
	}
	next, err := stageLatest(ctx, m, []byte(strings.ReplaceAll(managerTagModule, "v1.0.0", "v2.0.0")), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RefreshJavaScriptStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	swapped, _ := m.Instance(spec.ID)
	if swapped.OriginID == original.OriginID || swapped.OpenOrders != 0 || swapped.Strategy.Hash != next.Hash {
		t.Fatal(swapped)
	}
	if err := m.Remove(spec.ID); err != nil {
		t.Fatal(err)
	}
	recreated, err := m.Create(spec)
	if err != nil || recreated.OriginID == swapped.OriginID || recreated.OriginID == original.OriginID || recreated.OpenOrders != 0 {
		t.Fatal(recreated, err)
	}
	if _, state := m.RiskSnapshot(); state.Reservations != 1 {
		t.Fatal("old commitment released", state)
	}
	report := schema.ExecReportPayload{ClientOrderID: "order-1", State: schema.ExecReportStateEXPIRED}
	if m.riskManager.HandleExecution(recreated.OriginID, "okx-spot", "BTC-USDT", report) {
		t.Fatal("new VM owned old order")
	}
	if !m.riskManager.HandleExecution(original.OriginID, "okx-spot", "BTC-USDT", report) {
		t.Fatal("lost commitment")
	}
}

func TestEquivalentNormalizedScopeRetainsIdentityAndOrdering(t *testing.T) {
	m := newTestManager(t)
	spec := baseLambdaSpec()
	spec.ProviderSymbols["okx-spot"] = config.ProviderSymbols{Symbols: []string{"X-Y", "A-B"}}
	original, err := m.Create(spec)
	if err != nil {
		t.Fatal(err)
	}
	spec.ProviderSymbols["okx-spot"] = config.ProviderSymbols{Symbols: []string{" a-b ", "x-y", "A-B"}}
	check := func() {
		t.Helper()
		current, ok := m.Instance(spec.ID)
		if !ok || current.OriginID != original.OriginID || strings.Join(current.ProviderSymbols["okx-spot"].Symbols, ",") != "X-Y,A-B" {
			t.Fatal("order owner changed", current)
		}
	}
	if err := m.Update(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	check()
	if err := m.ReplaceDynamic(t.Context(), []config.LambdaSpec{spec}, contextstore.Replacement{}, func(contextstore.Replacement) error { return nil }); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestEditorStopsForDigestChangeButConfigAndExplicitRefreshStayActive(t *testing.T) {
	ctx := t.Context()
	store := &recordingStrategyStore{}
	m, _, table, spec := managedRoutes(t, store)
	first, err := m.UpsertStrategy(ctx, []byte(managerTagModule), js.Upload{})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RefreshJavaScriptStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	spec.Strategy = config.LambdaStrategySpec{Identifier: "tagdemo", Config: map[string]any{"dry_run": true}}
	if err := m.Update(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, spec.ID); err != nil {
		t.Fatal(err)
	}
	old, _ := m.Instance(spec.ID)
	spec.Strategy.Config["additional"] = 1
	if err := m.Update(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if row, _ := m.Instance(spec.ID); !row.Running || row.OriginID != old.OriginID || row.Strategy.Config["additional"] != 1 {
		t.Fatal("config-only edit", row)
	}
	next, err := stageLatest(ctx, m, []byte(strings.ReplaceAll(managerTagModule, "v1.0.0", "v2.0.0")), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RefreshJavaScriptStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	updated, _ := m.Instance(spec.ID)
	if !updated.Running || updated.Strategy.Hash != next.Hash || updated.OriginID == old.OriginID || len(table.Routes()) == 0 {
		t.Fatal("reviewed refresh", updated)
	}
	spec.Strategy.Selector = "tagdemo:missing"
	if err := m.Update(ctx, spec); err == nil {
		t.Fatal("missing tag accepted")
	}
	if item, _ := m.Instance(spec.ID); !item.Running || item.OriginID != updated.OriginID {
		t.Fatal("invalid edit disrupted active owner", item)
	}
	spec.Strategy.Selector = "tagdemo@" + first.Hash
	if err := m.Update(ctx, spec); err != nil {
		t.Fatal(err)
	}
	edited, _ := m.Instance(spec.ID)
	if edited.Running || edited.OriginID == old.OriginID || edited.OriginID == updated.OriginID || edited.Strategy.Hash != first.Hash || len(table.Routes()) != 0 || store.saved[len(store.saved)-1].Running {
		t.Fatal("edited digest should wait for separate approval", edited)
	}
}

func TestRefreshRejectsInvalidInputsBeforeSwitchingOrSavingRevision(t *testing.T) {
	ctx := t.Context()
	store := &recordingStrategyStore{}
	m := newTestManager(t, WithStrategyStore(store))
	m.providers = testProviderCatalog{}
	m.bus = eventbus.NewMemoryBus(eventbus.MemoryConfig{})
	t.Cleanup(m.bus.Close)
	first, err := m.UpsertStrategy(ctx, []byte(managerTagModule), js.Upload{})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RefreshJavaScriptStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	before := map[string]string{}
	for _, id := range []string{"online", "offline"} {
		spec := baseLambdaSpec()
		spec.ID = id
		spec.Strategy = config.LambdaStrategySpec{Identifier: "tagdemo", Config: map[string]any{"wait": "invalid"}}
		row, err := m.Create(spec)
		if err != nil {
			t.Fatal(err)
		}
		before[id] = row.OriginID
	}
	if err := m.Start(ctx, "online"); err != nil {
		t.Fatal(err)
	}
	writes := len(store.saved)
	source := strings.ReplaceAll(managerTagModule, "v1.0.0", "v2.0.0")
	source = strings.Replace(source, "config: []", `config: [{name:"wait", type:"duration", required:true}]`, 1)
	if _, err := stageLatest(ctx, m, []byte(source), ""); err != nil {
		t.Fatal(err)
	}
	refreshErr := m.RefreshJavaScriptStrategies(ctx)
	if refreshErr == nil || !strings.Contains(refreshErr.Error(), "wait") {
		t.Fatal("incompatible metadata silently accepted", refreshErr)
	}
	var partial *IncompleteRefreshError
	if !errors.As(refreshErr, &partial) || partial.Results == nil || len(partial.Results) != 0 || len(partial.Issues) != 2 {
		t.Fatal("missing post-publication receipt", refreshErr)
	}
	for _, issue := range partial.Issues {
		if issue.Stage != "configuration" || issue.Setting != "wait" || issue.PreviousHash != first.Hash || issue.Selector != "tagdemo" || before[issue.Instance] == "" {
			t.Fatal("wrong refresh issue", issue)
		}
	}
	for id, owner := range before {
		row, _ := m.Instance(id)
		if row.Strategy.Hash != first.Hash || row.OriginID != owner || row.Running != (id == "online") || len(store.saved) != writes {
			t.Fatal("unsafe refresh", row)
		}
	}
	if err := m.Stop("online"); err != nil {
		t.Fatal(err)
	}
}

func TestTagCannotRefreshAnotherStrategyByBareHash(t *testing.T) {
	m := newTestManager(t)
	ctx := t.Context()
	stage := func(name, version string) js.ModuleResolution {
		src := strings.NewReplacer("tagdemo", name, "v1.0.0", version).Replace(managerTagModule)
		item, err := stageLatest(ctx, m, []byte(src), "")
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	from := stage("tagdemo", "v1.0.0")
	other := stage("sha256", "v1.0.0")
	if err := m.RefreshJavaScriptStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	spec := baseLambdaSpec()
	spec.Strategy = config.LambdaStrategySpec{Identifier: "tagdemo", Selector: "tagdemo:latest"}
	if _, err := m.Create(spec); err != nil {
		t.Fatal(err)
	}
	stage("tagdemo", "v2.0.0")
	tag := strings.ToUpper(strings.TrimPrefix(from.Hash, "sha256:"))
	if _, err := m.AssignStrategyTag(ctx, "sha256", tag, other.Hash, true, reviewForTag(t, m)); err == nil {
		t.Error("allowed alias that resolves to a different strategy")
	}
	if got, _ := m.Instance(spec.ID); got.Strategy.Hash != from.Hash {
		t.Errorf("unrelated tag assignment switched %s to %s", spec.ID, got.Strategy.Hash)
	}
	if got, _, err := m.RegistryExport(); err != nil || got["sha256"].Tags[tag] != "" {
		t.Fatal("ambiguous tag persisted", err)
	}
	if _, err := m.AssignStrategyTag(ctx, "sha256", "digest-"+tag, other.Hash, true, reviewForTag(t, m)); err != nil {
		t.Fatal("ordinary tag rejected", err)
	}
}

type loseWriterOnDetach struct {
	RouteRegistrar
	lose func()
	fail bool
}

func (r loseWriterOnDetach) UnregisterLambda(ctx context.Context, id string) error {
	r.lose()
	if r.fail {
		return errors.New("detach unavailable")
	}
	return r.RouteRegistrar.UnregisterLambda(ctx, id)
}

func TestRestoreNeverResumesAfterLosingWriterWhileDraining(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("detach_error_%t", fail), func(t *testing.T) {
			store := new(recordingStrategyStore)
			gate, err := risk.Open(t.Context(), risk.Limits{}, new(restoreGate))
			if err != nil {
				t.Fatal(err)
			}
			accounts := &ledger.Ledger{Risk: gate, Orders: callbackAccounts{}}
			m := newTestManager(t, WithStrategyStore(store), WithLedger(accounts, spending.New(callbackDebits{}, gate.PendingIDs, gate.VerifyWriter)))
			m.providers = testProviderCatalog{}
			m.bus = eventbus.NewMemoryBus(eventbus.MemoryConfig{})
			t.Cleanup(m.bus.Close)
			t.Cleanup(m.Wait)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			m.registrar = loseWriterOnDetach{RouteRegistrar: dispatcher.NewRegistrar(dispatcher.NewTable(), nil), fail: fail, lose: func() {
				cancel()
				if err := gate.Close(t.Context(), true); err != nil && !errors.Is(err, risk.ErrGateStorage) {
					t.Fatal(err)
				}
			}}
			for _, id := range []string{"a", "b"} {
				spec := baseLambdaSpec()
				spec.ID = id
				if _, err := m.Create(spec); err != nil {
					t.Fatal(err)
				}
				if err := m.Start(t.Context(), id); err != nil {
					t.Fatal(err)
				}
			}
			before := len(store.saved)
			err = m.ReplaceDynamic(ctx, nil, contextstore.Replacement{}, func(contextstore.Replacement) error {
				if ctx.Err() == nil || fail {
					t.Fatal("unexpected transaction")
				}
				return fmt.Errorf("%w: %w", contextstore.ErrNotApplied, ctx.Err())
			})
			if !errors.Is(err, contextstore.ErrUnverified) || !m.RestoreUncertain() {
				t.Errorf("continued without the writer: %v", err)
			}
			for _, x := range m.Instances() {
				if x.Running {
					t.Errorf("%s still active after losing the writer", x.ID)
				}
				if err := m.Start(t.Context(), x.ID); !errors.Is(err, contextstore.ErrUnverified) {
					t.Errorf("stale start: %v", err)
				}
			}
			if len(store.saved) != before {
				t.Fatal("wrote an obsolete restart intent")
			}
		})
	}
}

func TestBackupPredatingContractSelectionCannotSwitchTheRuntimeOfAStoredHash(t *testing.T) {
	m := newTestManager(t)
	code, err := m.UpsertStrategy(t.Context(), []byte(managerTagModule), js.Upload{})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RefreshJavaScriptStrategies(t.Context()); err != nil {
		t.Fatal(err)
	}
	spec := baseLambdaSpec()
	spec.Strategy = config.LambdaStrategySpec{Identifier: "tagdemo", Hash: code.Hash, Tag: code.Tag, Config: map[string]any{}}
	wrote := false
	err = m.ReplaceDynamic(t.Context(), []config.LambdaSpec{spec}, contextstore.Replacement{}, func(contextstore.Replacement) error { wrote = true; return nil })
	if err == nil || wrote {
		t.Fatalf("restored a contract 1 pin against a different API: %v, committed=%v", err, wrote)
	}
	for _, candidate := range []config.LambdaStrategySpec{{Identifier: "tagdemo@" + code.Hash}, {Identifier: "tagdemo", Selector: "tagdemo@" + code.Hash}} {
		legacy := baseLambdaSpec()
		legacy.Strategy = candidate
		if _, err := m.ResolveSnapshot(legacy); !errors.Is(err, js.ErrContractChanged) {
			t.Errorf("restored embedded pin %v with wrong contract: %v", candidate, err)
		}
	}
	spec.Strategy.Contract = 1
	if _, err := m.Create(spec); !errors.Is(err, js.ErrContractChanged) {
		t.Fatal(err)
	}
	spec.Strategy.Contract = 2
	err = m.ReplaceDynamic(t.Context(), []config.LambdaSpec{spec}, contextstore.Replacement{}, func(r contextstore.Replacement) error {
		if len(r.Instances) != 1 || r.Instances[0].Strategy.Contract != 2 || r.Instances[0].Running {
			t.Fatal(r.Instances)
		}
		wrote = true
		return nil
	})
	if err != nil || !wrote {
		t.Fatal("valid pinned restore rejected", err)
	}
	restored, ok := m.Instance(spec.ID)
	if !ok || restored.Strategy.Contract != 2 || restored.Strategy.Hash != code.Hash || restored.Running {
		t.Fatal(restored)
	}

}

type restoreGate struct{}

func (*restoreGate) Open(context.Context) (riskstore.Checkpoint, error) {
	return riskstore.Checkpoint{Revision: "fixture"}, nil
}
func (*restoreGate) Verify(context.Context, string) error             { return nil }
func (*restoreGate) Save(context.Context, riskstore.Checkpoint) error { return nil }
func (*restoreGate) Close(context.Context, bool) error                { return nil }

type loseWriterOnRegistration struct {
	RouteRegistrar
	lose func()
	fail bool
}

func (r loseWriterOnRegistration) RegisterLambdaBatch(ctx context.Context, regs []dispatcher.LambdaBatchRegistration) error {
	r.lose()
	if r.fail {
		return errors.New("registration failed")
	}
	return r.RouteRegistrar.RegisterLambdaBatch(ctx, regs)
}

func TestRestoreVerifiesWriterAfterRouteRegistration(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("registration_error_%t", fail), func(t *testing.T) {
			store := new(recordingStrategyStore)
			gate, err := risk.Open(t.Context(), risk.Limits{}, new(restoreGate))
			if err != nil {
				t.Fatal(err)
			}
			accounts := &ledger.Ledger{Risk: gate, Orders: callbackAccounts{}}
			m := newTestManager(t, WithStrategyStore(store), WithLedger(accounts, spending.New(callbackDebits{}, gate.PendingIDs, gate.VerifyWriter)))
			m.providers = testProviderCatalog{}
			m.bus = eventbus.NewMemoryBus(eventbus.MemoryConfig{})
			t.Cleanup(m.bus.Close)
			t.Cleanup(m.Wait)
			m.registrar = dispatcher.NewRegistrar(dispatcher.NewTable(), nil)
			spec := baseLambdaSpec()
			if _, err := m.Create(spec); err != nil {
				t.Fatal(err)
			}
			if err := m.Start(t.Context(), spec.ID); err != nil {
				t.Fatal(err)
			}
			m.registrar = loseWriterOnRegistration{RouteRegistrar: m.registrar, fail: fail, lose: func() {
				if err := gate.Close(t.Context(), true); err != nil {
					t.Fatal(err)
				}
			}}
			before := len(store.saved)
			err = m.ReplaceDynamic(t.Context(), nil, contextstore.Replacement{}, func(contextstore.Replacement) error { return contextstore.ErrNotApplied })
			if !errors.Is(err, contextstore.ErrUnverified) || !m.RestoreUncertain() {
				t.Errorf("writer lost during compensation: %v", err)
			}
			if m.isRunning(spec.ID) || len(store.saved) != before {
				t.Fatal("unverified registration started or overwrote the instance")
			}
		})
	}
}

func reviewForTag(t *testing.T, m *Manager) js.TagReview {
	t.Helper()
	registry, _, err := m.RegistryExport()
	if err != nil {
		t.Fatal(err)
	}
	return js.TagReview{RegistryRevision: registry.Revision(), Verify: t.Context().Err}
}
