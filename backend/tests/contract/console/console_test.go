// Package console_test pairs the real gateway API, embedded migrations,
// JavaScript registry and local simulator with closed test-only transports.
package console_test

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/app/catalog"
	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/lab"
	"github.com/coachpo/meltica/internal/app/lambda/runtime"
	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/app/spending"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	httpserver "github.com/coachpo/meltica/internal/infra/server/http"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
	json "github.com/goccy/go-json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

var template = flag.Bool("console-template", false, "hold one migrated PostgreSQL template for a Playwright worker")

func TestMain(m *testing.M) {
	flag.Parse()
	if *template {
		if err := holdTemplate(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(testpostgres.Run(m))
}

func holdTemplate() error {
	key, err := uuid.Parse(os.Getenv("MELTICA_CONSOLE_DATABASE_KEY"))
	if err != nil || key == uuid.Nil {
		return fmt.Errorf("missing ephemeral worker key")
	}
	// Leave room for container cleanup inside the 40s startup deadline.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	closed := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, os.Stdin)
		cancel()
		closed <- err
	}()
	return testpostgres.WithTemplate(ctx, key, func(endpoint string) error {
		fmt.Println("MELTICA_CONSOLE_TEMPLATE_READY", endpoint)
		return <-closed
	})
}

func consoleDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if !*serve {
		return testpostgres.New(t)
	}
	key, err := uuid.Parse(os.Getenv("MELTICA_CONSOLE_DATABASE_KEY"))
	if err != nil || key == uuid.Nil {
		t.Fatal("missing ephemeral worker key")
	}
	return testpostgres.Clone(t, os.Getenv("MELTICA_CONSOLE_DATABASE_ENDPOINT"), key)
}

// Playwright builds once per worker and runs a separate process per case.
// No test accounts or fixture flags ship in the gateway.
var serve = flag.Bool("console-stdio", false, "serve the fixture on loopback until standard input closes")

var loseStartReceipt = flag.Bool("lose-start-receipt", false, "withhold one instance activation receipt after commit")

var loseRestoreReceipt = flag.Bool("lose-restore-receipt", false, "withhold the context store receipt after commit")

func TestConsoleGateway(t *testing.T) {
	ctx := t.Context()
	token := uuid.NewString()
	if *serve {
		token = os.Getenv("MELTICA_CONSOLE_TEST_TOKEN")
		if uuid.Validate(token) != nil {
			t.Fatal("missing ephemeral test token")
		}
	}
	repo := newDistribution(t)
	api := newConsole(t, ctx, token, repo.URL, consoleScenario{loseStart: *loseStartReceipt, loseRestore: *loseRestoreReceipt})
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)

	for _, tc := range []struct {
		path     string
		status   int
		contains string
	}{
		{"/control/revision", 200, `"contextState":"ready"`},
		{"/strategies/modules", 200, `"name":"samples"`},
		{"/providers", 200, `"name":"fixture-account"`},
		{"/markets/instruments", 200, `okx:SPOT:X-Y`},
		{"/transfers/status", 200, `"enabled":true`},
		{"/transfers", 401, `missing or invalid bearer token`},
		{"/orders", 401, `missing or invalid bearer token`},
	} {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, tc.path, nil)
		res := httptest.NewRecorder()
		api.ServeHTTP(res, r)
		if res.Code != tc.status || !strings.Contains(res.Body.String(), tc.contains) {
			t.Fatalf("%s returned %d (expected %d with %q)", tc.path, res.Code, tc.status, tc.contains)
		}
	}
	if *serve {
		fmt.Println("MELTICA_CONSOLE_READY", server.URL, repo.URL)
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
	}
}

