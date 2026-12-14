// Package provider manages provider instances and their lifecycle.
package provider

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/coachpo/meltica/internal/domain/spot"
	"github.com/google/uuid"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/adapters/shared"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/pool"
	"github.com/coachpo/meltica/internal/infra/telemetry"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Manager owns provider instances materialised from the manifest.
type Manager struct {
	changes  sync.Mutex
	mu       sync.RWMutex
	registry *Registry
	pools    *pool.PoolManager
	bus      eventbus.Bus
	table    *dispatcher.Table
	logger   *log.Logger

	lifecycleCtx context.Context
	workers      sync.WaitGroup
	closing      bool

	accountFailure func()
	persistence    providerstore.Store
	unverified     contextstore.PendingChanges
	states         map[string]*providerState

	observations     metric.Registration
	cacheHitCounter  metric.Int64Counter
	cacheMissCounter metric.Int64Counter
}

// Option configures optional manager behaviour.
type Option func(*Manager)

// WithAccountLoss notifies the gateway when an accepted account event
// cannot be handed off durably, including during shutdown.
func WithAccountLoss(f func()) Option { return func(m *Manager) { m.accountFailure = f } }

// WithPersistence wires a provider persistence store into the manager.
func WithPersistence(store providerstore.Store) Option {
	return func(m *Manager) {
		m.persistence = store
	}
}

type providerState struct {
	revision      string
	pendingStop   bool
	spec          config.ProviderSpec
	instance      Instance
	subscriptions *shared.SubscriptionManager
	cancel        context.CancelFunc
	cachedRoutes  []dispatcher.Route
	cachedCatalog InstrumentCatalog
	running       bool
	status        Status
	startupErr    error
}

func (s *providerState) clearCache() {
	s.cachedCatalog = InstrumentCatalog{revision: "", rows: nil, index: nil}
	s.cachedRoutes = nil
}

func statusFromString(value string) Status {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case string(StatusPending):
		return StatusPending
	case string(StatusStarting):
		return StatusStarting
	case string(StatusRunning):
		return StatusRunning
	case string(StatusStopped):
		return StatusStopped
	case string(StatusFailed):
		return StatusFailed
	default:
		return StatusPending
	}
}

// Status represents the lifecycle state of a provider.
type Status string

const (
	// StatusPending indicates the provider is registered but not yet started.
	StatusPending Status = "pending"
	// StatusStarting indicates the provider is currently starting.
	StatusStarting Status = "starting"
	// StatusRunning indicates the provider is fully operational.
	StatusRunning Status = "running"
	// StatusStopped indicates the provider has been stopped.
	StatusStopped Status = "stopped"
	// StatusFailed indicates the provider failed to start.
	StatusFailed Status = "failed"
)

const providerMetadataCacheName = "provider_metadata"

var (
	// ErrStopPending indicates that a durable stop must be retried first.
	ErrStopPending = errors.New("retry pending provider stop first")
	// ErrPersistence identifies a failed durable provider operation.
	ErrPersistence = errors.New("provider persistence failed")
	// ErrProviderExists indicates that a provider with the given name already exists.
	ErrProviderExists = errors.New("provider already exists")
	// ErrProviderNotFound indicates that the requested provider was not found.
	ErrProviderNotFound = errors.New("provider not found")
	// ErrProviderRunning indicates that the provider is already running.
	ErrProviderRunning = errors.New("provider already running")
	// ErrProviderStarting indicates that the provider is currently starting.
	ErrProviderStarting = errors.New("provider starting")
	// ErrProviderNotRunning indicates that the provider is not currently running.
	ErrProviderNotRunning = errors.New("provider not running")
)

