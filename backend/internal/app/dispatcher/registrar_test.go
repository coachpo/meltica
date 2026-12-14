package dispatcher

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/coachpo/meltica/internal/domain/schema"
)

func TestRegistrarRegisterLambdaMultipleProviders(t *testing.T) {
	ctx := context.Background()
	table := NewTable()
	registrar := NewRegistrar(table, nil)

	providers := []string{"alpha", "beta"}
	var routes []RouteDeclaration
	for _, name := range providers {
		routes = append(routes, RouteDeclaration{Provider: name, Type: schema.RouteTypeTrade, Filters: map[string]any{"instrument": "BTC-USDT"}})
	}

	if err := registrar.RegisterLambda(ctx, "lambda-multi", routes); err != nil {
		t.Fatalf("register lambda: %v", err)
	}

	registered := table.Routes()
	if len(registered) != len(providers) {
		t.Fatalf("expected %d routes, got %d", len(providers), len(registered))
	}

	for _, provider := range providers {
		key := RouteKey{Provider: provider, Type: schema.RouteTypeTrade}.normalize()
		route, ok := registered[key]
		if !ok {
			t.Fatalf("expected route for provider %s", provider)
		}
		if route.Provider != provider {
			t.Fatalf("route provider mismatch: got %s want %s", route.Provider, provider)
		}
		if len(route.Filters) == 0 {
			t.Fatalf("expected filters for provider %s", provider)
		}
	}
}

type failingRouter struct {
	failed string
	active map[string]Route
}

func (r *failingRouter) ApplyRoute(_ context.Context, change RouteChange) error {
	route := change.Route
	if r.failed == route.Provider {
		return errors.New("subscription change rejected")
	}
	if change.Active {
		r.active[route.Provider] = route
	} else {
		delete(r.active, route.Provider)
	}
	return nil
}

func TestRegistrarBatchIsAcknowledgedOrRolledBack(t *testing.T) {
	router := &failingRouter{active: map[string]Route{}}
	table := NewTable()
	reg := NewRegistrar(table, router)
	ctx := t.Context()
	trades := func(name, symbol string) []RouteDeclaration {
		return []RouteDeclaration{{Provider: name, Type: schema.RouteTypeTrade, Filters: map[string]any{"instrument": symbol}}}
	}
	if err := reg.RegisterLambda(ctx, "one", trades("alpha", "ETH-USDT")); err != nil {
		t.Fatal(err)
	}
	before := table.Version()
	router.failed = "beta"
	if err := reg.RegisterLambdaBatch(ctx, []LambdaBatchRegistration{
		{ID: "one", Routes: trades("alpha", "BTC-USDT")},
		{ID: "two", Routes: trades("beta", "ETH-USDT")},
	}); err == nil {
		t.Fatal("subscription error was lost")
	}
	if table.Version() != before || len(table.Routes()) != 1 || len(router.active) != 1 || !slices.Equal(router.active["alpha"].Instruments(), []string{"ETH-USDT"}) {
		t.Fatalf("inconsistent subscriptions: %+v", router.active)
	}
	router.failed = "alpha"
	if err := reg.UnregisterLambda(ctx, "one"); err == nil {
		t.Fatal("unsubscribe error was lost")
	}
	router.failed = ""
	if err := reg.UnregisterLambda(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	if len(table.Routes()) != 0 || len(router.active) != 0 {
		t.Fatal("failed batch survived a retry")
	}
}

func TestRegistrarKeepsDistinctProviderIdentities(t *testing.T) {
	router := &failingRouter{active: map[string]Route{}}
	table := NewTable()
	reg := NewRegistrar(table, router)
	for _, name := range []string{"i", "İ"} {
		if err := reg.RegisterLambda(t.Context(), "worker-"+name, []RouteDeclaration{{Provider: name, Type: schema.RouteTypeTrade, Filters: map[string]any{"instrument": "BTC-USDT"}}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"i", "İ"} {
		route, ok := table.Lookup(name, schema.RouteTypeTrade)
		if !ok || route.Provider != name || router.active[name].Provider != name {
			t.Fatalf("route %s was aliased: table=%+v active=%+v", name, table.Routes(), router.active)
		}
		if err := reg.UnregisterLambda(t.Context(), "worker-"+name); err != nil {
			t.Fatal(err)
		}
		if _, ok := router.active[name]; ok {
			t.Fatalf("left %s running", name)
		}
	}
}
