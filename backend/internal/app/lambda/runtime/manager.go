// Package runtime manages lambda lifecycle orchestration and strategy execution.
package runtime

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/lambda/core"
	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/app/spending"
	execution "github.com/coachpo/meltica/internal/app/spot"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/spot"
	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/pool"
)

var (
	// ErrInstanceExists is returned when attempting to create an instance that already exists.
	ErrInstanceExists = errors.New("strategy instance already exists")
	// ErrInstanceNotFound is returned when attempting to access an instance that doesn't exist.
	ErrInstanceNotFound = errors.New("strategy instance not found")
	// ErrInstanceAlreadyRunning is returned when attempting to start an already running instance.
	ErrInstanceAlreadyRunning = errors.New("strategy instance already running")
	// ErrInstanceNotRunning is returned when attempting to stop an instance that isn't running.
	ErrInstanceNotRunning = errors.New("strategy instance not running")
)

// ProviderCatalog provides access to available providers.
type ProviderCatalog interface {
	Provider(name string) (provider.Instance, bool)
}

// RouteRegistrar manages dynamic route registration for providers.
type RouteRegistrar interface {
	RegisterLambdaBatch(ctx context.Context, registrations []dispatcher.LambdaBatchRegistration) error
	UnregisterLambda(ctx context.Context, lambdaID string) error
}

// Manager coordinates lambda lifecycle and strategy execution.
type Manager struct {
	// Serialize lifecycle changes (including the check-and-delete of pinned
	// revisions) without holding the snapshot lock across I/O or callbacks.
	changes sync.Mutex
	mu      sync.RWMutex

	unverified       contextstore.PendingChanges
	restoreUncertain atomic.Bool
	pendingStops     map[string]bool
	lifecycleCtx     context.Context

	bus              eventbus.Bus
	pools            *pool.PoolManager
	providers        ProviderCatalog
	logger           *log.Logger
	registrar        RouteRegistrar
	riskManager      *risk.Manager
	jsLoader         *js.Loader
	baseline         map[string]struct{}
	dynamicInstances map[string]struct{}
	clock            func() time.Time
	strategyDir      string
	specs            map[string]config.LambdaSpec
	instances        map[string]*lambdaInstance
	strategyStore    strategystore.Store
	orderStore       orderstore.Store
	spot             *execution.Coordinator

	revisionUsage            map[string]*revisionUsage
	revisionGauge            metric.Int64ObservableGauge
	revisionLifecycleMetric  metric.Int64Counter
	uploadValidationFailures metric.Int64Counter
	tagAssignmentCounter     metric.Int64Counter
	tagDeleteCounter         metric.Int64Counter
}

// Option configures manager behaviour.
type Option func(*Manager)

// WithStrategyStore wires a strategy persistence store into the manager.
func WithStrategyStore(store strategystore.Store) Option {
	return func(m *Manager) {
		m.strategyStore = store
	}
}

// WithLedger uses the gateway's restored controls and order writer.
func WithLedger(accounts *ledger.Ledger, wallets *spending.Accounts) Option {
	return func(m *Manager) {
		m.orderStore = accounts.Orders
		m.spot = &execution.Coordinator{Ledger: accounts, Accounts: wallets, Resolve: func(name string) spot.Venue {
			if m.providers == nil {
				return nil
			}
			live, ok := m.providers.Provider(name)
			if !ok {
				return nil
			}
			venue, _ := live.(spot.Venue)
			return venue
		}}
		m.riskManager = accounts.Risk
	}
}

type lambdaInstance struct {
	base   *core.BaseLambda
	ctx    context.Context
	cancel context.CancelFunc
	strat  *js.Strategy
	revKey string
	done   chan struct{}
}

