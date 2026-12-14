// Command gateway launches the Meltica runtime entrypoint.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/app/catalog"
	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/lab"
	lambdaruntime "github.com/coachpo/meltica/internal/app/lambda/runtime"
	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/app/spending"
	"github.com/coachpo/meltica/internal/domain/outboxstore"
	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/infra/adapters"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/gitmarket"
	"github.com/coachpo/meltica/internal/infra/marketdata"
	"github.com/coachpo/meltica/internal/infra/persistence/migrations"
	postgresstore "github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/infra/pool"
	httpserver "github.com/coachpo/meltica/internal/infra/server/http"
	"github.com/coachpo/meltica/internal/infra/telemetry"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sourcegraph/conc"
)

const (
	defaultConfigPath            = "config/app.yaml"
	configPathEnvVar             = "MELTICA_CONFIG_PATH"
	gatewayLoggerPrefix          = "gateway "
	eventPoolName                = "Event"
	orderRequestPoolName         = "OrderRequest"
	shutdownTimeout              = 30 * time.Second
	controlServerShutdownTimeout = 5 * time.Second
	lifecycleShutdownTimeout     = 10 * time.Second
	dataBusShutdownTimeout       = 2 * time.Second
	poolManagerShutdownTimeout   = 5 * time.Second
	telemetryShutdownTimeout     = 5 * time.Second
	controlReadHeaderTimeout     = 5 * time.Second
	databaseConnectTimeout       = 15 * time.Second
	databaseShutdownTimeout      = 5 * time.Second
)

type gatewayComposition struct {
	apiServer *http.Server
	listener  net.Listener
	lifecycle *conc.WaitGroup
	shutdown  gracefulShutdownConfig
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "validate" {
		os.Exit(validateSource(os.Args[2:], os.Stdout, os.Stderr))
	}
	cfgPathFlag := parseFlags()
	ctx, cancel := newSignalContext()
	defer cancel()
	logger := newGatewayLogger()
	if err := runGateway(ctx, logger, resolveConfigPath(cfgPathFlag)); err != nil {
		logger.Fatal(err)
	}
}

func runGateway(signals context.Context, logger *log.Logger, cfgPath string) error {
	// On a normal shutdown, drain the HTTP control surface before canceling
	// the providers and VMs it manages. Initialization itself is cancelable.
	ctx, cancel := context.WithCancel(context.WithoutCancel(signals))
	defer cancel()
	stop := context.AfterFunc(signals, cancel)
	composition, err := composeGateway(ctx, logger, cfgPath, cancel)
	stop()
	if err != nil {
		return err
	}
	return serveGateway(signals, logger, composition)
}

func serveGateway(signals context.Context, logger *log.Logger, g gatewayComposition) error {
	finished := make(chan error, 1)
	g.lifecycle.Go(func() {
		err := g.apiServer.Serve(g.listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		finished <- err
	})
	logger.Printf("control API listening on %s", g.listener.Addr())
	var serveErr error
	select {
	case <-signals.Done():
		logger.Print("shutdown signal received, initiating graceful shutdown")
	case err := <-finished:
		if err != nil {
			serveErr = fmt.Errorf("serve control API: %w", err)
		}
	}
	shutdownCtx, cancel := newGatewayShutdownContext()
	defer cancel()
	started := time.Now()
	shutdownErr := performGracefulShutdown(shutdownCtx, logger, g.shutdown)
	logger.Printf("shutdown completed in %v", time.Since(started))
	return errors.Join(serveErr, shutdownErr)
}

func newGatewayShutdownContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), shutdownTimeout)
}

