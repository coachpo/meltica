package httpserver

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/infra/pool"

	json "github.com/goccy/go-json"
	"github.com/google/uuid"

	"github.com/coachpo/meltica/internal/app/control"
	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/lambda/runtime"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/app/spending"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	strategiestest "github.com/coachpo/meltica/internal/testutil/strategies"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

func TestUnverifiedRestoreKeepsOldContextOffline(t *testing.T) {
	ctx := t.Context()
	db := testpostgres.New(t)
	cfg := config.AppConfig{Strategies: config.StrategiesConfig{Directory: strategiestest.WriteStubStrategies(t)}, Risk: httpTestRiskConfig()}
	cfg.APIServer.AuthToken, cfg.APIServer.ManualTransfers = "test-tab", true
	logger := log.New(io.Discard, "", 0)
	bus := eventbus.NewMemoryBus(eventbus.MemoryConfig{})
	t.Cleanup(bus.Close)
	table := dispatcher.NewTable()
	gate := openContextWriter(t, db)
	resources := postgres.NewContextStore(db, gate.VerifyWriter)
	providers := provider.NewManager(ctx, restoreTestRegistry("stub"), nil, nil, table, logger, provider.WithPersistence(resources))
	t.Cleanup(providers.Wait)
	account := new(journalAccount)
	providers.Registry().RegisterWallet("stub", []string{"api_key", "api_secret"}, func(map[string]string) funds.Client { return account })
	manager, err := runtime.NewManager(ctx, cfg, bus, nil, providers, logger, dispatcher.NewRegistrar(table, providers), runtime.WithStrategyStore(resources))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Wait)
	uncertain := &testpostgres.LostRestoreReceipt{Store: resources}
	journal := spending.New(postgres.NewTransferStore(db), gate.PendingIDs, gate.VerifyWriter)
	h := NewHandler(cfg, Services{Instances: manager, Providers: providers, Orders: postgres.NewOrderStore(db, gate.VerifyWriter), Snapshots: uncertain, Transfers: journal})
	call := func(method, path, data string, want int) string {
		t.Helper()
		res := serveJSONRequest(h, method, path, data, "test-tab")
		if strings.Contains(res.Body.String(), "receipt-test-detail") {
			t.Fatal("unfiltered storage error")
		}
		if res.Code != want {
			t.Errorf("%s %s: got %d want %d", method, path, res.Code, want)
		}
		return res.Body.String()
	}
	call("POST", providersPath, `{"name":"paper","adapter":{"identifier":"stub","config":{"api_key":"test-key","api_secret":"test-material"}},"enabled":false}`, 202)
	call("POST", instancesPath, createInstancePayload("run", "paper"), 201)
	call("POST", "/providers/paper/start", "", 202)
	waitForProviderRunning(t, providers, "paper")
	call("POST", "/strategy/instances/run/start", "", 200)
	previous, ok := manager.Instance("run")
	if !ok || !previous.Running {
		t.Fatal("expected an active stub")
	}
	before := call("GET", contextBackupPath, "", 200)
	var doc control.Backup
	if err := json.Unmarshal([]byte(before), &doc); err != nil {
		t.Fatal(err)
	}
	doc.Lambdas[0].Strategy.Config["logger_prefix"] = "changed"
	doc.Risk.MaxPositionSize = "99"
	payload, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	pending := funds.Record{Terms: funds.Terms{ID: uuid.NewString(), Venue: "okx", Intent: funds.Intent{Provider: "paper", Asset: "BTC"}}, Owner: "isolated", Requested: 1, Version: 1}
	if ok, err := journal.Claim(ctx, pending); err != nil || !ok {
		t.Fatal(err)
	}
	result := call("POST", contextBackupPath, string(payload), 503)
	if !strings.Contains(result, "restore outcome unverified") || !strings.Contains(result, `"error":"context_restore_unverified"`) {
		t.Error("missing restart guidance:", result)
	}
	check := func() {
		t.Helper()
		loaded, err := resources.Load(ctx)
		if err != nil || len(loaded) != 1 || loaded[0].OriginID != previous.OriginID || loaded[0].Strategy.Config["logger_prefix"] != "changed" || loaded[0].Running {
			t.Fatal("expected committed stopped replacement on disk", err)
		}
		if old, ok := manager.Instance("run"); !ok || old.Running || len(table.Routes()) != 0 {
			t.Error("old VM or routes restarted without proof of rollback")
		}
		if p, ok := providers.ProviderMetadataFor("paper"); !ok || p.Running {
			t.Error("old provider still active")
		}
		if manager.RiskLimits().MaxPositionSize.String() != "10" {
			t.Error("unverified risk override published")
		}
	}
	check()
	if !strings.Contains(call("GET", "/control/revision", "", 200), `"contextState":"restore_unverified"`) {
		t.Error("current runtime not marked unverified")
	}
	if !strings.Contains(call("GET", contextBackupPath, "", 503), `"error":"context_restore_unverified"`) {
		t.Fatal("unverified export did not explain the recovery state")
	}
	call("POST", contextBackupPath, before, 503)
	call("POST", "/providers/paper/start", "", 503)
	call("POST", "/strategy/instances/run/start", "", 503)
	call("PUT", "/strategy/instances/run", updateInstancePayload("run", "paper"), 503)
	call("DELETE", "/strategy/instances/run", "", 503)
	call("POST", "/transfers/inspect", `{"provider":"paper"}`, 503)
	if !strings.Contains(call("GET", "/transfers/status", "", 200), `"enabled":false`) {
		t.Error("wallet still advertised as usable")
	}
	if account.reads.Load() != 0 || account.writes.Load() != 0 || uncertain.Attempts.Load() != 1 {
		t.Error("reused unverified context")
	}
	call("GET", "/orders", "", 200)
	call("GET", "/transfers", "", 200)
	local := "/transfers/" + pending.ID
	call("POST", local+"/check", `{"scope":"local"}`, 503)
	if !strings.Contains(call("GET", local, "", 200), `"code":"awaiting_dispatch"`) {
		t.Fatal("released unresolved debit under an unverified context")
	}
	call("GET", "/risk/limits", "", 200)
	// Unaffected methods use a different control path. Do not reject them
	// as writes just because a gateway is awaiting context verification.
	call("POST", "/risk/reconcile", `{"confirm":true,"provider":"no-match","revision":"checked"}`, 404)
	call("POST", "/strategy/instances/not-found/stop", "", 404)
	call("POST", "/providers/not-found/stop", "", 404)
	call("POST", "/risk/halt", `{"confirm":true}`, 200)
	_, halted := manager.RiskSnapshot()
	call("POST", "/risk/resume", `{"confirm":true,"revision":"`+halted.Revision+`"}`, 503)
	if _, after := manager.RiskSnapshot(); !after.Halted || after.Revision != halted.Revision {
		t.Error("control changed the independent halt")
	}
	check()
}

