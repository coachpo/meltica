package httpserver

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	json "github.com/goccy/go-json"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/lambda/runtime"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/infra/pool"
	strategiestest "github.com/coachpo/meltica/internal/testutil/strategies"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

// Reject a selected transition before writing, or lose only its reply
// after a real commit. Every other operation uses the database as usual.
type progressStore struct {
	*postgres.ContextStore
	failOn         string
	failure        error
	failures       map[string]error
	providerWrites []string
	instanceStops  []string
}

func (s *progressStore) SaveProvider(ctx context.Context, p providerstore.Snapshot) error {
	s.providerWrites = append(s.providerWrites, p.Status)
	if p.Status != s.failOn {
		return s.ContextStore.SaveProvider(ctx, p)
	}
	if errors.Is(s.failure, contextstore.ErrUnverified) {
		if err := s.ContextStore.SaveProvider(ctx, p); err != nil {
			return err
		}
	}
	return errors.Join(s.failure, errors.New("private-store-detail"))
}

func (s *progressStore) Save(ctx context.Context, i strategystore.Snapshot) error {
	if i.Running || s.failures == nil {
		return s.ContextStore.Save(ctx, i)
	}
	s.instanceStops = append(s.instanceStops, i.ID)
	err := s.failures[i.ID]
	if err == nil || errors.Is(err, contextstore.ErrUnverified) {
		if save := s.ContextStore.Save(ctx, i); save != nil {
			return save
		}
	}
	if err != nil {
		return errors.Join(err, errors.New("private-store-detail"))
	}
	return nil
}

type progressGateway struct {
	http.Handler
	store     *progressStore
	journal   *postgres.TransferStore
	providers *provider.Manager
	instances *runtime.Manager
	opened    atomic.Int32
}

func newProgressGateway(t *testing.T) *progressGateway {
	t.Helper()
	ctx := t.Context()
	db := testpostgres.New(t)
	cfg := config.AppConfig{Strategies: config.StrategiesConfig{Directory: strategiestest.WriteStubStrategies(t)}, Risk: httpTestRiskConfig()}
	g := &progressGateway{journal: postgres.NewTransferStore(db), store: &progressStore{ContextStore: postgres.NewContextStore(db, openContextWriter(t, db).VerifyWriter)}}
	logSink := log.New(io.Discard, "", 0)
	bus := eventbus.NewMemoryBus(eventbus.MemoryConfig{})
	t.Cleanup(bus.Close)
	table := dispatcher.NewTable()
	reg := provider.NewRegistry()
	reg.Register("stub", func(_ context.Context, _ *pool.PoolManager, cfg map[string]any) (provider.Instance, error) {
		g.opened.Add(1)
		return &httpTestProviderInstance{name: cfg["provider_name"].(string)}, nil
	})
	g.providers = provider.NewManager(ctx, reg, nil, nil, table, logSink, provider.WithPersistence(g.store))
	t.Cleanup(g.providers.Wait)
	var err error
	g.instances, err = runtime.NewManager(ctx, cfg, bus, nil, g.providers, logSink, dispatcher.NewRegistrar(table, g.providers), runtime.WithStrategyStore(g.store))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.instances.Wait)
	g.Handler = NewHandler(cfg, Services{Instances: g.instances, Providers: g.providers, Snapshots: g.store})
	return g
}

type progressWire struct {
	Error   string
	Details struct {
		ContextState                           string
		UncertainInstances, UncertainProviders []string
		ProviderChange                         struct {
			Stage, Name, Identifier, Revision, Status string
			PendingStop                               bool
			Dependents                                []struct {
				ID, OriginID                    string
				Attempted, Running, PendingStop bool
			}
		}
	}
}