func composeGateway(ctx context.Context, logger *log.Logger, cfgPath string, mainCancel context.CancelFunc) (gatewayComposition, error) {
	appCfg, err := config.Load(ctx, cfgPath)
	if err != nil {
		return gatewayComposition{}, fmt.Errorf("load config: %w", err)
	}
	logger.Printf("configuration loaded: env=%s, providers=%d", appCfg.Environment, len(appCfg.Providers))
	limits, err := risk.ParseLimits(appCfg.Risk)
	if err != nil {
		return gatewayComposition{}, fmt.Errorf("validate risk config: %w", err)
	}
	// Reserve the endpoint before migrations, provider startup or any other
	// durable writes. Serve takes ownership only after initialization.
	listen := new(net.ListenConfig)
	listener, err := listen.Listen(ctx, "tcp", appCfg.APIServer.Addr)
	if err != nil {
		return gatewayComposition{}, fmt.Errorf("bind control API: %w", err)
	}
	lifecycle := &conc.WaitGroup{}
	var shutdown gracefulShutdownConfig
	shutdown.mainCancel = mainCancel
	shutdown.lifecycle = lifecycle
	ready := false
	defer func() {
		if ready {
			return
		}
		_ = listener.Close()
		cleanup, cancel := newGatewayShutdownContext()
		defer cancel()
		if err := performGracefulShutdown(cleanup, logger, shutdown); err != nil {
			logger.Printf("startup cleanup: %v", err)
		}
	}()
	tp, err := initTelemetry(ctx, logger, appCfg)
	if err != nil {
		return gatewayComposition{}, fmt.Errorf("initialize telemetry: %w", err)
	}
	shutdown.telemetry = tp
	if err := runDatabaseMigrations(ctx, logger, appCfg.Database); err != nil {
		return gatewayComposition{}, fmt.Errorf("apply database migrations: %w", err)
	}
	dbPool, err := initDatabase(ctx, logger, appCfg.Database)
	if err != nil {
		return gatewayComposition{}, fmt.Errorf("connect database: %w", err)
	}
	shutdown.dbPool = dbPool
	outboxStore := postgresstore.NewOutboxStore(dbPool)
	controls, err := risk.Open(ctx, limits, postgresstore.NewRiskJournal(dbPool))
	if err != nil {
		return gatewayComposition{}, fmt.Errorf("restore risk gate: %w", err)
	}
	shutdown.gate = controls
	orderStore := postgresstore.NewOrderStore(dbPool, controls.VerifyWriter)
	snapshots := postgresstore.NewContextStore(dbPool, controls.VerifyWriter)
	if err := snapshots.CheckRestoreSettled(ctx); err != nil {
		return gatewayComposition{}, fmt.Errorf("load context: %w", err)
	}
	wallets := spending.New(postgresstore.NewTransferStore(dbPool), controls.PendingIDs, controls.VerifyWriter)
	accounts := &ledger.Ledger{Orders: orderStore, Risk: controls}
	if err := accounts.Restore(ctx); err != nil {
		return gatewayComposition{}, fmt.Errorf("restore accounts: %w", err)
	}
	poolMgr, err := buildPoolManager(appCfg.Pools)
	if err != nil {
		return gatewayComposition{}, fmt.Errorf("initialise pools: %w", err)
	}
	shutdown.poolMgr = poolMgr
	bus := newEventBus(appCfg.Eventbus, poolMgr, outboxStore, accounts, logger)
	shutdown.dataBus = bus

	table := dispatcher.NewTable()
	registry := provider.NewRegistry()
	adapters.RegisterAll(registry)
	providers := provider.NewManager(ctx, registry, poolMgr, bus, table, logger, provider.WithPersistence(snapshots), provider.WithAccountLoss(controls.Interrupt))
	lifecycle.Go(func() { <-ctx.Done(); providers.Wait() })
	registrar := dispatcher.NewRegistrar(table, providers)
	manager, err := lambdaruntime.NewManager(ctx, appCfg, bus, poolMgr, providers, logger, registrar,
		lambdaruntime.WithStrategyStore(snapshots), lambdaruntime.WithLedger(accounts, wallets))
	if err != nil {
		return gatewayComposition{}, fmt.Errorf("initialise strategy manager: %w", err)
	}
	lifecycle.Go(func() { <-ctx.Done(); manager.Wait() })
	if err := restoreRuntime(ctx, appCfg, providers, manager, snapshots, snapshots); err != nil {
		return gatewayComposition{}, fmt.Errorf("restore runtime: %w", err)
	}
	logger.Printf("strategy instances registered: %d", len(manager.Instances()))

	jobs := archive.NewJobs(ctx)
	lifecycle.Go(func() { <-ctx.Done(); jobs.Close() })
	data := archive.New(postgresstore.NewMarketStore(dbPool), marketdata.New())
	simulator := lab.New(data, postgresstore.NewSimulationStore(dbPool), manager.ResolveStrategySelector)
	apiServer := buildAPIServer(appCfg, httpserver.Services{
		Instances: manager, Providers: providers, Orders: orderStore, Snapshots: snapshots,
		Sources: catalog.New(snapshots, gitmarket.Fetcher{ConfigFile: appCfg.Strategies.MarketplaceGitConfig}),
		Markets: data, Jobs: jobs, Lab: simulator, Transfers: wallets,
	})
	apiServer.BaseContext = func(net.Listener) context.Context { return ctx }
	shutdown.server = apiServer
	ready = true
	return gatewayComposition{apiServer: apiServer, listener: listener, lifecycle: lifecycle, shutdown: shutdown}, nil
}

