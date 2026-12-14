package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/coachpo/meltica/internal/app/control"
	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres/sqlc"
	strategiestest "github.com/coachpo/meltica/internal/testutil/strategies"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

func TestMain(m *testing.M) { os.Exit(testpostgres.Run(m)) }

func gatewayConfig(t *testing.T, addr, dir string) string {
	t.Helper()
	data := fmt.Sprintf(`environment: ci
apiServer:
  addr: %q
eventbus:
  bufferSize: 64
  fanoutWorkers: auto
pools:
  event:
    size: 32
  orderRequest:
    size: 8
telemetry:
  serviceName: local-integration
  enableMetrics: false
database:
  runMigrations: true
strategies:
  directory: %q
`, addr, dir)
	file := filepath.Join(t.TempDir(), "gateway.yaml")
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MELTICA_API_AUTH_TOKEN", "local-control-only")
	return file
}

func TestOccupiedPortFailsBeforeDatabaseOrReadiness(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var logs strings.Builder
	t.Setenv("DATABASE_URL", "postgres://127.0.0.1:1/unreachable")
	file := gatewayConfig(t, listener.Addr().String(), strategiestest.WriteStubStrategies(t))
	err = runGateway(t.Context(), log.New(&logs, "", 0), file)
	if err == nil || !strings.Contains(err.Error(), "bind control API") || strings.Contains(logs.String(), "listening") || strings.Contains(logs.String(), "migrations") {
		t.Fatalf("misreported readiness: %v, %s", err, logs.String())
	}
}

type readyLog chan string

func (ch readyLog) Write(data []byte) (int, error) {
	if address, ok := strings.CutPrefix(string(data), "control API listening on "); ok {
		ch <- strings.TrimSpace(address)
	}
	return len(data), nil
}

func startTestGateway(t *testing.T, file string) (string, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	ready := make(readyLog, 1)
	done := make(chan error, 1)
	go func() { done <- runGateway(ctx, log.New(ready, "", 0), file) }()
	select {
	case addr := <-ready:
		return "http://" + addr, func() {
			t.Helper()
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("shutdown timed out")
			}
		}
	case err := <-done:
		t.Fatalf("bootstrap: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("startup timed out")
	}
	return "", nil
}

// The client closes its socket immediately after sending Terminate. The
// PostgreSQL backend exits independently, so the first pg_stat_activity
// snapshot can still include its PID. Each sample is a new transaction.
func assertNoDatabaseSessions(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	retry := time.NewTicker(5 * time.Millisecond)
	defer retry.Stop()
	const query = `SELECT coalesce(array_agg(pid ORDER BY pid), '{}')
  FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid()`
	var remaining []int32
	for {
		var pids []int32
		if err := db.QueryRow(ctx, query).Scan(&pids); err != nil {
			t.Fatalf("inspect database sessions (previous PIDs %v): %v", remaining, err)
		}
		if len(pids) == 0 {
			return
		}
		remaining = pids
		select {
		case <-ctx.Done():
			t.Fatalf("%d database connections leaked: PIDs %v", len(remaining), remaining)
		case <-retry.C:
		}
	}
}

func assertStartupRollback(t *testing.T, db *pgxpool.Pool, logs string) {
	t.Helper()
	// Cleanup failures on the startup error path are reported separately
	// from the original error returned to the caller.
	if strings.Contains(logs, "startup cleanup:") || !strings.Contains(logs, "shutdown: closing database pool completed") {
		t.Error("failed startup did not report clean database shutdown")
	}
	assertNoDatabaseSessions(t, db)
}

