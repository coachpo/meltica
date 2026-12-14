package runtime

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/config"
	strategiestest "github.com/coachpo/meltica/internal/testutil/strategies"
)

func managerTestRiskConfig() schema.RiskConfig {
	return schema.RiskConfig{
		MaxPositionSize:     "10",
		MaxNotionalValue:    "1000",
		NotionalCurrency:    "USD",
		OrderThrottle:       5,
		OrderBurst:          1,
		MaxConcurrentOrders: 0,
		PriceBandPercent:    1,
	}
}

func newTestManager(t *testing.T, opts ...Option) *Manager {
	t.Helper()
	dir := strategiestest.WriteStubStrategies(t)
	cfg := config.AppConfig{
		Strategies: config.StrategiesConfig{
			Directory: dir,
		},
		Risk: managerTestRiskConfig(),
	}
	manager, err := NewManager(t.Context(), cfg, nil, nil, nil, log.New(io.Discard, "", 0), nil, opts...)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	return manager
}

const managerTagModule = `
module.exports = {
  metadata: {
    name: "tagdemo",
    tag: "v1.0.0",
    displayName: "Tag Demo",
    description: "Tag demo",
    config: [],
    events: ["` + string(schema.EventTypeTrade) + `"]
  },
  create: function () {
    return {};
  }
};
`

func TestManagerRefreshJavaScriptStrategies(t *testing.T) {
	dir := t.TempDir()
	initialSource := `module.exports = {
	  metadata: {
	    name: "alpha",
	    tag: "v1.0.0",
	    displayName: "Alpha",
	    description: "Alpha v1",
	    config: [],
	    events: ["Trade"]
	  },
	  create: function () {
	    return {};
  }
};
`
	preloader, err := js.NewLoader(dir)
	if err != nil {
		t.Fatalf("NewLoader: %v", err)
	}
	if _, err := preloader.Store(t.Context(), []byte(initialSource), js.Upload{}); err != nil {
		t.Fatalf("store initial strategy: %v", err)
	}

	cfg := config.AppConfig{
		Environment: config.EnvDev,
		Eventbus:    config.EventbusConfig{BufferSize: 1},
		Pools: config.PoolConfig{
			Event:        config.ObjectPoolConfig{Size: 1, WaitQueueSize: 1},
			OrderRequest: config.ObjectPoolConfig{Size: 1, WaitQueueSize: 1},
		},
		Risk:      managerTestRiskConfig(),
		Telemetry: config.TelemetryConfig{ServiceName: "test"},
		APIServer: config.APIServerConfig{Addr: ":0"},
		Strategies: config.StrategiesConfig{
			Directory: dir,
		},
	}

	mgr, err := NewManager(t.Context(), cfg, nil, nil, nil, log.New(io.Discard, "", 0), nil)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	meta, ok := mgr.StrategyDetail("alpha")
	if !ok {
		t.Fatalf("expected alpha strategy to be registered")
	}
	if meta.DisplayName != "Alpha" {
		t.Fatalf("unexpected display name %q", meta.DisplayName)
	}

	updatedSource := strings.ReplaceAll(initialSource, "Alpha v1", "Alpha v2")
	if _, err := stageLatest(t.Context(), mgr, []byte(updatedSource), ""); err != nil {
		t.Fatalf("UpsertStrategy: %v", err)
	}

	meta, ok = mgr.StrategyDetail("alpha")
	if !ok {
		t.Fatalf("alpha strategy missing after upsert")
	}
	if meta.Description != "Alpha v1" {
		t.Fatalf("expected stale metadata before refresh, got %q", meta.Description)
	}

	if err := mgr.RefreshJavaScriptStrategies(context.Background()); err != nil {
		t.Fatalf("RefreshJavaScriptStrategies: %v", err)
	}

	meta, ok = mgr.StrategyDetail("alpha")
	if !ok {
		t.Fatalf("alpha strategy missing after refresh")
	}
	if meta.Description != "Alpha v2" {
		t.Fatalf("expected refreshed metadata, got %q", meta.Description)
	}

	source, err := mgr.StrategySource("alpha", false)
	if err != nil {
		t.Fatalf("StrategySource: %v", err)
	}
	if !strings.Contains(string(source), "Alpha v2") {
		t.Fatalf("expected updated source, got %q", string(source))
	}
}

