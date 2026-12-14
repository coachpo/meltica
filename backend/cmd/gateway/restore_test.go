package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/lambda/runtime"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/pool"
	strategiestest "github.com/coachpo/meltica/internal/testutil/strategies"
)

type startupProvider struct {
	provider.Instance
	starts int
	routes []dispatcher.Route
}

func (p *startupProvider) Events() <-chan *schema.Event        { return nil }
func (p *startupProvider) Errors() <-chan error                { return nil }
func (p *startupProvider) Catalog() provider.InstrumentCatalog { return provider.InstrumentCatalog{} }
func (p *startupProvider) SubscribeRoute(route dispatcher.Route) error {
	if slices.Contains(route.Instruments(), "OLD-USDT") {
		return errors.New("retired instrument")
	}
	p.routes = append(p.routes, route)
	return nil
}
func (p *startupProvider) UnsubscribeRoute(dispatcher.Route) error { return nil }

type bootProviders struct {
	providerstore.Store
	adapter string
}

func (s bootProviders) LoadProviders(context.Context) ([]providerstore.Snapshot, error) {
	return []providerstore.Snapshot{{Name: "paper", Adapter: s.adapter, Status: "running"}}, nil
}
func (bootProviders) SaveProvider(context.Context, providerstore.Snapshot) error { return nil }
func (bootProviders) LoadRoutes(context.Context, string) ([]providerstore.RouteSnapshot, error) {
	return []providerstore.RouteSnapshot{{Type: schema.RouteTypeTrade, Filters: []providerstore.RouteFilter{{Field: "instrument", Op: "eq", Value: "OLD-USDT"}}}}, nil
}
func (bootProviders) SaveRoutes(context.Context, string, []providerstore.RouteSnapshot) error {
	return nil
}

type bootInstances struct {
	strategystore.Store
	items []strategystore.Snapshot
}

func (s bootInstances) Load(context.Context) ([]strategystore.Snapshot, error) { return s.items, nil }

func TestAllStartupDefinitionsCheckedBeforeProviderStart(t *testing.T) {
	for _, tc := range []struct{ name, adapter, extra, problem string }{
		{"old route not requested", "stub", "", ""},
		{"persisted venue mismatch", "different", "", "conflicts"},
		{"unknown second strategy", "stub", "unregistered", "not registered"},
		{"duplicate instance name", "stub", "noop", "already exists"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			venue := new(startupProvider)
			reg := provider.NewRegistry()
			create := func(context.Context, *pool.PoolManager, map[string]any) (provider.Instance, error) {
				venue.starts++
				return venue, nil
			}
			reg.Register("stub", create)
			reg.Register("different", create)
			t.Setenv("DATABASE_URL", "postgres://127.0.0.1:1/unreachable")
			cfg, err := config.Load(ctx, gatewayConfig(t, "127.0.0.1:0", strategiestest.WriteStubStrategies(t)))
			if err != nil {
				t.Fatal(err)
			}
			cfg.Providers = map[config.Provider]map[string]any{"paper": {"adapter": map[string]any{"identifier": "stub"}}}
			table := dispatcher.NewTable()
			ps := bootProviders{adapter: tc.adapter}
			bus := eventbus.NewMemoryBus(eventbus.MemoryConfig{})
			t.Cleanup(bus.Close)
			providers := provider.NewManager(ctx, reg, nil, bus, table, discardGatewayLogger(), provider.WithPersistence(ps))
			t.Cleanup(providers.Wait)
			manager, err := runtime.NewManager(ctx, cfg, bus, nil, providers, discardGatewayLogger(), dispatcher.NewRegistrar(table, providers))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(manager.Wait)
			item := strategystore.Snapshot{OriginID: "0a3f6977-b546-465c-b6ad-95c701ec4480", ID: "first", Strategy: strategystore.Strategy{Identifier: "noop"}, ProviderSymbols: map[string][]string{"paper": {"BTC-USDT"}}, Running: true}
			items := []strategystore.Snapshot{item}
			if tc.extra != "" {
				if tc.extra == "noop" {
					item.ID = "FIRST"
				} else {
					item.ID = "second"
				}
				item.Strategy.Identifier = tc.extra
				items = append(items, item)
			}
			err = restoreRuntime(ctx, cfg, providers, manager, ps, bootInstances{items: items})
			if tc.problem != "" {
				if err == nil || !strings.Contains(err.Error(), tc.problem) || venue.starts != 0 {
					t.Fatalf("invalid restore: %v, starts=%d", err, venue.starts)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			current, ok := manager.Instance("first")
			if !ok || !current.Running || venue.starts != 1 || len(venue.routes) == 0 {
				t.Fatal("valid snapshot not resumed")
			}
			route, ok := table.Lookup("paper", schema.RouteTypeTrade)
			if !ok || !slices.Equal(route.Instruments(), []string{"BTC-USDT"}) {
				t.Fatal("stale subscriptions restored")
			}
		})
	}
}