// NewManager creates a new provider manager.
func NewManager(ctx context.Context, reg *Registry, pools *pool.PoolManager, bus eventbus.Bus, table *dispatcher.Table, logger *log.Logger, opts ...Option) *Manager {
	if reg == nil {
		reg = NewRegistry()
	}
	if logger == nil {
		logger = log.New(os.Stdout, "provider-manager ", log.LstdFlags|log.Lmicroseconds)
	}
	if table == nil {
		table = dispatcher.NewTable()
	}
	manager := &Manager{
		changes:          sync.Mutex{},
		mu:               sync.RWMutex{},
		registry:         reg,
		pools:            pools,
		bus:              bus,
		table:            table,
		logger:           logger,
		lifecycleCtx:     ctx,
		workers:          sync.WaitGroup{},
		closing:          false,
		states:           make(map[string]*providerState),
		persistence:      nil,
		unverified:       contextstore.PendingChanges{},
		accountFailure:   nil,
		observations:     nil,
		cacheHitCounter:  nil,
		cacheMissCounter: nil,
	}
	manager.initCacheMetrics()
	observation, err := manager.observeRuntime(otel.Meter("provider.manager"))
	if err != nil {
		logger.Printf("provider metrics unavailable: %v", err)
	} else {
		manager.observations = observation
	}
	for _, opt := range opts {
		if opt != nil {
			opt(manager)
		}
	}
	return manager
}

// Registry exposes the underlying factory registry.
func (m *Manager) Registry() *Registry {
	return m.registry
}

// HasProvider reports whether a provider with the given name has been registered.
func (m *Manager) HasProvider(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return false
	}
	m.mu.RLock()
	_, ok := m.states[trimmed]
	m.mu.RUnlock()
	return ok
}

// Start constructs all providers from the supplied specifications.
func (m *Manager) Start(ctx context.Context, specs []config.ProviderSpec) (map[string]Instance, error) {
	for _, spec := range specs {
		if _, err := m.Create(ctx, spec, true); err != nil {
			return nil, err
		}
	}
	return m.Providers(), nil
}

// Create durably registers a provider and optionally starts it synchronously.
func (m *Manager) Create(ctx context.Context, spec config.ProviderSpec, start bool) (RuntimeDetail, error) {
	return m.configure(ctx, spec, true, start, false)
}

// Update replaces the entire configuration, including credentials from YAML.
func (m *Manager) Update(ctx context.Context, spec config.ProviderSpec, start bool) (RuntimeDetail, error) {
	return m.configure(ctx, spec, false, start, false)
}

// UpdateSettings applies an operator edit. Read APIs redact credentials; an
// omitted key on the same adapter is not a request to discard its value.
func (m *Manager) UpdateSettings(ctx context.Context, spec config.ProviderSpec) (RuntimeDetail, error) {
	return m.configure(ctx, spec, false, false, true)
}

func (m *Manager) configure(ctx context.Context, spec config.ProviderSpec, create, start, redacted bool) (RuntimeDetail, error) {
	var empty RuntimeDetail
	if err := ctx.Err(); err != nil {
		return empty, fmt.Errorf("configure provider: %w", err)
	}
	spec = normalizeProviderSpec(spec)
	if err := ValidateSpec(spec); err != nil {
		return empty, err
	}
	m.changes.Lock()
	err := m.configureLocked(ctx, spec, create, redacted)
	m.changes.Unlock()
	if err != nil {
		return empty, err
	}
	if start {
		return m.StartProvider(ctx, spec.Name)
	}
	detail, ok := m.ProviderMetadataFor(spec.Name)
	if !ok {
		return empty, fmt.Errorf("%w: %s", ErrProviderNotFound, spec.Name)
	}
	return detail, nil
}

// ValidateSpec checks the resource identity, which must fit in one URL segment.
func ValidateSpec(spec config.ProviderSpec) error {
	if spec.Name == "" || spec.Name == "__proto__" || spec.Name == "." || spec.Name == ".." || strings.Contains(spec.Name, "/") {
		return fmt.Errorf("valid provider name required")
	}
	if spec.Adapter == "" {
		return fmt.Errorf("provider %s adapter required", spec.Name)
	}
	return nil
}

// UnverifiedChanges includes startup receipts that can fail after HTTP acceptance.
func (m *Manager) UnverifiedChanges() []string { return m.unverified.Names() }