func baseLambdaSpec() config.LambdaSpec {
	return config.LambdaSpec{
		ID:        "alpha",
		Strategy:  config.LambdaStrategySpec{Identifier: "logging", Config: map[string]any{"logger_prefix": "[test]"}},
		Providers: []string{"okx-spot"},
		ProviderSymbols: map[string]config.ProviderSymbols{
			"okx-spot": {Symbols: []string{"BTC-USDT"}},
		},
	}
}

type testProviderCatalog struct{ provider.Instance }

func (catalog testProviderCatalog) Provider(string) (provider.Instance, bool) {
	return catalog.Instance, true
}

func TestManagerStrategyPersistenceLifecycle(t *testing.T) {
	store := &recordingStrategyStore{}
	mgr := newTestManager(t, WithStrategyStore(store))
	spec := baseLambdaSpec()

	mgr.bus = eventbus.NewMemoryBus(eventbus.MemoryConfig{})
	mgr.providers = testProviderCatalog{}
	t.Cleanup(mgr.bus.Close)
	if _, err := mgr.Create(spec); err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(store.saved) == 0 {
		t.Fatalf("expected snapshot to be persisted after create")
	}
	initial := store.saved[len(store.saved)-1]
	if initial.Running {
		t.Fatalf("expected initial snapshot to be stopped")
	}

	if err := mgr.Start(t.Context(), spec.ID); err != nil {
		t.Fatal(err)
	}

	if len(store.saved) < 2 {
		t.Fatalf("expected running snapshot to be persisted")
	}
	latest := store.saved[len(store.saved)-1]
	if !latest.Running {
		t.Fatalf("expected latest snapshot to be running")
	}

	if err := mgr.Remove(spec.ID); err != nil {
		t.Fatal(err)
	}
	if len(store.deleted) == 0 || store.deleted[len(store.deleted)-1] != spec.ID {
		t.Fatalf("expected delete call for %s", spec.ID)
	}
}

func TestManagerAssignStrategyTag(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "registry.json"), []byte("{}"), 0o600); err != nil {
		t.Fatalf("write registry stub: %v", err)
	}
	loader, err := js.NewLoader(dir)
	if err != nil {
		t.Fatalf("NewLoader: %v", err)
	}
	if _, err := loader.Store(t.Context(), []byte(managerTagModule), js.Upload{}); err != nil {
		t.Fatalf("Store module: %v", err)
	}
	cfg := config.AppConfig{
		Strategies: config.StrategiesConfig{Directory: dir},
		Risk:       managerTestRiskConfig(),
	}
	mgr, err := NewManager(t.Context(), cfg, nil, nil, nil, log.New(io.Discard, "", 0), nil)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := mgr.RefreshJavaScriptStrategies(context.Background()); err != nil {
		t.Fatalf("Refresh strategies: %v", err)
	}
	res, err := mgr.ResolveStrategySelector("tagdemo")
	if err != nil {
		t.Fatalf("ResolveStrategySelector: %v", err)
	}
	if _, err := mgr.AssignStrategyTag(context.Background(), "tagdemo", "prod", res.Hash, false, js.TagReview{Verify: t.Context().Err}); err != nil {
		t.Fatalf("AssignStrategyTag: %v", err)
	}
	if _, err := mgr.ResolveStrategySelector("tagdemo:prod"); err != nil {
		t.Fatalf("expected prod alias to resolve, got %v", err)
	}
}