type rejectedRestore struct {
	*dispatcher.Registrar
	attempts  int
	reconnect bool
}

func (s *rejectedRestore) Replace(context.Context, contextstore.Replacement) error {
	s.attempts++
	return errors.Join(contextstore.ErrNotApplied, errors.New("private-storage-detail"))
}

func (s *rejectedRestore) RegisterLambdaBatch(ctx context.Context, batch []dispatcher.LambdaBatchRegistration) error {
	if s.attempts > 0 && !s.reconnect {
		return errors.New("private-router-detail")
	}
	return s.Registrar.RegisterLambdaBatch(ctx, batch)
}

func TestRestoreRollbackReceiptsDescribeOriginalRuntime(t *testing.T) {
	for _, tc := range []struct {
		code      string
		reconnect bool
	}{
		{code: "context_not_applied", reconnect: true},
		{code: "context_resume_failed", reconnect: false},
	} {
		t.Run(tc.code, func(t *testing.T) {
			ctx := t.Context()
			cfg := config.AppConfig{Strategies: config.StrategiesConfig{Directory: strategiestest.WriteStubStrategies(t)}, Risk: httpTestRiskConfig()}
			logger := log.New(io.Discard, "", 0)
			bus := eventbus.NewMemoryBus(eventbus.MemoryConfig{})
			t.Cleanup(bus.Close)
			table := dispatcher.NewTable()
			providers := provider.NewManager(ctx, restoreTestRegistry("stub"), nil, nil, table, logger)
			t.Cleanup(providers.Wait)
			target := &rejectedRestore{Registrar: dispatcher.NewRegistrar(table, providers), reconnect: tc.reconnect}
			manager, err := runtime.NewManager(ctx, cfg, bus, nil, providers, logger, target)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(manager.Wait)
			h := NewHandler(cfg, Services{Instances: manager, Providers: providers, Snapshots: target})
			createContextBackupProvider(t, providers, "desk")
			if _, err := providers.StartProviderAsync("desk", nil); err != nil {
				t.Fatal(err)
			}
			waitForProviderRunning(t, providers, "desk")
			created, err := manager.Create(controlPlaneRouteInventoryLambdaSpec("original", "desk"))
			if err != nil {
				t.Fatal(err)
			}
			if err := manager.Start(ctx, "original"); err != nil {
				t.Fatal(err)
			}
			empty, err := json.Marshal(control.Backup{Providers: []config.ProviderSpec{}, Lambdas: []config.LambdaSpec{}, Risk: manager.RiskLimits().Config()})
			if err != nil {
				t.Fatal(err)
			}
			res := serveControlPlaneInventoryRequest(h, "POST", contextBackupPath, string(empty))
			var receipt map[string]string
			if res.Code != 500 || json.Unmarshal(res.Body.Bytes(), &receipt) != nil || receipt["error"] != tc.code || receipt["status"] != "error" || receipt["message"] == "" || strings.Contains(res.Body.String(), "private-") {
				t.Errorf("restore rollback: %d %s", res.Code, res.Body)
			}
			still, ok := manager.Instance("original")
			if !ok || still.OriginID != created.OriginID || still.Running != tc.reconnect || manager.RestoreUncertain() || target.attempts != 1 {
				t.Error("restore failure disagreed with the old definition or its execution state")
			}
		})
	}
}