func (m *Manager) configureLocked(ctx context.Context, spec config.ProviderSpec, create, redacted bool) error {
	if m.unverified.Any() {
		return contextstore.ErrUnverified
	}
	m.mu.RLock()
	state, exists := m.states[spec.Name]
	if create {
		for name := range m.states {
			if strings.EqualFold(name, spec.Name) {
				m.mu.RUnlock()
				return fmt.Errorf("%w: %s", ErrProviderExists, spec.Name)
			}
		}
	}
	m.mu.RUnlock()
	if !exists && !create {
		return fmt.Errorf("%w: %s", ErrProviderNotFound, spec.Name)
	}
	var previous config.ProviderSpec
	status := StatusPending
	if exists {
		if state.pendingStop {
			return ErrStopPending
		}
		if state.status == StatusStarting {
			return fmt.Errorf("%w: %s", ErrProviderStarting, spec.Name)
		}
		status = StatusStopped
		previous = state.spec
	}
	if _, err := m.prepareWallet(&spec, previous, redacted); err != nil {
		return err
	}
	if err := m.save(ctx, spec, status); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !exists {
		state = new(providerState)
		m.states[spec.Name] = state
	} else {
		m.stopProviderLocked(state)
		if state.spec.Adapter != spec.Adapter {
			state.clearCache()
		}
	}
	state.revision = uuid.NewString()
	state.spec = spec
	state.status = status
	state.startupErr = nil
	return nil
}

// Remove checks durable dependencies before discarding the in-memory resource.
// The provider foreign key owns route cleanup.
func (m *Manager) Remove(name string) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	if m.unverified.Any() {
		return contextstore.ErrUnverified
	}
	name = strings.TrimSpace(name)
	m.mu.RLock()
	state, ok := m.states[name]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrProviderNotFound, name)
	}
	if state.pendingStop {
		return ErrStopPending
	}
	if state.status == StatusStarting {
		return fmt.Errorf("%w: %s", ErrProviderStarting, name)
	}
	if m.persistence != nil {
		if err := m.persistence.DeleteProvider(m.lifecycleCtx, name); err != nil {
			m.unverified.Observe(name, err)
			return fmt.Errorf("%w: remove %s: %w", ErrPersistence, name, err)
		}
	}
	m.mu.Lock()
	m.stopProviderLocked(state)
	delete(m.states, name)
	m.mu.Unlock()
	return nil
}

// StartProvider starts a configured provider instance synchronously.
func (m *Manager) StartProvider(ctx context.Context, name string) (RuntimeDetail, error) {
	var empty RuntimeDetail
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return empty, fmt.Errorf("provider name required")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return empty, fmt.Errorf("context error: %w", err)
		}
	}

	spec, cachedRoutes, err := m.prepareProviderStart(trimmed)
	if err != nil {
		return empty, err
	}

	if err := m.startProviderRuntime(trimmed, spec, cachedRoutes, nil); err != nil {
		return empty, err
	}

	detail, ok := m.ProviderMetadataFor(trimmed)
	if !ok {
		return empty, fmt.Errorf("%w: %s", ErrProviderNotFound, trimmed)
	}
	return detail, nil
}

// StartProviderAsync starts a configured provider instance asynchronously.
func (m *Manager) StartProviderAsync(name string, begin contextstore.BeginWrite) (RuntimeDetail, error) {
	var empty RuntimeDetail
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return empty, fmt.Errorf("provider name required")
	}

	spec, cachedRoutes, err := m.prepareProviderStart(trimmed)
	if err != nil {
		return empty, err
	}

	// The acceptance response describes the committed starting transition,
	// independent of how fast the factory finishes on another goroutine.
	detail, ok := m.ProviderMetadataFor(trimmed)
	go m.startProviderAsync(trimmed, spec, cachedRoutes, begin)
	if !ok {
		return empty, fmt.Errorf("%w: %s", ErrProviderNotFound, trimmed)
	}
	return detail, nil
}

func (m *Manager) startProviderAsync(name string, spec config.ProviderSpec, cachedRoutes []dispatcher.Route, begin contextstore.BeginWrite) {
	if err := m.startProviderRuntime(name, spec, cachedRoutes, begin); err != nil && m.logger != nil {
		m.logger.Printf("provider/%s: async start failed: %v", name, err)
	}
}