func consoleRequest(t *testing.T, api http.Handler, token string) func(string, string, any, string, int, any) {
	t.Helper()
	return func(method, path string, input any, revision string, status int, result any) {
		t.Helper()
		var body []byte
		if input != nil {
			data, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			body = data
		}
		req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if revision != "" {
			req.Header.Set("X-Meltica-Revision", revision)
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		if result != nil {
			if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
	}
}

type consoleScenario struct {
	loseStart, loseRestore bool
	configuredAccount      bool
}

func newConsole(t *testing.T, ctx context.Context, token, repository string, scenario consoleScenario) http.Handler {
	t.Helper()
	dir := localProbes(t)
	db := consoleDatabase(t)
	cfg := config.AppConfig{
		APIServer:  config.APIServerConfig{ManualTransfers: true, AuthToken: token, AllowedOrigins: []string{"http://127.0.0.1:3000", "http://localhost:3000"}},
		Risk:       schema.RiskConfig{MaxPositionSize: "250", MaxNotionalValue: "5000", NotionalCurrency: "USD", OrderThrottle: 5, OrderBurst: 10, PriceBandPercent: 1, MaxConcurrentOrders: 5, KillSwitchEnabled: true, MaxRiskBreaches: 3},
		Strategies: config.StrategiesConfig{Directory: dir},
	}
	account := config.ProviderSpec{Name: "fixture-account", Adapter: "okx", Config: map[string]any{"api_key": uuid.NewString(), "api_secret": uuid.NewString(), "passphrase": uuid.NewString()}}
	if scenario.configuredAccount {
		cfg.Providers = map[config.Provider]map[string]any{config.Provider(account.Name): {"adapter": map[string]any{"identifier": account.Adapter, "config": account.Config}}}
	}
	limits, err := risk.ParseLimits(cfg.Risk)
	if err != nil {
		t.Fatal(err)
	}
	gate, err := risk.Open(ctx, limits, postgres.NewRiskJournal(db))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := gate.Close(context.Background(), true); err != nil {
			t.Error(err)
		}
	})
	journal := spending.New(postgres.NewTransferStore(db), gate.PendingIDs, gate.VerifyWriter)
	orders := postgres.NewOrderStore(db, gate.VerifyWriter)
	accounts := &ledger.Ledger{Risk: gate, Orders: orders}
	table := dispatcher.NewTable()
	logger := log.New(io.Discard, "", 0)
	bus := eventbus.NewMemoryBus(eventbus.MemoryConfig{BufferSize: 32, FanoutWorkers: 1})
	t.Cleanup(bus.Close)
	resources := postgres.NewContextStore(db, gate.VerifyWriter)
	providers := provider.NewManager(ctx, closedRegistry(), nil, bus, table, logger, provider.WithPersistence(resources))
	t.Cleanup(providers.Wait)
	var instances strategystore.Store = resources
	if scenario.loseStart {
		instances = testpostgres.LostStartReceipt{Store: resources, ID: "prior-orders"}
	}
	manager, err := runtime.NewManager(ctx, cfg, bus, nil, providers, logger, dispatcher.NewRegistrar(table, providers), runtime.WithStrategyStore(instances), runtime.WithLedger(accounts, journal))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Wait)
	for _, p := range []config.ProviderSpec{
		account,
		{Name: "fixture-books", Adapter: "binance", Config: map[string]any{}},
	} {
		if _, err := providers.Create(ctx, p, p.Name == "fixture-books" || scenario.configuredAccount); err != nil {
			t.Fatal(err)
		}
	}
	for _, target := range []struct{ id, provider string }{
		{"wallet-user", "fixture-account"}, {"prior-orders", "fixture-books"},
	} {
		row, err := manager.Create(config.LambdaSpec{ID: target.id, Strategy: config.LambdaStrategySpec{Identifier: "observer", Config: map[string]any{"dry_run": true}}, ProviderSymbols: map[string]config.ProviderSymbols{target.provider: {Symbols: []string{"BTC-USDT"}}}})
		if err != nil {
			t.Fatal(err)
		}
		if (scenario.loseStart || scenario.configuredAccount) && target.id == "wallet-user" {
			if err := orders.CreateOrder(ctx, orderstore.Order{ID: uuid.NewString(), Owner: funds.OwnerKey("okx", "1234567"), OriginID: row.OriginID, StrategyInstance: row.ID, Provider: target.provider, ClientOrderID: "checked-fixture", Symbol: "BTC-USDT", Quantity: "1", Type: "Market", Side: "Buy", State: "PENDING"}); err != nil {
				t.Fatal(err)
			}
		}
		if target.id == "prior-orders" {
			// A local pending record exercises retirement with a real foreign
			// key, without invoking any order client.
			if err := orders.CreateOrder(ctx, orderstore.Order{ID: uuid.NewString(), OriginID: row.OriginID, StrategyInstance: row.ID, Provider: target.provider, ClientOrderID: "pending-fixture", Symbol: "BTC-USDT", Quantity: "1", Type: "Market", Side: "Buy", State: "PENDING"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := accounts.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	data := archive.New(postgres.NewMarketStore(db), tape{})
	jobs := archive.NewJobs(ctx)
	t.Cleanup(jobs.Close)
	for _, segment := range []string{"SPOT", "MARGIN"} {
		if _, err := data.Discover(ctx, market.Scope{Venue: "okx", Segment: segment}); err != nil {
			t.Fatal(err)
		}
	}
	var snapshots contextstore.Store = resources
	if scenario.loseRestore {
		snapshots = &testpostgres.LostRestoreReceipt{Store: snapshots}
	}
	return httpserver.NewHandler(cfg, httpserver.Services{
		Providers: providers, Instances: manager, Orders: orders, Transfers: journal, Snapshots: snapshots,
		Sources: catalog.New(resources, localOnly{url: repository}),
		Markets: data, Jobs: jobs, Lab: lab.New(data, postgres.NewSimulationStore(db), manager.ResolveStrategySelector),
	})
}