type pausedJournal struct {
	funds.Store
	id      string
	read    chan struct{}
	proceed chan struct{}
	once    sync.Once
}

func (j *pausedJournal) Get(ctx context.Context, id string) (funds.Record, error) {
	row, err := j.Store.Get(ctx, id)
	if id == j.id && err == nil {
		j.once.Do(func() {
			close(j.read)
			select {
			case <-j.proceed:
			case <-ctx.Done():
			}
		})
	}
	return row, err
}

func TestUnknownSingleWriteFreezesChangesButKeepsOtherSessions(t *testing.T) {
	ctx := t.Context()
	db := testpostgres.New(t)
	cfg := config.AppConfig{Strategies: config.StrategiesConfig{Directory: strategiestest.WriteStubStrategies(t)}, Risk: httpTestRiskConfig()}
	cfg.APIServer.AuthToken, cfg.APIServer.ManualTransfers = "test-tab", true
	logger := log.New(io.Discard, "", 0)
	bus := eventbus.NewMemoryBus(eventbus.MemoryConfig{})
	t.Cleanup(bus.Close)
	table := dispatcher.NewTable()
	gate := openContextWriter(t, db)
	resources := postgres.NewContextStore(db, gate.VerifyWriter)
	providers := provider.NewManager(ctx, restoreTestRegistry("stub"), nil, nil, table, logger, provider.WithPersistence(resources))
	join := sync.OnceFunc(providers.Wait)
	t.Cleanup(join)
	account := new(journalAccount)
	providers.Registry().RegisterWallet("stub", []string{"api_key", "api_secret"}, func(map[string]string) funds.Client { return account })
	manager, err := runtime.NewManager(ctx, cfg, bus, nil, providers, logger, dispatcher.NewRegistrar(table, providers), runtime.WithStrategyStore(testpostgres.LostStartReceipt{Store: resources, ID: "target"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Wait)
	paused := &pausedJournal{Store: postgres.NewTransferStore(db), id: uuid.NewString(), read: make(chan struct{}), proceed: make(chan struct{})}
	journal := spending.New(paused, gate.PendingIDs, gate.VerifyWriter)
	h := NewHandler(cfg, Services{Instances: manager, Providers: providers, Orders: postgres.NewOrderStore(db, gate.VerifyWriter), Snapshots: resources, Transfers: journal})
	call := func(method, path, data string, want int) string {
		t.Helper()
		got := serveJSONRequest(h, method, path, data, "test-tab")
		text := got.Body.String()
		if got.Code != want || strings.Contains(text, "receipt-test-detail") || want == 503 && !strings.Contains(text, `"context_change_unverified"`) {
			t.Errorf("%s %s: %d want %d: %s", method, path, got.Code, want, text)
		}
		return text
	}
	for _, name := range []string{"target", "other"} {
		call("POST", providersPath, `{"name":"`+name+`","adapter":{"identifier":"stub","config":{"api_key":"test-key","api_secret":"test-material"}},"enabled":false}`, 202)
		call("POST", instancesPath, createInstancePayload(name, name), 201)
		call("POST", "/providers/"+name+"/start", "", 202)
		waitForProviderRunning(t, providers, name)
	}
	call("POST", "/strategy/instances/other/start", "", 200)
	prior := call("GET", contextBackupPath, "", 200)
	// A check may already be waiting for its account lane and another
	// provider may still be starting when this write loses its receipt.
	started, allowStart := make(chan struct{}), make(chan struct{})
	providers.Registry().Register("slow", func(ctx context.Context, _ *pool.PoolManager, _ map[string]any) (provider.Instance, error) {
		close(started)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-allowStart:
			return &httpTestProviderInstance{name: "slow"}, nil
		}
	})
	call("POST", providersPath, `{"name":"slow","adapter":{"identifier":"slow","config":{}},"enabled":true}`, 202)
	waitForProviderFactory(t, started)
	draft := funds.Record{Terms: funds.Terms{ID: paused.id, Venue: "okx", Intent: funds.Intent{Provider: "other", Asset: "BTC"}}, Outcome: funds.Outcome{State: funds.Unknown, Code: "awaiting_dispatch"}, Owner: "isolated", Requested: 1, Updated: 1, Version: 1}
	if ok, err := journal.Claim(ctx, draft); err != nil || !ok {
		t.Fatal(err)
	}
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response <- serveJSONRequest(h, "POST", "/transfers/"+paused.id+"/check", `{"scope":"local"}`, "test-tab")
	}()
	select {
	case <-paused.read:
	case r := <-response:
		t.Fatal("transfer check did not reach local store", r.Code)
	case <-time.After(4 * time.Second):
		t.Fatal("check reader blocked")
	}
	call("POST", "/strategy/instances/target/start", "", 503)
	close(allowStart)
	close(paused.proceed)
	if r := <-response; r.Code != 503 || !strings.Contains(r.Body.String(), "context_change_unverified") {
		t.Error("late check released the original hold", r.Code)
	}
	if row, err := journal.Get(ctx, paused.id); err != nil || row.Code != "awaiting_dispatch" {
		t.Error("overwrote the prior request", row.Code, err)
	}

	if status := call("GET", "/control/revision", "", 200); !strings.Contains(status, `"contextState":"change_unverified"`) || !strings.Contains(status, `"uncertainInstances":["target"]`) {
		t.Errorf("unknown change not visible: %s", status)
	}
	if target, ok := manager.Instance("target"); !ok || target.Running || !target.PendingStop || manager.RestoreUncertain() {
		t.Error("lost start incorrectly published or treated as a full restore")
	}
	// Start is blocked by the context hold. Stop remains available, but
	// cannot accept a second target or overwrite an unverified start.
	for _, path := range []string{"/strategy/instances/target/start", "/strategy/instances/target/stop", "/providers/other/start"} {
		call("POST", path, "", 503)
	}
	call("POST", "/strategy/instances/target/stop", `{"provider":"other"}`, 400)
	call("POST", "/strategy/instances/other/stop", `{"confirm":false}`, 400)
	for _, path := range []string{"/strategy/instances/target/start", "/providers/other/start", "/strategies/refresh", "/risk/resume", "/transfers", "/transfers/inspect", "/transfers/review"} {
		call("POST", path, `{"provider":"other"}`, 503)
	}
	call("DELETE", "/strategy/instances/other", "", 503)
	call("PUT", riskLimitsPath, "{}", 503)
	call("GET", contextBackupPath, "", 503)
	call("POST", contextBackupPath, prior, 503)
	call("GET", "/orders", "", 200)
	call("GET", "/transfers", "", 200)
	if !strings.Contains(call("GET", "/transfers/status", "", 200), `"enabled":false`) || account.reads.Load() != 0 || account.writes.Load() != 0 {
		t.Error("allowed wallet access with unverified context")
	}
	if other, ok := manager.Instance("other"); !ok || !other.Running {
		t.Error("unrelated instance interrupted")
	}
	for _, name := range []string{"target", "other"} {
		if p, ok := providers.ProviderMetadataFor(name); !ok || !p.Running {
			t.Errorf("provider %s lost account callbacks", name)
		}
	}
	call("POST", "/risk/reconcile", `{"confirm":true,"provider":"no-match","revision":"checked"}`, 404)
	call("POST", "/risk/halt", `{"confirm":true}`, 200)
	call("POST", "/strategy/instances/other/stop", "", 200)
	call("POST", "/providers/other/stop", "", 200)
	if other, ok := manager.Instance("other"); !ok || other.Running || other.PendingStop {
		t.Error("could not stop unaffected instance")
	}
	if p, ok := providers.ProviderMetadataFor("other"); !ok || p.Running || p.PendingStop {
		t.Error("could not stop unaffected provider")
	}
	call("POST", "/strategy/instances/other/start", "", 503)
	rows, err := resources.Load(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatal("read back independent commits", err)
	}
	for _, item := range rows {
		if item.Running != (item.ID == "target") {
			t.Errorf("unexpected durable intent for %s: %t", item.ID, item.Running)
		}
	}
	join()
	if state, _ := providers.ProviderMetadataFor("slow"); state.Running || state.Status != provider.StatusFailed {
		t.Error("late factory was published", state.Status)
	}
	configs, err := resources.LoadProviders(ctx)
	if err != nil || len(configs) != 3 {
		t.Fatal(err)
	}
	for _, record := range configs {
		if record.Name == "slow" && record.Status != "starting" {
			t.Errorf("wrote another startup transition during freeze: %s", record.Status)
		}
	}
}