// StopProvider stops a running provider instance but retains its specification.
func (m *Manager) StopProvider(name string) (RuntimeDetail, error) {
	m.changes.Lock()
	defer m.changes.Unlock()
	var empty RuntimeDetail
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return empty, fmt.Errorf("provider name required")
	}

	m.mu.Lock()
	state, ok := m.states[trimmed]
	if !ok {
		m.mu.Unlock()
		return empty, fmt.Errorf("%w: %s", ErrProviderNotFound, trimmed)
	}
	if !state.running && !state.pendingStop {
		m.mu.Unlock()
		return empty, fmt.Errorf("%w: %s", ErrProviderNotRunning, trimmed)
	}
	m.stopProviderLocked(state)
	state.pendingStop = true
	m.mu.Unlock()
	err := m.save(m.lifecycleCtx, state.spec, StatusStopped)
	if !errors.Is(err, contextstore.ErrUnverified) {
		err = errors.Join(err, m.persistRoutes(trimmed))
	}
	if err != nil {
		return empty, err
	}
	m.mu.Lock()
	state.pendingStop = false
	m.mu.Unlock()
	detail, ok := m.ProviderMetadataFor(trimmed)
	if !ok {
		return empty, fmt.Errorf("%w: %s", ErrProviderNotFound, trimmed)
	}
	return detail, nil
}

func (m *Manager) openProvider(ctx context.Context, name string, spec config.ProviderSpec, cachedRoutes []dispatcher.Route) (Instance, *shared.SubscriptionManager, error) {
	instance, err := m.registry.Create(ctx, m.pools, spec)
	if err != nil {
		return nil, nil, err
	}
	m.logErrors(ctx, fmt.Sprintf("provider/%s", name), instance.Errors())
	if m.bus != nil {
		events := dispatcher.NewRuntime(m.bus, m.table, m.pools)
		events.OnAccountLoss(m.accountFailure)
		errs := events.Start(ctx, instance.Events())
		m.workers.Go(func() {
			for err := range errs {
				m.logger.Printf("dispatcher/%s: %v", name, err)
			}
		})
	}
	subscriptions := shared.NewSubscriptionManager(instance)
	for _, route := range cachedRoutes {
		route.Provider = name
		if err := subscriptions.Activate(ctx, route); err != nil {
			return nil, nil, fmt.Errorf("restore route %s: %w", route.Type, err)
		}
	}
	return instance, subscriptions, nil
}

func (m *Manager) startProviderRuntime(name string, spec config.ProviderSpec, cachedRoutes []dispatcher.Route, begin contextstore.BeginWrite) error {
	defer m.workers.Done()
	ctx, cancel := context.WithCancel(m.lifecycleCtx)
	instance, subscriptions, openErr := m.openProvider(ctx, name, spec, cachedRoutes)
	// The HTTP request has already returned. Both successful and failed
	// starts must reenter the control boundary before publishing a status.
	if begin != nil {
		unlock, err := begin()
		if err != nil {
			cancel()
			return m.startFailed(name, spec, err)
		}
		defer unlock()
	}
	if m.unverified.Any() {
		cancel()
		return m.startFailed(name, spec, contextstore.ErrUnverified)
	}
	if openErr != nil {
		cancel()
		return m.startFailed(name, spec, openErr)
	}
	if err := m.save(ctx, spec, StatusRunning); err != nil {
		cancel()
		return m.startFailed(name, spec, err)
	}
	m.changes.Lock()
	defer m.changes.Unlock()
	m.mu.Lock()
	state := m.states[name]
	state.cancel = cancel
	state.instance = instance
	state.subscriptions = subscriptions
	state.running = true
	state.status = StatusRunning
	state.startupErr = nil
	state.clearCache()
	m.mu.Unlock()
	return nil
}

func (m *Manager) startFailed(name string, spec config.ProviderSpec, cause error) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	// Do not use a second write to settle a lost running receipt.
	var persistErr error
	if !errors.Is(cause, contextstore.ErrUnverified) {
		persistErr = m.save(m.lifecycleCtx, spec, StatusFailed)
	}
	m.mu.Lock()
	state := m.states[name]
	state.status = StatusFailed
	switch {
	case errors.Is(cause, contextstore.ErrUnverified), errors.Is(persistErr, contextstore.ErrUnverified):
		state.startupErr = contextstore.ErrChangeUnverified
	case errors.Is(cause, ErrPersistence):
		state.startupErr = ErrPersistence
	default:
		state.startupErr = cause
	}
	m.mu.Unlock()
	return errors.Join(cause, persistErr)
}