func TestManagerDeleteStrategyTagForce(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "registry.json"), []byte("{}"), 0o600); err != nil {
		t.Fatalf("write registry stub: %v", err)
	}
	loader, err := js.NewLoader(dir)
	if err != nil {
		t.Fatalf("NewLoader: %v", err)
	}
	if _, err := loader.Store(t.Context(), []byte(managerTagModule), js.Upload{}); err != nil {
		t.Fatalf("Store v1: %v", err)
	}
	v2Source := strings.Replace(managerTagModule, "v1.0.0", "v2.0.0", 1)
	v2, err := loader.Store(t.Context(), []byte(v2Source), js.Upload{})
	if err != nil {
		t.Fatalf("Store v2: %v", err)
	}
	if _, err := loader.AssignTag("tagdemo", "latest", v2.Hash, js.TagReview{Verify: t.Context().Err}); err != nil {
		t.Fatal(err)
	}
	cfg := config.AppConfig{
		Strategies: config.StrategiesConfig{Directory: dir},
		Risk:       managerTestRiskConfig(),
	}
	mgr, err := NewManager(t.Context(), cfg, nil, nil, nil, log.New(io.Discard, "", 0), nil)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := mgr.RefreshJavaScriptStrategies(context.Background()); err != nil {
		t.Fatalf("Refresh strategies: %v", err)
	}
	if _, err := mgr.DeleteStrategyTag("tagdemo", "v1.0.0", false, t.Context().Err); err == nil {
		t.Fatalf("expected guard rail preventing orphan deletion")
	}
	if _, err := mgr.DeleteStrategyTag("tagdemo", "v1.0.0", true, t.Context().Err); err != nil {
		t.Fatalf("DeleteStrategyTag force: %v", err)
	}
	if _, err := mgr.ResolveStrategySelector("tagdemo:v1.0.0"); err == nil {
		t.Fatalf("expected selector to fail after tag removal")
	}
}

func TestManagerUpdateDefinition(t *testing.T) {
	t.Run("strategy selector resolution", func(t *testing.T) {
		mgr := newTestManager(t)
		resolution, err := mgr.jsLoader.ResolveReference("delay")
		if err != nil {
			t.Fatalf("resolve delay: %v", err)
		}
		hash := resolution.Hash
		canonicalTag := resolution.Tag

		testCases := []struct {
			id         string
			identifier string
			expectTag  string
			expectSel  string
		}{
			{
				id:         "delay-default",
				identifier: "delay",
				expectTag:  canonicalTag,
				expectSel:  "delay",
			},
			{
				id:         "delay-tag",
				identifier: "delay:" + canonicalTag,
				expectTag:  canonicalTag,
				expectSel:  "delay:" + canonicalTag,
			},
			{
				id:         "delay-hash",
				identifier: "delay@" + hash,
				expectTag:  canonicalTag,
				expectSel:  "delay@" + hash,
			},
		}

		for _, tc := range testCases {
			spec := config.LambdaSpec{
				ID: tc.id,
				Strategy: config.LambdaStrategySpec{
					Identifier: tc.identifier,
					Config:     map[string]any{},
				},
				ProviderSymbols: map[string]config.ProviderSymbols{
					"mock": {Symbols: []string{"BTC-USDT"}},
				},
				Providers: []string{"mock"},
			}
			if _, err := mgr.Create(spec); err != nil {
				t.Fatalf("%s: Create: %v", tc.id, err)
			}
			stored, err := mgr.specForID(tc.id)
			if err != nil {
				t.Fatalf("%s: specForID: %v", tc.id, err)
			}
			if stored.Strategy.Hash == "" {
				t.Fatalf("%s: expected hash resolution", tc.id)
			}
			if tc.expectTag != "" && stored.Strategy.Tag != tc.expectTag {
				t.Fatalf("%s: expected tag %s, got %s", tc.id, tc.expectTag, stored.Strategy.Tag)
			}
			if tc.expectSel != "" && stored.Strategy.Selector != tc.expectSel {
				t.Fatalf("%s: expected selector %s, got %s", tc.id, tc.expectSel, stored.Strategy.Selector)
			}
			if tc.identifier == "delay@"+hash && stored.Strategy.Hash != hash {
				t.Fatalf("%s: expected hash %s, got %s", tc.id, hash, stored.Strategy.Hash)
			}
		}
	})

	for name, change := range map[string]func(*config.LambdaSpec){
		"strategy": func(spec *config.LambdaSpec) { spec.Strategy.Identifier = "delay" },
		"providers": func(spec *config.LambdaSpec) {
			spec.ProviderSymbols = map[string]config.ProviderSymbols{"binance-spot": {Symbols: []string{"BTC-USDT"}}}
			spec.Providers = []string{"binance-spot"}
		},
		"scope": func(spec *config.LambdaSpec) {
			spec.ProviderSymbols = map[string]config.ProviderSymbols{"okx-spot": {Symbols: []string{"ETH-USDT"}}}
		},
	} {
		t.Run("replace "+name, func(t *testing.T) {
			store := &recordingStrategyStore{}
			m, _, table, spec := managedRoutes(t, store)
			current, _ := m.Instance(spec.ID)
			change(&spec)
			if err := m.Update(t.Context(), spec); err != nil {
				t.Fatal(err)
			}
			target, ok := m.Instance(spec.ID)
			if !ok || target.OriginID == current.OriginID || target.Strategy.Identifier != spec.Strategy.Identifier || !equalProviderSymbols(target.ProviderSymbols, spec.ProviderSymbols) || target.Running {
				t.Fatalf("incorrect replacement: %+v", target)
			}
			saved := store.saved[len(store.saved)-1]
			if saved.Running || saved.OriginID != target.OriginID || len(table.Routes()) != 0 {
				t.Fatal("replacement auto-started or left a route active", saved)
			}
			if err := m.Start(t.Context(), spec.ID); err != nil {
				t.Fatal(err)
			}
			if next, _ := m.Instance(spec.ID); !next.Running || next.OriginID != target.OriginID || len(table.Routes()) == 0 {
				t.Fatal("explicit restart failed", next)
			}
			if err := m.Stop(spec.ID); err != nil {
				t.Fatal(err)
			}
		})
	}

	t.Run("config mutable", func(t *testing.T) {
		mgr := newTestManager(t)
		spec := baseLambdaSpec()
		if _, err := mgr.Create(spec); err != nil {
			t.Fatalf("register spec: %v", err)
		}

		spec.Strategy.Config = map[string]any{"logger_prefix": "[updated]"}
		if err := mgr.Update(context.Background(), spec); err != nil {
			t.Fatalf("expected config update to succeed, got %v", err)
		}

		snapshot, ok := mgr.Instance(spec.ID)
		if !ok {
			t.Fatalf("instance %s not found after update", spec.ID)
		}
		prefix, ok := snapshot.Strategy.Config["logger_prefix"].(string)
		if !ok || prefix != "[updated]" {
			t.Fatalf("expected updated logger_prefix, got %v", snapshot.Strategy.Config["logger_prefix"])
		}
	})
}