func TestGatewayBootstrapRunsCompositionStartAndShutdown(t *testing.T) {
	db := testpostgres.New(t)
	t.Setenv("DATABASE_URL", db.Config().ConnString())
	ctx := t.Context()
	dir := strategiestest.WriteStubStrategies(t)
	file := gatewayConfig(t, "127.0.0.1:0", dir)
	base, stop := startTestGateway(t, file)
	client := http.Client{Timeout: 2 * time.Second}
	var review struct {
		Revision string `json:"revision"`
	}
	request := func(method, path, payload string, want int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, base+path, strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer local-control-only")
		if method == http.MethodPost && review.Revision != "" {
			req.Header.Set("X-Meltica-Revision", review.Revision)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s %s: %v, %d %s", method, path, err, res.StatusCode, data)
		}
		return data
	}
	request("POST", "/providers", `{"name":"paper","adapter":{"identifier":"binance","config":{}},"enabled":false}`, 202)
	if err := json.Unmarshal(request("GET", "/control/revision", "", 200), &review); err != nil {
		t.Fatal(err)
	}
	request("POST", "/strategy/instances", `{"id":"test","strategy":{"identifier":"noop","config":{"dry_run":true}},"scope":{"paper":{"symbols":["BTC-USDT"]}}}`, 201)
	before := request("GET", "/context/backup", "", 200)
	stop()
	assertNoDatabaseSessions(t, db)
	instances := postgres.NewContextStore(db, context.Context.Err)
	snapshots, err := instances.Load(ctx)
	if err != nil || len(snapshots) != 1 || snapshots[0].Strategy.Hash == "" {
		t.Fatalf("snapshot: %v", err)
	}
	// Simulate a previous process exiting with active, dynamically configured
	// connections. A restart is not permission to reconnect to a venue.
	snapshots[0].Running = true
	if err := instances.Save(ctx, snapshots[0]); err != nil {
		t.Fatal(err)
	}
	providers := postgres.NewContextStore(db, context.Context.Err)
	if err := providers.SaveRoutes(ctx, "paper", []providerstore.RouteSnapshot{{Type: schema.RouteTypeTrade}}); err != nil {
		t.Fatal(err)
	}
	base, stop = startTestGateway(t, file)
	var after control.Backup
	raw := request("GET", "/context/backup", "", 200)
	if err := json.Unmarshal(raw, &after); err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(before) || len(after.Lambdas) != 1 || after.Lambdas[0].Strategy.Hash != snapshots[0].Strategy.Hash {
		t.Fatal("restart changed provider or revision")
	}
	reloaded, err := instances.Load(ctx)
	if err != nil || len(reloaded) != 1 || reloaded[0].Running {
		t.Fatalf("unavailable connection not stopped: %v", err)
	}
	routes, err := providers.LoadRoutes(ctx, "paper")
	if err != nil || len(routes) != 0 {
		t.Fatalf("orphaned subscriptions survived restart: %v", err)
	}
	stop()
	assertNoDatabaseSessions(t, db)

	// A corrupt durable reference must not silently disappear and later be
	// overwritten by a partial export.
	if err := instances.Save(ctx, strategystore.Snapshot{OriginID: "aa00b792-dcf8-433e-9061-ec4e596451f6", ID: "orphan", Strategy: strategystore.Strategy{Identifier: "missing"}, ProviderSymbols: map[string][]string{"unknown": {"BTC-USDT"}}}); err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	if err := runGateway(ctx, log.New(&logs, "", 0), file); err == nil || !strings.Contains(err.Error(), "unknown persisted provider") {
		t.Fatalf("unexpected corrupt snapshot behavior: %v", err)
	}
	assertStartupRollback(t, db, logs.String())
}

func TestGatewayDoesNotLoadSnapshotsWhileRestoreIsUnsettled(t *testing.T) {
	db := testpostgres.New(t)
	t.Setenv("DATABASE_URL", db.Config().ConnString())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	file := gatewayConfig(t, "127.0.0.1:0", strategiestest.WriteStubStrategies(t))
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if locked, err := sqlc.New(tx).TryRestoreBarrier(ctx); err != nil || !locked {
		t.Fatal(locked, err)
	}
	var logs strings.Builder
	if err := runGateway(ctx, log.New(&logs, "", 0), file); err == nil || !strings.Contains(err.Error(), "restore outcome unverified") || strings.Contains(logs.String(), "instances registered") || strings.Contains(logs.String(), "control API listening") {
		t.Fatal("gateway loaded during restore:", err, logs.String())
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	assertStartupRollback(t, db, logs.String())
	_, stop := startTestGateway(t, file)
	stop()
	assertNoDatabaseSessions(t, db)
}