func (m *Manager) prepareProviderStart(name string) (config.ProviderSpec, []dispatcher.Route, error) {
	m.changes.Lock()
	defer m.changes.Unlock()
	if m.unverified.Any() {
		return config.ProviderSpec{}, nil, contextstore.ErrUnverified
	}
	m.mu.RLock()
	state, ok := m.states[name]
	var err error
	switch {
	case !ok:
		err = fmt.Errorf("%w: %s", ErrProviderNotFound, name)
	case state.pendingStop:
		err = ErrStopPending
	case state.running:
		err = fmt.Errorf("%w: %s", ErrProviderRunning, name)
	case state.status == StatusStarting:
		err = fmt.Errorf("%w: %s", ErrProviderStarting, name)
	case m.closing:
		err = fmt.Errorf("provider manager stopping")
	}
	m.mu.RUnlock()
	if err != nil {
		return config.ProviderSpec{}, nil, err
	}
	parent := m.lifecycleCtx
	if err := parent.Err(); err != nil {
		return config.ProviderSpec{}, nil, fmt.Errorf("provider manager stopping: %w", err)
	}
	if err := m.save(parent, state.spec, StatusStarting); err != nil {
		return config.ProviderSpec{}, nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.workers.Add(1)
	state.status = StatusStarting
	state.startupErr = nil
	return state.spec, cloneRoutes(state.cachedRoutes), nil
}

// Wait joins pending starts and account event handoff after lifecycle cancellation.
func (m *Manager) Wait() {
	m.changes.Lock()
	m.mu.Lock()
	m.closing = true
	m.mu.Unlock()
	m.changes.Unlock()
	m.workers.Wait()
	if m.observations != nil {
		if err := m.observations.Unregister(); err != nil {
			m.logger.Printf("stop provider metrics: %v", err)
		}
	}
}

func (m *Manager) stopProviderLocked(state *providerState) {
	if state == nil || !state.running {
		return
	}
	if state.instance != nil {
		state.cachedCatalog = state.instance.Catalog()
	}
	if state.subscriptions != nil {
		state.cachedRoutes = cloneRoutes(state.subscriptions.Snapshot())
	}
	if state.cancel != nil {
		state.cancel()
	}
	state.cancel = nil
	state.instance = nil
	state.subscriptions = nil
	state.running = false
	state.status = StatusStopped
	state.startupErr = nil
}

func (m *Manager) logErrors(ctx context.Context, stage string, errs <-chan error) {
	if errs == nil || m.logger == nil {
		return
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case err, ok := <-errs:
				if !ok {
					return
				}
				if err != nil {
					m.logger.Printf("%s: %v", stage, err)
				}
			}
		}
	}()
}

func cloneRoutes(routes []dispatcher.Route) []dispatcher.Route {
	if len(routes) == 0 {
		return nil
	}
	out := make([]dispatcher.Route, len(routes))
	for i, route := range routes {
		out[i] = cloneRoute(route)
	}
	return out
}

func cloneRoute(route dispatcher.Route) dispatcher.Route {
	cloned := route
	if len(route.WSTopics) > 0 {
		cloned.WSTopics = append([]string(nil), route.WSTopics...)
	}
	if len(route.RestFns) > 0 {
		cloned.RestFns = append([]dispatcher.RestFn(nil), route.RestFns...)
	}
	if len(route.Filters) > 0 {
		filters := make([]dispatcher.FilterRule, len(route.Filters))
		copy(filters, route.Filters)
		cloned.Filters = filters
	}
	return cloned
}

func normalizeProviderSpec(spec config.ProviderSpec) config.ProviderSpec {
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Adapter = strings.ToLower(strings.TrimSpace(spec.Adapter))
	spec.Config = cloneConfigMap(spec.Config)
	if spec.Config == nil {
		spec.Config = make(map[string]any)
	}
	// Route and account identity follow the outer spec, including when
	// restoring a snapshot. Nested settings cannot choose another alias.
	spec.Config["provider_name"] = spec.Name
	spec.Config["identifier"] = spec.Adapter
	return spec
}

func cloneConfigMap(cfg map[string]any) map[string]any { return schema.CloneMap(cfg) }

func snapshotFor(spec config.ProviderSpec, status Status) providerstore.Snapshot {
	return providerstore.Snapshot{Name: spec.Name, DisplayName: spec.Name, Adapter: spec.Adapter, Config: cloneConfigMap(spec.Config), Status: string(status), Metadata: nil}
}