type recordingStrategyStore struct {
	saved   []strategystore.Snapshot
	deleted []string
}

func (r *recordingStrategyStore) Save(_ context.Context, snapshot strategystore.Snapshot) error {
	cloned := snapshot
	cloned.Providers = append([]string(nil), snapshot.Providers...)
	if cloned.Metadata == nil {
		cloned.Metadata = make(map[string]any)
	}
	r.saved = append(r.saved, cloned)
	return nil
}

func (r *recordingStrategyStore) Delete(_ context.Context, id string) error {
	r.deleted = append(r.deleted, id)
	return nil
}

func (r *recordingStrategyStore) Load(context.Context) ([]strategystore.Snapshot, error) {
	return nil, nil
}

func TestManagerRevisionUsageDetail(t *testing.T) {
	mgr := newTestManager(t)
	spec := baseLambdaSpec()
	if _, err := mgr.Create(spec); err != nil {
		t.Fatalf("Create lambda: %v", err)
	}
	stored, err := mgr.specForID(spec.ID)
	if err != nil {
		t.Fatalf("specForID: %v", err)
	}
	mgr.mu.Lock()
	revisionKey := mgr.markInstanceRunningLocked(stored, spec.ID)
	mgr.instances[spec.ID] = &lambdaInstance{revKey: revisionKey}
	mgr.mu.Unlock()

	usage := mgr.RevisionUsageFor(stored.Strategy.Identifier, stored.Strategy.Hash)
	if usage.Count != 1 {
		t.Fatalf("expected count 1, got %d", usage.Count)
	}
	if len(usage.Instances) != 1 || usage.Instances[0] != spec.ID {
		t.Fatalf("unexpected instances slice: %+v", usage.Instances)
	}

	detail, canonical, instances, err := mgr.RevisionUsageDetail(stored.Strategy.Selector, false)
	if err != nil {
		t.Fatalf("RevisionUsageDetail: %v", err)
	}
	if canonical == "" {
		t.Fatalf("expected canonical selector, got empty string")
	}
	if detail.Count != 1 {
		t.Fatalf("expected detail count 1, got %d", detail.Count)
	}
	if len(instances) != 1 || !instances[0].Running {
		t.Fatalf("expected single running instance, got %+v", instances)
	}

	mgr.mu.Lock()
	delete(mgr.instances, spec.ID)
	mgr.markInstanceStoppedLocked(revisionKey, spec.ID)
	mgr.mu.Unlock()

	post := mgr.RevisionUsageFor(stored.Strategy.Identifier, stored.Strategy.Hash)
	if post.Count != 0 {
		t.Fatalf("expected count 0 after stop, got %d", post.Count)
	}
	if post.LastSeen.IsZero() {
		t.Fatalf("expected lastSeen to be recorded")
	}

	_, _, allInstances, err := mgr.RevisionUsageDetail(stored.Strategy.Selector, true)
	if err != nil {
		t.Fatalf("RevisionUsageDetail includeStopped: %v", err)
	}
	if len(allInstances) != 1 || allInstances[0].Running {
		t.Fatalf("expected stopped instance in result, got %+v", allInstances)
	}
}

