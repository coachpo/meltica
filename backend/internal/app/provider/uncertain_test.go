package provider

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/domain/schema"

	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/pool"
)

type lostProviderWrite struct {
	recordingStore
	lose Status
}

func (s *lostProviderWrite) SaveProvider(ctx context.Context, snap providerstore.Snapshot) error {
	if err := s.recordingStore.SaveProvider(ctx, snap); err != nil {
		return err
	}
	if snap.Status == string(s.lose) {
		s.lose = ""
		return contextstore.ErrUnverified
	}
	return nil
}

func TestUnknownStartReceiptDoesNotWriteAnotherStatus(t *testing.T) {
	registry := NewRegistry()
	registry.Register("local", func(context.Context, *pool.PoolManager, map[string]any) (Instance, error) {
		return &testProviderInstance{name: "sample"}, nil
	})
	store := &lostProviderWrite{lose: StatusRunning}
	m := NewManager(t.Context(), registry, nil, nil, nil, nil, WithPersistence(store))
	t.Cleanup(m.Wait)
	_, err := m.Create(t.Context(), config.ProviderSpec{Name: "sample", Adapter: "local"}, true)
	if !errors.Is(err, contextstore.ErrUnverified) {
		t.Fatal(err)
	}
	if d, ok := m.ProviderMetadataFor("sample"); !ok || d.Running {
		t.Error("unverified connection is running")
	}
	if last := store.saved[len(store.saved)-1]; last.Status != string(StatusRunning) {
		t.Errorf("unverified start was overwritten with %q", last.Status)
	}
}

type routeFaultStore struct {
	recordingStore
	failure  error
	attempts []string
}

func (s *routeFaultStore) SaveRoutes(ctx context.Context, name string, routes []providerstore.RouteSnapshot) error {
	s.attempts = append(s.attempts, name)
	if name == "b" && errors.Is(s.failure, contextstore.ErrNotApplied) {
		return s.failure
	}
	if err := s.recordingStore.SaveRoutes(ctx, name, routes); err != nil {
		return err
	}
	if name == "b" {
		return s.failure
	}
	return nil
}
func TestMultiProviderRollbackStopsWritingAtFirstUnverifiedRoute(t *testing.T) {
	for _, tc := range []struct {
		failure error
		writes  []string
	}{{failure: contextstore.ErrUnverified, writes: []string{"a", "b"}}, {failure: contextstore.ErrNotApplied, writes: []string{"a", "b", "a"}}} {
		t.Run(tc.failure.Error(), func(t *testing.T) {
			ctx := t.Context()
			reg := NewRegistry()
			reg.Register("local", func(_ context.Context, _ *pool.PoolManager, cfg map[string]any) (Instance, error) {
				return &testProviderInstance{name: cfg["provider_name"].(string)}, nil
			})
			table := dispatcher.NewTable()
			store := &routeFaultStore{failure: tc.failure}
			m := NewManager(ctx, reg, nil, nil, table, nil, WithPersistence(store))
			t.Cleanup(m.Wait)
			registrar := dispatcher.NewRegistrar(table, m)
			var routes []dispatcher.RouteDeclaration
			for _, name := range []string{"a", "b"} {
				if _, err := m.Create(ctx, config.ProviderSpec{Name: name, Adapter: "local"}, true); err != nil {
					t.Fatal(err)
				}
				routes = append(routes, dispatcher.RouteDeclaration{Provider: name, Type: schema.RouteTypeTrade, Filters: map[string]any{"instrument": "BTC-USDT"}})
			}
			err := registrar.RegisterLambda(ctx, "desk", routes)
			if !errors.Is(err, tc.failure) {
				t.Fatal(err)
			}
			if !slices.Equal(store.attempts, tc.writes) {
				t.Errorf("unexpected subscription writes: %v", store.attempts)
			}
			if len(table.Routes()) != 0 {
				t.Fatal("published incomplete route")
			}
			for _, name := range []string{"a", "b"} {
				if rows, ok := m.routeSnapshots(name); !ok || len(rows) != 0 {
					t.Fatal("old subscription was not restored in memory", name)
				}
			}
		})
	}
}