func (m *Manager) save(ctx context.Context, spec config.ProviderSpec, status Status) error {
	if m.unverified.Contains(spec.Name) {
		return contextstore.ErrUnverified
	}
	if m.persistence == nil {
		return nil
	}
	snapshot := snapshotFor(spec, status)
	if err := m.persistence.SaveProvider(ctx, snapshot); err != nil {
		m.unverified.Observe(spec.Name, err)
		return fmt.Errorf("%w: save %s: %w", ErrPersistence, spec.Name, err)
	}
	m.warnRawSecretProviderConfigPersisted(snapshot)
	return nil
}

func (m *Manager) warnRawSecretProviderConfigPersisted(snapshot providerstore.Snapshot) {
	if m.logger == nil || !schema.ContainsSecrets(snapshot.Config) {
		return
	}
	m.logger.Printf("event=provider_config_raw_secret_persisted level=warn provider=%q adapter=%q", snapshot.Name, snapshot.Adapter)
}

// Restore primes the manager with a snapshot loaded from persistence without starting the provider.
func (m *Manager) Restore(snapshot providerstore.Snapshot) error {
	spec := normalizeProviderSpec(config.ProviderSpec{Name: snapshot.Name, Adapter: snapshot.Adapter, Config: snapshot.Config})
	if err := ValidateSpec(spec); err != nil {
		return err
	}
	m.changes.Lock()
	defer m.changes.Unlock()
	wallet := m.registry.wallet(spec.Adapter)
	if err := wallet.normalize(spec.Config); err != nil {
		return err
	}
	if _, err := wallet.credentials(spec); err != nil {
		return err
	}
	state := new(providerState)
	state.revision = uuid.NewString()
	state.spec = spec
	state.status = normalizeRestoredStatus(statusFromString(snapshot.Status))

	m.mu.Lock()
	defer m.mu.Unlock()
	for name := range m.states {
		if strings.EqualFold(name, spec.Name) {
			return fmt.Errorf("%w: %s", ErrProviderExists, spec.Name)
		}
	}
	m.states[spec.Name] = state
	return nil
}

// ReconcileRestoredRoutes replaces the previous process's route projection.
// Only subscriptions from successfully resumed instances may be replayed.
func (m *Manager) ReconcileRestoredRoutes() error {
	m.changes.Lock()
	defer m.changes.Unlock()
	for _, spec := range m.SanitizedProviderSpecs() {
		if err := m.persistRoutes(spec.Name); err != nil {
			return err
		}
	}
	return nil
}

func normalizeRestoredStatus(status Status) Status {
	switch status {
	case StatusPending:
		return StatusPending
	case StatusRunning:
		return StatusStopped
	case StatusStarting:
		return StatusStopped
	case StatusStopped:
		return StatusStopped
	case StatusFailed:
		return StatusFailed
	}
	return StatusPending
}

func (m *Manager) persistRoutes(name string) error {
	if m.unverified.Contains(name) {
		return contextstore.ErrUnverified
	}
	if m.persistence == nil {
		return nil
	}
	routes, ok := m.routeSnapshots(name)
	if !ok {
		return fmt.Errorf("%w: %s", ErrProviderNotFound, name)
	}
	if err := m.persistence.SaveRoutes(m.lifecycleCtx, name, routes); err != nil {
		m.unverified.Observe(name, err)
		return fmt.Errorf("%w: routes %s: %w", ErrPersistence, name, err)
	}
	return nil
}

func (m *Manager) routeSnapshots(name string) ([]providerstore.RouteSnapshot, bool) {
	m.mu.RLock()
	state, ok := m.states[name]
	var routes []dispatcher.Route
	if ok {
		if state.subscriptions != nil {
			routes = state.subscriptions.Snapshot()
		} else {
			routes = cloneRoutes(state.cachedRoutes)
		}
	}
	m.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return routeSnapshotsFromRoutes(routes), true
}