func TestRemoveStrategyGuardedWhenHashInUse(t *testing.T) {
	mgr := newTestManager(t)
	spec := config.LambdaSpec{
		ID: "guarded",
		Strategy: config.LambdaStrategySpec{
			Identifier: "logging",
			Config:     map[string]any{},
		},
		ProviderSymbols: map[string]config.ProviderSymbols{
			"mock": {Symbols: []string{"BTC-USDT"}},
		},
		Providers: []string{"mock"},
	}
	if _, err := mgr.Create(spec); err != nil {
		t.Fatalf("Create lambda: %v", err)
	}
	stored, err := mgr.specForID("guarded")
	if err != nil {
		t.Fatalf("specForID: %v", err)
	}
	if err := mgr.RemoveStrategy("logging@"+stored.Strategy.Hash, t.Context().Err); err == nil {
		t.Fatalf("expected removal to fail for hash in use")
	}
	if err := mgr.RemoveStrategy("logging", t.Context().Err); err == nil {
		t.Fatalf("expected removal to fail for strategy in use")
	}
}

func TestParseRiskLimitsRejectsInvalidRuntimeConfig(t *testing.T) {
	t.Run("construction", func(t *testing.T) {
		dir := strategiestest.WriteStubStrategies(t)
		cfg := config.AppConfig{
			Strategies: config.StrategiesConfig{Directory: dir},
			Risk:       managerTestRiskConfig(),
		}
		cfg.Risk.MaxPositionSize = "not-a-decimal"
		_, err := NewManager(t.Context(), cfg, nil, nil, nil, log.New(io.Discard, "", 0), nil)
		if err == nil {
			t.Fatal("expected NewManager to reject invalid risk config")
		}
		if !strings.Contains(err.Error(), "maxPositionSize") {
			t.Fatalf("expected maxPositionSize error, got %v", err)
		}
	})

	t.Run("runtime update", func(t *testing.T) {
		mgr := newTestManager(t)
		before := mgr.RiskLimits()
		cfg := managerTestRiskConfig()
		cfg.CircuitBreaker = schema.CircuitBreakerConfig{
			Enabled:   true,
			Threshold: 1,
			Cooldown:  "later",
		}
		_, err := mgr.ApplyRiskConfig(cfg)
		if err == nil {
			t.Fatal("expected ApplyRiskConfig to reject invalid risk config")
		}
		if !strings.Contains(err.Error(), "circuitBreaker.cooldown") {
			t.Fatalf("expected cooldown error, got %v", err)
		}
		after := mgr.RiskLimits()
		if after.CircuitBreaker.Cooldown != before.CircuitBreaker.Cooldown {
			t.Fatalf("risk limits changed after rejected update: before=%s after=%s", before.CircuitBreaker.Cooldown, after.CircuitBreaker.Cooldown)
		}
	})
}