func progressResponse(t *testing.T, res *httptest.ResponseRecorder, status int, code, stage string) progressWire {
	t.Helper()
	var reply progressWire
	if err := json.Unmarshal(res.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	change := reply.Details.ProviderChange
	if res.Code != status || reply.Error != code || change.Stage != stage || change.Name != "channel" || change.Identifier != "stub" || change.Revision == "" || strings.Contains(res.Body.String(), "private-") {
		t.Fatalf("incomplete %s: %d %s", stage, res.Code, res.Body)
	}
	return reply
}

const settingsAndStart = `{"name":"channel","adapter":{"identifier":"stub","config":{"mode":"revised","api_secret":"private-input"}},"enabled":true}`

func TestProviderSavedBeforeStartFailure(t *testing.T) {
	for _, tc := range []struct {
		label, method, path, local, stored string
		failure                            error
	}{
		{"create", "POST", "/providers", "pending", "pending", contextstore.ErrNotApplied},
		{"update", "PUT", "/providers/channel", "stopped", "stopped", contextstore.ErrNotApplied},
		{"unverified", "PUT", "/providers/channel", "stopped", "starting", contextstore.ErrUnverified},
	} {
		t.Run(tc.label, func(t *testing.T) {
			g := newProgressGateway(t)
			store := g.store
			var prior string
			if tc.method == "PUT" {
				before, err := g.providers.Create(t.Context(), contextBackupProviderSpec("channel"), true)
				if err != nil || !before.Running {
					t.Fatal(err)
				}
				prior = before.Revision
			}
			count := g.opened.Load()
			store.providerWrites = nil
			store.failOn, store.failure = "starting", tc.failure
			res := serveControlPlaneInventoryRequest(g, tc.method, tc.path, settingsAndStart)
			current, ok := g.providers.ProviderMetadataFor("channel")
			if !ok || current.Revision == prior || current.Running || current.Settings["mode"] != "revised" || string(current.Status) != tc.local || g.opened.Load() != count || !slices.Equal(store.providerWrites, []string{tc.local, "starting"}) {
				t.Fatalf("unexpected local change: %s %v", current.Status, store.providerWrites)
			}
			rows, err := store.LoadProviders(t.Context())
			if err != nil || len(rows) != 1 || rows[0].Status != tc.stored || rows[0].Config["config"].(map[string]any)["mode"] != "revised" {
				t.Fatal("wrong committed settings", err)
			}
			code, status := "provider_start_incomplete", 409
			if tc.failure == contextstore.ErrUnverified {
				code, status = "context_change_unverified", 503
			}
			receipt := progressResponse(t, res, status, code, "startup").Details
			if receipt.ProviderChange.Revision != current.Revision || receipt.ProviderChange.Status != tc.local || receipt.ProviderChange.PendingStop {
				t.Fatal("wrong start outcome", res.Body)
			}
			if status == 503 && (receipt.ContextState != changeUnknown || !slices.Equal(receipt.UncertainProviders, []string{"channel"})) {
				t.Fatal("missing freeze", res.Body)
			}
		})
	}
	t.Run("settings rejected", func(t *testing.T) {
		g := newProgressGateway(t)
		g.store.failOn, g.store.failure = "pending", contextstore.ErrNotApplied
		res := serveControlPlaneInventoryRequest(g, "POST", "/providers", settingsAndStart)
		if res.Code != 500 || g.providers.HasProvider("channel") || strings.Contains(res.Body.String(), "providerChange") || strings.Contains(res.Body.String(), "private-") || g.opened.Load() != 0 {
			t.Fatal("claimed unsaved settings", res.Code, res.Body)
		}
	})
}

func TestProviderPartialStopReceipts(t *testing.T) {
	for _, tc := range []struct {
		name                string
		lost, failDependent bool
		providerFault       error
	}{
		{"blocked by dependent", false, true, nil},
		{"unknown then rejected", true, true, nil},
		{"drain following unknown", true, false, nil},
		{"disconnected but not persisted", false, false, contextstore.ErrNotApplied},
		{"disconnected without confirmation", false, false, contextstore.ErrUnverified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newProgressGateway(t)
			before, err := g.providers.Create(t.Context(), contextBackupProviderSpec("channel"), true)
			if err != nil {
				t.Fatal(err)
			}
			names := []string{"a", "b", "c"}
			for _, id := range names {
				if res := serveControlPlaneInventoryRequest(g, "POST", instancesPath, createInstancePayload(id, "channel")); res.Code != 201 {
					t.Fatal(res.Body)
				}
				if err := g.instances.Start(t.Context(), id); err != nil {
					t.Fatal(err)
				}
			}
			g.store.failures = map[string]error{}
			if tc.lost {
				g.store.failures["a"] = contextstore.ErrUnverified
			}
			if tc.failDependent {
				g.store.failures["b"] = contextstore.ErrNotApplied
			}
			if tc.providerFault != nil {
				g.store.failOn, g.store.failure = "stopped", tc.providerFault
			}
			g.store.providerWrites = nil
			res := serveControlPlaneInventoryRequest(g, "POST", "/providers/channel/stop", "")
			end, stage := 3, "disconnect"
			expectedWrites := []string{"stopped"}
			if tc.failDependent {
				end, stage, expectedWrites = 2, "dependents", nil
			}
			if !slices.Equal(g.store.instanceStops, names[:end]) || !slices.Equal(g.store.providerWrites, expectedWrites) {
				t.Fatal(g.store.instanceStops, g.store.providerWrites)
			}
			code, status := "provider_stop_incomplete", 409
			if tc.lost || tc.providerFault == contextstore.ErrUnverified {
				code, status = "context_change_unverified", 503
			}
			receipt := progressResponse(t, res, status, code, stage).Details
			if tc.lost && !slices.Equal(receipt.UncertainInstances, []string{"a"}) {
				t.Fatal("lost unknown dependent", res.Body)
			}
			if tc.providerFault == contextstore.ErrUnverified && !slices.Equal(receipt.UncertainProviders, []string{"channel"}) {
				t.Fatal("lost unknown provider", res.Body)
			}
			after, ok := g.providers.ProviderMetadataFor("channel")
			changes := receipt.ProviderChange
			if !ok || changes.Revision != before.Revision || changes.Status != string(after.Status) || changes.PendingStop != after.PendingStop || after.Running != tc.failDependent || after.PendingStop != (tc.providerFault != nil) || len(changes.Dependents) != len(names) {
				t.Fatal("wrong provider result", res.Body)
			}
			for n, id := range names {
				got := changes.Dependents[n]
				snapshot, found := g.instances.Instance(id)
				if !found || got.ID != id || got.OriginID != snapshot.OriginID || got.Attempted != (n < end) || got.Running != (n >= end) || got.Running != snapshot.Running || got.PendingStop != snapshot.PendingStop || got.PendingStop != (g.store.failures[id] != nil) {
					t.Fatal("wrong dependent result", id, res.Body)
				}
			}
			if !tc.lost && tc.failDependent {
				g.store.failures = nil
				retry := serveControlPlaneInventoryRequest(g, "POST", "/providers/channel/stop", "")
				var detail provider.RuntimeDetail
				if retry.Code != 200 || json.Unmarshal(retry.Body.Bytes(), &detail) != nil || detail.Status != "stopped" || detail.PendingStop || detail.Revision != before.Revision || detail.DependentInstanceCount != 3 || !slices.Equal(detail.DependentInstances, names) {
					t.Fatal("wrong stop receipt after fresh review", retry.Code, retry.Body)
				}
			}
		})
	}
}