func parseFlags() string {
	cfgPath := flag.String("config", "", fmt.Sprintf("Path to application configuration file (default: %s)", defaultConfigPath))
	flag.Parse()
	return *cfgPath
}

func newSignalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
}

func newGatewayLogger() *log.Logger {
	return log.New(os.Stdout, gatewayLoggerPrefix, log.LstdFlags|log.Lmicroseconds)
}

func initTelemetry(ctx context.Context, logger *log.Logger, appCfg config.AppConfig) (*telemetry.Provider, error) {
	telemetryCfg := telemetry.DefaultConfig()
	if appCfg.Telemetry.OTLPEndpoint != "" {
		telemetryCfg.OTLPEndpoint = appCfg.Telemetry.OTLPEndpoint
	}
	if appCfg.Telemetry.ServiceName != "" {
		telemetryCfg.ServiceName = appCfg.Telemetry.ServiceName
	}
	telemetryCfg.Environment = string(appCfg.Environment)
	telemetryCfg.OTLPInsecure = appCfg.Telemetry.OTLPInsecure
	telemetryCfg.Enabled = telemetryCfg.Enabled && appCfg.Telemetry.EnableMetrics

	provider, err := telemetry.NewProvider(ctx, telemetryCfg)
	if err != nil {
		return nil, fmt.Errorf("initialize telemetry provider: %w", err)
	}

	if telemetryCfg.Enabled {
		logger.Printf("telemetry initialized: service=%s", telemetryCfg.ServiceName)
	} else {
		logger.Printf("telemetry disabled")
	}
	return provider, nil
}

func initDatabase(ctx context.Context, logger *log.Logger, dbCfg config.DatabaseConfig) (*pgxpool.Pool, error) {
	poolCfg, err := pgxpool.ParseConfig(dbCfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("parse database dsn: %w", err)
	}

	poolCfg.MaxConns = dbCfg.MaxConns
	poolCfg.MinConns = dbCfg.MinConns
	poolCfg.MaxConnLifetime = dbCfg.MaxConnLifetime
	poolCfg.MaxConnIdleTime = dbCfg.MaxConnIdleTime
	poolCfg.HealthCheckPeriod = dbCfg.HealthCheckPeriod
	poolCfg.ConnConfig.ConnectTimeout = databaseConnectTimeout

	connectCtx, cancel := context.WithTimeout(ctx, databaseConnectTimeout)
	defer cancel()

	pool, err := pgxpool.NewWithConfig(connectCtx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}

	pingCtx, pingCancel := context.WithTimeout(ctx, databaseConnectTimeout)
	defer pingCancel()

	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("database ping: %w", err)
	}

	logger.Printf("database connected: maxConns=%d minConns=%d runMigrations=%t",
		poolCfg.MaxConns, poolCfg.MinConns, dbCfg.RunMigrations)

	postgresstore.ObservePoolMetrics(pool, "primary")

	return pool, nil
}

func buildPoolManager(cfg config.PoolConfig) (*pool.PoolManager, error) {
	manager := pool.NewPoolManager()
	eventQueueSize := cfg.Event.QueueSize()
	if err := manager.RegisterPool(eventPoolName, cfg.Event.Size, eventQueueSize, func() interface{} { return new(schema.Event) }); err != nil {
		return nil, fmt.Errorf("register Event pool: %w", err)
	}
	orderQueueSize := cfg.OrderRequest.QueueSize()
	if err := manager.RegisterPool(orderRequestPoolName, cfg.OrderRequest.Size, orderQueueSize, func() interface{} { return new(schema.OrderRequest) }); err != nil {
		return nil, fmt.Errorf("register OrderRequest pool: %w", err)
	}
	return manager, nil
}