type lostRunningProvider struct {
	providerstore.Store
	target string
	saved  chan struct{}
}

func (s lostRunningProvider) SaveProvider(ctx context.Context, snapshot providerstore.Snapshot) error {
	if err := s.Store.SaveProvider(ctx, snapshot); err != nil {
		return err
	}
	if snapshot.Name == s.target && snapshot.Status == "running" {
		close(s.saved)
		return errors.Join(contextstore.ErrUnverified, errors.New("receipt-test-detail"))
	}
	return nil
}

func TestUnknownProviderCompletionIsVisibleAfterAcceptance(t *testing.T) {
	ctx := t.Context()
	db := testpostgres.New(t)
	gate := openContextWriter(t, db)
	resources := postgres.NewContextStore(db, gate.VerifyWriter)
	store := lostRunningProvider{Store: resources, target: "uncertain", saved: make(chan struct{})}
	reg := restoreTestRegistry("stub")
	providers := provider.NewManager(ctx, reg, nil, nil, nil, log.New(io.Discard, "", 0), provider.WithPersistence(store))
	t.Cleanup(providers.Wait)
	_, _, manager := newContextBackupRestoreServer(t)
	h := NewHandler(config.AppConfig{}, Services{Providers: providers, Instances: manager, Snapshots: resources})
	accepted := serveControlPlaneInventoryRequest(h, "POST", providersPath, `{"name":"uncertain","adapter":{"identifier":"stub","config":{}},"enabled":true}`)
	if accepted.Code != 202 || !strings.Contains(accepted.Body.String(), `"status":"starting"`) {
		t.Fatal(accepted.Code, accepted.Body)
	}
	select {
	case <-store.saved:
	case <-time.After(4 * time.Second):
		t.Fatal("provider not saved")
	}
	// Publication and the next control read share the same lock.
	status := serveControlPlaneInventoryRequest(h, "GET", "/control/revision", "")
	if status.Code != 200 || !strings.Contains(status.Body.String(), `"contextState":"change_unverified"`) || !strings.Contains(status.Body.String(), `"uncertainProviders":["uncertain"]`) {
		t.Fatal(status.Code, status.Body)
	}
	if item, ok := providers.ProviderMetadataFor("uncertain"); !ok || item.Running || item.Status != provider.StatusFailed || item.StartupError != contextstore.ErrChangeUnverified.Error() {
		t.Fatal("misleading or raw provider status", item.Status, item.StartupError)
	}
	if result := serveControlPlaneInventoryRequest(h, "POST", instancesPath, createInstancePayload("blocked", "uncertain")); result.Code != 503 || !strings.Contains(result.Body.String(), "context_change_unverified") {
		t.Error("allowed configuration on another manager", result.Code)
	}
	rows, err := resources.LoadProviders(ctx)
	if err != nil || len(rows) != 1 || rows[0].Status != "running" {
		t.Fatal("overwrote the unknown outcome", err)
	}
}