// NewManager creates a new lambda manager with the specified dependencies.
func NewManager(ctx context.Context, cfg config.AppConfig, bus eventbus.Bus, pools *pool.PoolManager, providers ProviderCatalog, logger *log.Logger, registrar RouteRegistrar, opts ...Option) (*Manager, error) {
	if logger == nil {
		logger = log.New(os.Stdout, "lambda-manager ", log.LstdFlags|log.Lmicroseconds)
	}

	limits, err := parseRiskConfig(cfg.Risk)
	if err != nil {
		return nil, fmt.Errorf("lambda manager: parse risk limits: %w", err)
	}

	dir := strings.TrimSpace(cfg.Strategies.Directory)
	if dir == "" {
		dir = "data/strategies"
	}

	loader, err := js.NewLoader(dir)
	if err != nil {
		return nil, fmt.Errorf("lambda manager: create loader: %w", err)
	}

	mgr := &Manager{
		changes:                  sync.Mutex{},
		mu:                       sync.RWMutex{},
		unverified:               contextstore.PendingChanges{},
		restoreUncertain:         atomic.Bool{},
		pendingStops:             make(map[string]bool),
		lifecycleCtx:             ctx,
		bus:                      bus,
		pools:                    pools,
		providers:                providers,
		logger:                   logger,
		registrar:                registrar,
		riskManager:              nil,
		jsLoader:                 loader,
		baseline:                 make(map[string]struct{}),
		dynamicInstances:         make(map[string]struct{}),
		clock:                    time.Now,
		strategyDir:              loader.Root(),
		specs:                    make(map[string]config.LambdaSpec),
		instances:                make(map[string]*lambdaInstance),
		strategyStore:            nil,
		orderStore:               nil,
		spot:                     nil,
		revisionUsage:            make(map[string]*revisionUsage),
		revisionGauge:            nil,
		revisionLifecycleMetric:  nil,
		uploadValidationFailures: nil,
		tagAssignmentCounter:     nil,
		tagDeleteCounter:         nil,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(mgr)
		}
	}
	if mgr.riskManager == nil {
		mgr.riskManager = risk.NewManager(limits)
	}
	var verifyOwner func() error
	if mgr.spot != nil {
		verifyOwner = mgr.verifyRestoreWriter
	}
	if err := loader.Initialize(verifyOwner); err != nil {
		return nil, fmt.Errorf("lambda manager: initialize registry: %w", err)
	}
	mgr.setupMetrics()
	if err := loader.Refresh(ctx); err != nil {
		return nil, fmt.Errorf("lambda manager: install javascript strategies: %w", err)
	}
	return mgr, nil
}

func (m *Manager) setupMetrics() {
	if m == nil {
		return
	}
	meter := otel.Meter("lambda-manager")
	gauge, err := meter.Int64ObservableGauge("strategy_revision_instances",
		metric.WithDescription("Number of running lambda instances per strategy revision"),
		metric.WithUnit("{instance}"),
		metric.WithInt64Callback(m.observeRevisionUsage),
	)
	if err == nil {
		m.revisionGauge = gauge
	} else if m.logger != nil {
		m.logger.Printf("lambda manager: register revision gauge: %v", err)
	}
	counter, err := meter.Int64Counter("strategy_revision_instances_total",
		metric.WithDescription("Lifecycle transitions for strategy revisions"),
		metric.WithUnit("{event}"),
	)
	if err == nil {
		m.revisionLifecycleMetric = counter
	} else if m.logger != nil {
		m.logger.Printf("lambda manager: register revision counter: %v", err)
	}
	failures, err := meter.Int64Counter("strategy.upload.validation_failure_total",
		metric.WithDescription("Strategy upload validation failures by stage"),
		metric.WithUnit("{event}"),
	)
	if err == nil {
		m.uploadValidationFailures = failures
	} else if m.logger != nil {
		m.logger.Printf("lambda manager: register validation failure counter: %v", err)
	}
	assigned, err := meter.Int64Counter("strategy_tag_reassigned_total",
		metric.WithDescription("Tag reassignments per strategy"),
		metric.WithUnit("{event}"),
	)
	if err == nil {
		m.tagAssignmentCounter = assigned
	} else if m.logger != nil {
		m.logger.Printf("lambda manager: register tag reassignment counter: %v", err)
	}
	deleted, err := meter.Int64Counter("strategy_tag_deleted_total",
		metric.WithDescription("Tag deletion events per strategy"),
		metric.WithUnit("{event}"),
	)
	if err == nil {
		m.tagDeleteCounter = deleted
	} else if m.logger != nil {
		m.logger.Printf("lambda manager: register tag deletion counter: %v", err)
	}
}

// Wait joins all running callbacks after the lifecycle context is canceled.
// Process shutdown must not overwrite restart intent with a manual stop.
func (m *Manager) Wait() {
	m.changes.Lock()
	defer m.changes.Unlock()
	m.mu.RLock()
	active := make([]*lambdaInstance, 0, len(m.instances))
	for _, instance := range m.instances {
		active = append(active, instance)
	}
	m.mu.RUnlock()
	for _, instance := range active {
		<-instance.done
	}
}
