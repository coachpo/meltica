package httpserver

import (
	"context"
	"io"
	"log"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	json "github.com/goccy/go-json"
	"github.com/google/uuid"

	"time"

	"github.com/coachpo/meltica/internal/app/control"
	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/lambda/runtime"
	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	strategiestest "github.com/coachpo/meltica/internal/testutil/strategies"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

func TestContextTransactionPreservesOrdersAndRestoresRuntimeAfterConflict(t *testing.T) {
	ctx := t.Context()
	db := testpostgres.New(t)
	cfg := config.AppConfig{Strategies: config.StrategiesConfig{Directory: strategiestest.WriteStubStrategies(t)}, Risk: httpTestRiskConfig()}
	logger := log.New(io.Discard, "", 0)
	bus := eventbus.NewMemoryBus(eventbus.MemoryConfig{})
	t.Cleanup(bus.Close)
	table := dispatcher.NewTable()
	gate := openContextWriter(t, db)
	resources := postgres.NewContextStore(db, gate.VerifyWriter)
	orders := postgres.NewOrderStore(db, gate.VerifyWriter)
	providers := provider.NewManager(ctx, restoreTestRegistry("stub", "other"), nil, nil, table, logger, provider.WithPersistence(resources))
	t.Cleanup(providers.Wait)
	manager, err := runtime.NewManager(ctx, cfg, bus, nil, providers, logger, dispatcher.NewRegistrar(table, providers), runtime.WithStrategyStore(resources))
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(cfg, Services{Instances: manager, Providers: providers, Orders: orders, Snapshots: resources})
	request := func(method, path, payload string, want int) string {
		t.Helper()
		resp := serveControlPlaneInventoryRequest(handler, method, path, payload)
		if resp.Code != want {
			t.Fatalf("%s %s: expected %d, got %d: %s", method, path, want, resp.Code, resp.Body.String())
		}
		if strings.Contains(resp.Body.String(), "test-hidden") {
			t.Fatal("secret visible in API response")
		}
		return resp.Body.String()
	}
	request("POST", providersPath, `{"name":"paper","adapter":{"identifier":"stub","config":{"api_key":"test-hidden","depth":1}},"enabled":false}`, 202)
	request("PUT", "/providers/paper", `{"name":"paper","adapter":{"identifier":"stub","config":{"depth":2}},"enabled":false}`, 200)
	request("POST", instancesPath, createInstancePayload("paper-run", "paper"), 201)
	request("POST", "/providers/paper/start", "", 202)
	waitForProviderRunning(t, providers, "paper")
	request("POST", "/strategy/instances/paper-run/start", "", 200)
	origin, _ := manager.Instance("paper-run")
	order := orderstore.Order{OriginID: origin.OriginID, ID: uuid.NewString(), Provider: "paper", StrategyInstance: "paper-run", ClientOrderID: "order-1", Symbol: "BTC-USDT", Quantity: "1", Side: "Buy", Type: "Market", State: "FILLED"}
	if err := orders.CreateOrder(ctx, order); err != nil {
		t.Fatal(err)
	}
	export := request("GET", contextBackupPath, "", 200)
	var doc control.Backup
	if err := json.Unmarshal([]byte(export), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Lambdas) != 1 || len(doc.Providers) != 1 || doc.Lambdas[0].Strategy.Hash == "" {
		t.Fatal("missing durable backup data")
	}
	hash := doc.Lambdas[0].Strategy.Hash
	empty := control.Backup{Providers: []config.ProviderSpec{}, Lambdas: []config.LambdaSpec{}, Risk: doc.Risk}
	empty.Risk.MaxPositionSize = "99"
	data, err := json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	request("POST", contextBackupPath, string(data), 409)
	active, ok := manager.Instance("paper-run")
	if !ok || !active.Running || active.Strategy.Hash != hash || manager.RiskLimits().MaxPositionSize.String() != "10" {
		t.Fatal("rejected import did not resume prior state")
	}
	check := func(running bool) {
		t.Helper()
		items, err := resources.Load(ctx)
		if err != nil || len(items) != 1 || items[0].Strategy.Hash != hash || items[0].Running != running {
			t.Fatalf("persisted strategy lost: %v", err)
		}
		rows, err := orders.ListOrders(ctx, orderstore.OrderQuery{StrategyInstance: "paper-run", Limit: 10})
		if err != nil || len(rows) != 1 || rows[0].ID != order.ID {
			t.Fatalf("lost order identity: %v", err)
		}
		connections, err := resources.LoadProviders(ctx)
		if err != nil || len(connections) != 1 {
			t.Fatalf("lost connection: %v", err)
		}
		settings := connections[0].Config["config"].(map[string]any)
		if settings["api_key"] != "test-hidden" || settings["depth"] != float64(2) {
			t.Fatal("edit or import lost saved connection settings")
		}
	}
	check(true)
	for range 2 {
		request("POST", contextBackupPath, export, 200)
		check(false)
		detail, _ := providers.ProviderMetadataFor("paper")
		instance, _ := manager.Instance("paper-run")
		routes, err := resources.LoadRoutes(ctx, "paper")
		if err != nil || len(routes) != 0 || len(table.Routes()) != 0 || detail.Running || instance.Running {
			t.Fatalf("unexpected active context after import: %v", err)
		}
	}
	request("PUT", "/providers/paper", `{"name":"paper","adapter":{"identifier":"other","config":{}},"enabled":false}`, 409)
	check(false)
	request("POST", contextBackupPath, strings.Replace(export, `"adapter":"stub"`, `"adapter":"other"`, 1), 409)
	check(false)
	request("PUT", "/providers/paper", `{"name":"paper","adapter":{"identifier":"stub","config":{}},"enabled":false,"clearCredentials":true}`, 200)
	cleared, err := resources.LoadProviders(ctx)
	if err != nil || len(cleared) != 1 || cleared[0].Config["config"] != nil {
		t.Fatal("explicit credential clearing failed")
	}
	working := order
	working.ID, working.ClientOrderID, working.State = uuid.NewString(), "order-2", "PENDING"
	if err := orders.CreateOrder(ctx, working); err != nil {
		t.Fatal(err)
	}
	request("PUT", "/strategy/instances/paper-run", updateInstancePayload("paper-run", "paper"), 200)
	request("POST", contextBackupPath, export, 200)
	still, err := orders.ListOrders(ctx, orderstore.OrderQuery{StrategyInstance: "paper-run"})
	if err != nil || len(still) != 2 {
		t.Fatal("order owner detached", still, err)
	}
	changed := strings.Replace(export, "BTC-USDT", "ETH-USDT", 1)
	request("POST", contextBackupPath, changed, 200)
	replacement, _ := manager.Instance("paper-run")
	if replacement.OriginID == origin.OriginID {
		t.Fatal("scope replacement adopted old orders")
	}
	archived, err := orders.ListOrders(ctx, orderstore.OrderQuery{OriginID: origin.OriginID, ArchivedOnly: true})
	if err != nil || len(archived) != 2 || archived[0].RetiredAt == nil || archived[0].Strategy != "logging" || archived[0].StrategyHash != hash {
		t.Fatal("owner history lost", archived, err)
	}
	current, err := orders.ListOrders(ctx, orderstore.OrderQuery{StrategyInstance: "paper-run"})
	if err != nil || len(current) != 0 {
		t.Fatal("history crossed identities", current, err)
	}
	newest := working
	newest.OriginID, newest.ID, newest.ClientOrderID, newest.Symbol = replacement.OriginID, uuid.NewString(), "order-3", "ETH-USDT"
	if err := orders.CreateOrder(ctx, newest); err != nil {
		t.Fatal(err)
	}
	request("DELETE", "/strategy/instances/paper-run", "", 200)
	request("POST", instancesPath, createInstancePayload("paper-run", "paper"), 201)
	recreated, _ := manager.Instance("paper-run")
	if recreated.OriginID == origin.OriginID || recreated.OriginID == replacement.OriginID {
		t.Fatal("reused id")
	}
	old, err := orders.ListOrders(ctx, orderstore.OrderQuery{ArchivedOnly: true})
	if err != nil || len(old) != 3 {
		t.Fatal(len(old), err)
	}
	request("DELETE", "/strategy/instances/paper-run", "", 200)
	if code := serveControlPlaneInventoryRequest(handler, "GET", "/orders", "").Code; code != 403 {
		t.Fatal("unprotected history", code)
	}
	cfg.APIServer.AuthToken = "history-test"
	history := NewHandler(cfg, Services{Instances: manager, Providers: providers, Orders: orders})
	if code := serveControlPlaneInventoryRequest(history, "GET", "/orders", "").Code; code != 401 {
		t.Fatal("missing bearer", code)
	}
	read := func(path string, want int) string {
		t.Helper()
		r := serveJSONRequest(history, "GET", path, "", "history-test")
		if r.Code != want || strings.Contains(r.Body.String(), "test-hidden") {
			t.Fatal(path, r.Code)
		}
		return r.Body.String()
	}
	read("/orders?originId=not-a-uuid", 400)
	read("/orders?limit=201", 400)
	read("/orders?state=bad", 400)
	read("/orders?archived=maybe", 400)
	read("/orders/foo/executions", 400)
	page := read("/orders?archived=true&state=PENDING&provider=paper&q=BTC&limit=1", 200)
	if !strings.Contains(page, "order-2") || strings.Contains(page, "order-3") || !strings.Contains(page, origin.OriginID) || !strings.Contains(page, "retiredAt") {
		t.Fatal("filtered journal", page)
	}
	more := read("/orders?archived=true&limit=1", 200)
	if !strings.Contains(more, `"more":true`) {
		t.Fatal(more)
	}
	riskGate := risk.NewManager(risk.Limits{MaxConcurrentOrders: 1, OrderBurst: 20, OrderThrottle: 50})
	accounts := ledger.Ledger{Risk: riskGate, Orders: orders}
	if err := accounts.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	if got := riskGate.Reservations(); got[origin.OriginID] != 1 || got[replacement.OriginID] != 1 {
		t.Fatalf("restart lost archived commitments: %v", got)
	}
	fill := schema.ExecReportPayload{ClientOrderID: working.ClientOrderID, ExchangeOrderID: "744", OrderType: schema.OrderTypeMarket, Side: schema.TradeSideBuy, Quantity: "1", FilledQuantity: "1", AvgFillPrice: "101", State: schema.ExecReportStateFILLED, Timestamp: time.Now()}
	evt := schema.Event{Type: schema.EventTypeExecReport, Provider: working.Provider, Symbol: working.Symbol, Payload: fill}
	if err := accounts.Apply(ctx, &evt); err != nil || evt.ConsumerID != "" {
		t.Fatal("retired owner routed a late trade", evt.ConsumerID, err)
	}
	if got := riskGate.Reservations(); got[origin.OriginID] != 0 || got[replacement.OriginID] != 1 {
		t.Fatal("settled the wrong order", got)
	}
	fills := read("/orders/"+working.ID+"/executions", 200)
	if !strings.Contains(fills, origin.OriginID) || !strings.Contains(fills, `"price":"101"`) {
		t.Fatal(fills)
	}
	page = read("/orders?originId="+origin.OriginID+"&q=order-2", 200)
	if !strings.Contains(page, `"state":"FILLED"`) || strings.Contains(page, "order-3") {
		t.Fatal(page)
	}
	request("DELETE", "/providers/paper", "", 409)
	if !providers.HasProvider("paper") {
		t.Fatal("provider disappeared despite reference protection")
	}
}

func openContextWriter(t *testing.T, db *pgxpool.Pool) *risk.Manager {
	t.Helper()
	gate, err := risk.Open(t.Context(), risk.Limits{}, postgres.NewRiskJournal(db))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := gate.Close(context.Background(), true); err != nil {
			t.Error(err)
		}
	})
	return gate
}