func routeSnapshotsFromRoutes(routes []dispatcher.Route) []providerstore.RouteSnapshot {
	if len(routes) == 0 {
		return nil
	}
	out := make([]providerstore.RouteSnapshot, 0, len(routes))
	for _, route := range routes {
		snapshot := providerstore.RouteSnapshot{
			Type:     route.Type,
			WSTopics: append([]string(nil), route.WSTopics...),
			RestFns:  make([]providerstore.RouteRestFn, len(route.RestFns)),
			Filters:  make([]providerstore.RouteFilter, len(route.Filters)),
		}
		for i, fn := range route.RestFns {
			snapshot.RestFns[i] = providerstore.RouteRestFn{
				Name:     fn.Name,
				Endpoint: fn.Endpoint,
				Interval: fn.Interval,
				Parser:   fn.Parser,
			}
		}
		for i, filter := range route.Filters {
			snapshot.Filters[i] = providerstore.RouteFilter{
				Field: filter.Field,
				Op:    filter.Op,
				Value: filter.Value,
			}
		}
		out = append(out, snapshot)
	}
	return out
}

// Providers returns a copy of the provider map.
func (m *Manager) Providers() map[string]Instance {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]Instance, len(m.states))
	for name, state := range m.states {
		if state.running && state.instance != nil {
			out[name] = state.instance
		}
	}
	return out
}

// Provider resolves a provider instance by name.
func (m *Manager) Provider(name string) (Instance, bool) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil, false
	}
	m.mu.RLock()
	state, ok := m.states[trimmed]
	var inst Instance
	var running bool
	if ok {
		inst = state.instance
		running = state.running && inst != nil
	}
	m.mu.RUnlock()
	if !ok || !running {
		return nil, false
	}
	return inst, true
}

// ReviewedSpot resolves only the credential generation an operator saw.
// Never hold the provider lock through the signed venue status lookup.
func (m *Manager) ReviewedSpot(name, revision string) (spot.Venue, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	state, ok := m.states[name]
	if !ok {
		return nil, ErrProviderNotFound
	}
	if state.revision != revision {
		return nil, fmt.Errorf("provider configuration changed")
	}
	venue, ok := state.instance.(spot.Venue)
	if !state.running || !ok {
		return nil, ErrProviderNotRunning
	}
	return venue, nil
}

// ProviderMetadataSnapshot returns all configured providers. Stopped
// providers have no live instruments, even if a cached catalog is available.
func (m *Manager) ProviderMetadataSnapshot() []RuntimeMetadata {
	m.mu.RLock()
	out := make([]RuntimeMetadata, 0, len(m.states))
	for _, state := range m.states {
		metadata, _ := m.describeLocked(state)
		if !metadata.Running {
			metadata.InstrumentCount = 0
		}
		out = append(out, metadata)
	}
	m.mu.RUnlock()
	SortRuntimeMetadata(out)
	return out
}

// ProviderMetadataFor returns detailed metadata for a provider instance.
func (m *Manager) ProviderMetadataFor(name string) (RuntimeDetail, bool) {
	name = strings.TrimSpace(name)
	m.mu.RLock()
	state, ok := m.states[name]
	if !ok {
		m.mu.RUnlock()
		m.recordCacheMiss(name, providerMetadataCacheName)
		var empty RuntimeDetail
		return empty, false
	}
	meta, catalog := m.describeLocked(state)
	m.mu.RUnlock()
	adapter, _ := m.registry.AdapterMetadata(meta.Identifier)
	m.recordCacheHit(name, providerMetadataCacheName)
	return RuntimeDetail{RuntimeMetadata: meta, Instruments: catalog.List(), AdapterMetadata: adapter}, true
}

func executionReady(inst Instance) bool {
	live, ok := inst.(spot.Venue)
	return ok && live.ExecutionSession() != 0
}

// Both the version and the count must refer to the very same catalog
// as the detail rows. Materialize those rows only after releasing mu.
func (m *Manager) describeLocked(state *providerState) (RuntimeMetadata, InstrumentCatalog) {
	catalog := state.cachedCatalog
	running := state.running && state.instance != nil
	if running {
		catalog = state.instance.Catalog()
	}
	spec := state.spec
	msg := ""
	if state.startupErr != nil {
		msg = state.startupErr.Error()
	}
	keys, _ := m.registry.wallet(spec.Adapter).credentials(spec)
	return RuntimeMetadata{
		Revision: state.revision, PendingStop: state.pendingStop, ExecutionReady: running && executionReady(state.instance),
		CredentialsConfigured: len(keys) > 0,
		Name:                  spec.Name, Adapter: spec.Adapter, Identifier: spec.Adapter,
		Settings: extractProviderSettings(spec.Config), InstrumentCount: len(catalog.rows), InstrumentRevision: catalog.revision,
		Running: running, Status: state.status, StartupError: msg, DependentInstances: nil, DependentInstanceCount: 0,
	}, catalog
}