func newEventBus(cfg config.EventbusConfig, pools *pool.PoolManager, outbox outboxstore.Store, accounts *ledger.Ledger, logger *log.Logger) eventbus.Bus {
	memoryBus := eventbus.NewMemoryBus(eventbus.MemoryConfig{
		BufferSize:               cfg.BufferSize,
		FanoutWorkers:            cfg.FanoutWorkerCount(),
		ExtensionPayloadCapBytes: cfg.ExtensionPayloadCapBytes,
		Pools:                    pools,
	})
	return eventbus.NewDurableBus(
		memoryBus,
		outbox,
		eventbus.WithDurableLogger(logger),
		eventbus.WithProjection(accounts.Apply),
		eventbus.WithDurablePoolManager(pools),
		eventbus.WithExtensionPayloadCapBytes(cfg.ExtensionPayloadCapBytes),
	)
}

// Validate both persisted catalogs before opening any provider connection
// or activating a strategy. A stable alias cannot change venues at boot.
func restoreRuntime(ctx context.Context, cfg config.AppConfig, providers *provider.Manager, manager *lambdaruntime.Manager, connections providerstore.Store, instances strategystore.Store) error {
	snapshots, err := connections.LoadProviders(ctx)
	if err != nil {
		return fmt.Errorf("load provider snapshots: %w", err)
	}
	known := make(map[string]string)
	for _, item := range snapshots {
		if !providers.Registry().HasAdapter(item.Adapter) {
			return fmt.Errorf("provider %s: unknown persisted adapter %s", item.Name, item.Adapter)
		}
		if err := providers.Restore(item); err != nil {
			return fmt.Errorf("restore provider %s: %w", item.Name, err)
		}
		known[item.Name] = item.Adapter
	}
	configured, err := config.BuildProviderSpecs(cfg.Providers)
	if err != nil {
		return fmt.Errorf("build provider specs: %w", err)
	}
	for _, spec := range configured {
		if err := provider.ValidateSpec(spec); err != nil {
			return fmt.Errorf("configured provider: %w", err)
		}
		if !providers.Registry().HasAdapter(spec.Adapter) {
			return fmt.Errorf("provider %s: unknown adapter %s", spec.Name, spec.Adapter)
		}
		for name, adapter := range known {
			if strings.EqualFold(name, spec.Name) && (name != spec.Name || adapter != spec.Adapter) {
				return fmt.Errorf("configured provider %s conflicts with persisted name or adapter; use a distinct name", spec.Name)
			}
		}
		known[spec.Name] = spec.Adapter
	}
	stored, err := instances.Load(ctx)
	if err != nil {
		return fmt.Errorf("load strategy snapshots: %w", err)
	}
	var resume []string
	for _, item := range stored {
		for name := range item.ProviderSymbols {
			if _, ok := known[name]; !ok {
				return fmt.Errorf("strategy %s: unknown persisted provider %s", item.ID, name)
			}
		}
		if err := manager.RestoreSnapshot(item); err != nil {
			return fmt.Errorf("strategy %s: %w", item.ID, err)
		}
		if item.Running {
			resume = append(resume, item.ID)
		}
	}
	for _, spec := range configured {
		apply := providers.Create
		if providers.HasProvider(spec.Name) {
			apply = providers.Update
		}
		if _, err := apply(ctx, spec, true); err != nil {
			return fmt.Errorf("start configured provider %s: %w", spec.Name, err)
		}
	}
	if err := manager.Resume(ctx, resume, providers.ReconcileRestoredRoutes); err != nil {
		return fmt.Errorf("resume strategies: %w", err)
	}
	return nil
}