func extractProviderSettings(cfg map[string]any) map[string]any {
	settings := schema.RedactConfig(cfg)
	delete(settings, "identifier")
	delete(settings, "provider_name")
	nested, _ := settings["config"].(map[string]any)
	delete(settings, "config")
	for key, value := range nested {
		settings[key] = value
	}
	return settings
}

func (m *Manager) initCacheMetrics() {
	meter := otel.Meter("provider.manager.cache")
	if counter, err := meter.Int64Counter("meltica_provider_cache_hits",
		metric.WithDescription("Provider cache hits by cache name"),
		metric.WithUnit("{request}")); err == nil {
		m.cacheHitCounter = counter
	}
	if counter, err := meter.Int64Counter("meltica_provider_cache_misses",
		metric.WithDescription("Provider cache misses by cache name"),
		metric.WithUnit("{request}")); err == nil {
		m.cacheMissCounter = counter
	}
}

func (m *Manager) recordCacheHit(provider, cache string) {
	m.recordCacheMetric(m.cacheHitCounter, provider, cache)
}

func (m *Manager) recordCacheMiss(provider, cache string) {
	m.recordCacheMetric(m.cacheMissCounter, provider, cache)
}

func (m *Manager) recordCacheMetric(counter metric.Int64Counter, provider, cache string) {
	if counter == nil {
		return
	}
	attrs := []attribute.KeyValue{
		attribute.String("environment", telemetry.Environment()),
		attribute.String("cache", cache),
	}
	trimmed := strings.TrimSpace(provider)
	if trimmed != "" {
		attrs = append(attrs, attribute.String("provider", trimmed))
	}
	counter.Add(context.Background(), 1, metric.WithAttributes(attrs...))
}

// SanitizedProviderSpecs returns provider specifications with sensitive fields removed.
func (m *Manager) SanitizedProviderSpecs() []config.ProviderSpec {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.states) == 0 {
		return nil
	}
	specs := make([]config.ProviderSpec, 0, len(m.states))
	for _, state := range m.states {
		specs = append(specs, SanitizeProviderSpec(state.spec))
	}
	sort.Slice(specs, func(i, j int) bool {
		return specs[i].Name < specs[j].Name
	})
	return specs
}

// ApplyRoute restores only in-memory subscriptions when an earlier
// unverified database write makes persistent compensation unsafe.
func (m *Manager) ApplyRoute(ctx context.Context, change dispatcher.RouteChange) error {
	route, activate := change.Route, change.Active
	m.changes.Lock()
	defer m.changes.Unlock()
	name := strings.TrimSpace(route.Provider)
	if change.RuntimeOnly {
		m.unverified.Observe(name, contextstore.ErrUnverified)
	} else if m.unverified.Contains(name) {
		return contextstore.ErrUnverified
	}
	m.mu.RLock()
	state, ok := m.states[name]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrProviderNotFound, name)
	}
	sub := state.subscriptions
	if sub == nil {
		return fmt.Errorf("%w: %s", ErrProviderNotRunning, name)
	}
	var previous *dispatcher.Route
	for _, existing := range sub.Snapshot() {
		if existing.Type == route.Type {
			previous = &existing
			break
		}
	}
	apply := sub.Activate
	if !activate {
		apply = sub.Deactivate
	}
	if err := apply(ctx, route); err != nil {
		return fmt.Errorf("change subscription: %w", err)
	}
	if change.RuntimeOnly {
		return nil
	}
	if err := m.persistRoutes(name); err != nil {
		// Avoid replaying an uncommitted subscription on the next start.
		if previous != nil {
			return errors.Join(err, sub.Activate(context.WithoutCancel(ctx), *previous))
		}
		return errors.Join(err, sub.Deactivate(context.WithoutCancel(ctx), route))
	}
	return nil
}