func buildAPIServer(appCfg config.AppConfig, services httpserver.Services) *http.Server {
	handler := httpserver.NewHandler(appCfg, services)

	return &http.Server{
		Addr:                         appCfg.APIServer.Addr,
		Handler:                      handler,
		DisableGeneralOptionsHandler: false,
		TLSConfig:                    nil,
		ReadTimeout:                  30 * time.Second,
		WriteTimeout:                 0,
		IdleTimeout:                  90 * time.Second,
		MaxHeaderBytes:               0,
		TLSNextProto:                 nil,
		ConnState:                    nil,
		ErrorLog:                     nil,
		BaseContext:                  nil,
		ConnContext:                  nil,
		HTTP2:                        nil,
		Protocols:                    nil,
		ReadHeaderTimeout:            controlReadHeaderTimeout,
	}
}

type gracefulServer interface {
	Shutdown(context.Context) error
}

type lifecycleWaiter interface {
	Wait()
}

type dataBusCloser interface {
	Close()
}

type poolManagerShutdowner interface {
	Shutdown(context.Context) error
}

type telemetryShutdowner interface {
	Shutdown(context.Context) error
}

type databaseCloser interface {
	Close()
}

type gracefulShutdownConfig struct {
	gate       *risk.Manager
	server     gracefulServer
	mainCancel context.CancelFunc
	lifecycle  lifecycleWaiter
	dataBus    dataBusCloser
	poolMgr    poolManagerShutdowner
	telemetry  telemetryShutdowner
	dbPool     databaseCloser
}

func performGracefulShutdown(ctx context.Context, logger *log.Logger, cfg gracefulShutdownConfig) error {
	var failures error
	shutdownStep := func(name string, timeout time.Duration, fn func(context.Context) error) {
		stepCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		logger.Printf("shutdown: %s...", name)
		if err := fn(stepCtx); err != nil {
			failures = errors.Join(failures, fmt.Errorf("%s: %w", name, err))
			logger.Printf("shutdown: %s failed: %v", name, err)
		} else {
			logger.Printf("shutdown: %s completed", name)
		}
	}

	if cfg.server != nil {
		shutdownStep("stopping control server", controlServerShutdownTimeout, func(stepCtx context.Context) error {
			return cfg.server.Shutdown(stepCtx)
		})
	}

	logger.Print("shutdown: cancelling main context")
	if cfg.mainCancel != nil {
		cfg.mainCancel()
	}

	if cfg.lifecycle != nil {
		shutdownStep("waiting for lifecycle goroutines", lifecycleShutdownTimeout, bounded(cfg.lifecycle.Wait))
	}
	if cfg.dataBus != nil {
		shutdownStep("closing data bus", dataBusShutdownTimeout, bounded(cfg.dataBus.Close))
	}
	if cfg.poolMgr != nil {
		shutdownStep("shutting down pool manager", poolManagerShutdownTimeout, func(stepCtx context.Context) error {
			return cfg.poolMgr.Shutdown(stepCtx)
		})
	}

	if cfg.gate != nil {
		shutdownStep("checkpointing order gate", databaseShutdownTimeout, func(stepCtx context.Context) error { return cfg.gate.Close(stepCtx, failures == nil) })
	}
	if cfg.telemetry != nil {
		shutdownStep("shutting down telemetry", telemetryShutdownTimeout, func(stepCtx context.Context) error {
			return cfg.telemetry.Shutdown(stepCtx)
		})
	}

	if cfg.dbPool != nil {
		shutdownStep("closing database pool", databaseShutdownTimeout, bounded(cfg.dbPool.Close))
	}
	return failures
}

func bounded(fn func()) func(context.Context) error {
	return func(ctx context.Context) error {
		done := make(chan struct{})
		go func() { defer close(done); fn() }()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return fmt.Errorf("shutdown timeout: %w", ctx.Err())
		}
	}
}

func resolveConfigPath(flagValue string) string {
	if strings.TrimSpace(flagValue) != "" {
		return filepath.Clean(flagValue)
	}

	if envPath := strings.TrimSpace(os.Getenv(configPathEnvVar)); envPath != "" {
		return filepath.Clean(envPath)
	}

	return filepath.Clean(defaultConfigPath)
}

func runDatabaseMigrations(ctx context.Context, logger *log.Logger, dbCfg config.DatabaseConfig) error {
	if !dbCfg.RunMigrations {
		logger.Printf("database migrations disabled; skipping")
		return nil
	}

	if err := migrations.Apply(ctx, dbCfg.DSN, "", logger); err != nil {
		return fmt.Errorf("run migrations: %w", err)
	}
	return nil
}
