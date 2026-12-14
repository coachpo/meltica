// Package runtime manages lambda lifecycle orchestration and strategy execution.
package runtime

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/lambda/core"
	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/google/uuid"
)

// Create durably registers a stopped instance. It never submits orders.
func (m *Manager) Create(input config.LambdaSpec) (InstanceSnapshot, error) {
	m.changes.Lock()
	defer m.changes.Unlock()
	var empty InstanceSnapshot
	if m.unverified.Any() {
		return empty, contextstore.ErrUnverified
	}
	spec, err := m.resolveSpec(input, false)
	if err != nil {
		return empty, err
	}
	if m.hasInstance(spec.ID) {
		return empty, ErrInstanceExists
	}
	spec.OriginID = uuid.NewString()
	if err := m.save(spec, false, true, false); err != nil {
		return empty, err
	}
	m.publishSpec(spec, true, false)
	created, _ := m.Instance(spec.ID)
	return created, nil
}

func (m *Manager) isRunning(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, running := m.instances[id]
	return running
}

// Start activates the selected revision, not the current value of its tag.
func (m *Manager) Start(ctx context.Context, id string) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	if m.unverified.Any() {
		return contextstore.ErrUnverified
	}
	spec, err := m.specForID(id)
	if err != nil {
		return err
	}
	if m.isRunning(spec.ID) {
		return ErrInstanceAlreadyRunning
	}
	if m.pendingStops[spec.ID] {
		if err := m.stop(spec); err != nil {
			return err
		}
	}
	return m.start(ctx, spec, true)
}

func (m *Manager) start(ctx context.Context, spec config.LambdaSpec, persist bool) error {
	inst, err := m.prepare(ctx, spec)
	if err != nil {
		return err
	}
	return m.activate(ctx, spec, inst, persist)
}

func (m *Manager) quoteSource(name string) core.QuoteSource {
	instance, ok := m.providers.Provider(name)
	if !ok {
		return nil
	}
	source, _ := instance.(core.QuoteSource)
	return source
}

func (m *Manager) prepare(ctx context.Context, spec config.LambdaSpec) (*lambdaInstance, error) {
	if m.RestoreUncertain() || m.unverified.Any() {
		return nil, contextstore.ErrUnverified
	}
	for _, name := range spec.Providers {
		if _, ok := m.providers.Provider(name); !ok {
			return nil, fmt.Errorf("provider %q unavailable", name)
		}
	}
	module, err := m.jsLoader.Get(spec.Strategy.Identifier + "@" + spec.Strategy.Hash)
	if err != nil {
		return nil, fmt.Errorf("strategy %s: revision %s unavailable: %w", spec.ID, spec.Strategy.Hash, err)
	}
	if module.Contract != int32(spec.Strategy.Contract) {
		return nil, fmt.Errorf("strategy %s: %w", spec.ID, js.ErrContractChanged)
	}
	runCtx, cancel := context.WithCancel(m.lifecycleCtx)
	// Initialization belongs to the request. After success, the VM must
	// outlive the HTTP response but still stop with the gateway.
	initCtx, endInit := context.WithTimeout(ctx, js.InitializationTimeout)
	defer endInit()
	stop := context.AfterFunc(initCtx, cancel)
	strategy, err := js.NewStrategy(runCtx, module, spec.Strategy.Config, m.logger)
	if !stop() || initCtx.Err() != nil {
		cancel()
	}
	if err != nil {
		cancel()
		return nil, fmt.Errorf("initialize strategy %s: %w", spec.ID, err)
	}
	if err := runCtx.Err(); err != nil {
		cancel()
		strategy.Close()
		return nil, fmt.Errorf("start %s: %w", spec.ID, err)
	}
	if len(spec.Providers) > 1 && !strategy.WantsCrossProviderEvents() {
		cancel()
		strategy.Close()
		return nil, fmt.Errorf("strategy %s does not support cross-provider feeds", spec.Strategy.Identifier)
	}
	dryRun := spec.Strategy.Config["dry_run"].(bool)
	base := core.NewBaseLambda(spec.ID, core.Config{
		QuoteSource: m.quoteSource,
		OriginID:    spec.OriginID,
		Providers:   spec.Providers, ProviderSymbols: spec.ProviderSymbolMap(), DryRun: dryRun,
	}, m.bus, m.spot, m.pools, strategy, m.riskManager, m.orderStore)
	strategy.Attach(base)
	return &lambdaInstance{ctx: runCtx, cancel: cancel, base: base, strat: strategy, revKey: "", done: make(chan struct{})}, nil
}

func (inst *lambdaInstance) close() {
	inst.cancel()
	inst.strat.Close()
}

func (m *Manager) activate(ctx context.Context, spec config.LambdaSpec, inst *lambdaInstance, persist bool) error {
	routes := buildRouteDeclarations(inst.strat, spec)
	registered := m.registrar != nil && len(routes) > 0
	abort := func(cause error) error {
		inst.close()
		// The attempted pin may already own the persisted running intent.
		// Unregistering routes is itself a write, not just VM cleanup.
		if errors.Is(cause, contextstore.ErrUnverified) {
			m.unverified.Observe(spec.ID, cause)
			m.setPendingStop(spec.ID, true)
			return cause
		}
		if registered {
			if err := m.registrar.UnregisterLambda(m.lifecycleCtx, spec.ID); err != nil {
				m.unverified.Observe(spec.ID, err)
				m.setPendingStop(spec.ID, true)
				cause = errors.Join(cause, err)
			}
		}
		return cause
	}
	var registrationErr error
	if registered {
		registrationErr = m.registrar.RegisterLambdaBatch(ctx, []dispatcher.LambdaBatchRegistration{{ID: spec.ID, Routes: routes}})
	}
	if !persist {
		// Restoring a previous pin does not run the usual pre-activation save.
		// Never run the VM or compensate through storage after a lost lease.
		if err := m.verifyRestoreWriter(); err != nil {
			inst.close()
			return errors.Join(err, registrationErr)
		}
	}
	if registrationErr != nil {
		return abort(fmt.Errorf("strategy %s: register routes: %w", spec.ID, registrationErr))
	}
	if persist {
		if err := m.saveState(spec, true); err != nil {
			return abort(err)
		}
	}
	if err := m.run(spec, inst); err != nil {
		if persist {
			previous, _ := m.specForID(spec.ID)
			if saveErr := m.saveState(previous, false); saveErr != nil {
				m.setPendingStop(spec.ID, true)
				err = errors.Join(err, saveErr)
			}
		}
		return abort(err)
	}
	return nil
}

func (m *Manager) run(spec config.LambdaSpec, inst *lambdaInstance) error {
	errs, err := inst.base.Start(inst.ctx)
	if err != nil {
		return fmt.Errorf("start strategy %s: %w", spec.ID, err)
	}
	m.mu.Lock()
	m.publishSpecLocked(spec)
	inst.revKey = m.markInstanceRunningLocked(spec, spec.ID)
	m.instances[spec.ID] = inst
	m.mu.Unlock()
	go m.observe(spec.ID, inst, errs)
	return nil
}

func (m *Manager) observe(id string, inst *lambdaInstance, errs <-chan error) {
	defer close(inst.done)
	for err := range errs {
		if err != nil {
			m.logger.Printf("strategy %s: %v", id, err)
		}
	}
	inst.close()
	m.mu.Lock()
	if m.instances[id] == inst {
		delete(m.instances, id)
		m.markInstanceStoppedLocked(inst.revKey, id)
	}
	m.mu.Unlock()
}

func (m *Manager) specForID(id string) (config.LambdaSpec, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	spec, ok := m.specs[strings.TrimSpace(id)]
	if !ok {
		return config.LambdaSpec{}, ErrInstanceNotFound
	}
	return cloneSpec(spec), nil
}

// Stop cancels execution even if persistence fails. A failed durable stop is
// reported so the operator does not assume the restart intent has changed.
func (m *Manager) Stop(id string) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	spec, err := m.specForID(id)
	if err != nil {
		return err
	}
	if !m.isRunning(spec.ID) && !m.pendingStops[spec.ID] {
		return ErrInstanceNotRunning
	}
	return m.stop(spec)
}

func (m *Manager) stop(spec config.LambdaSpec) error {
	if !m.isRunning(spec.ID) && !m.pendingStops[spec.ID] {
		return nil
	}
	err := m.detach(spec.ID)
	if !errors.Is(err, contextstore.ErrUnverified) {
		err = errors.Join(err, m.saveState(spec, false))
	}
	m.setPendingStop(spec.ID, err != nil)
	return err
}

// Lifecycle writes already hold changes. Snapshots only hold mu and must
// see the retry state without waiting for venue or storage I/O.
func (m *Manager) setPendingStop(id string, pending bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if pending {
		m.pendingStops[id] = true
	} else {
		delete(m.pendingStops, id)
	}
}

func (m *Manager) drainCallbacks(id string) {
	m.mu.RLock()
	instance := m.instances[id]
	m.mu.RUnlock()
	if instance != nil {
		instance.cancel()
		<-instance.done
	}
}

func (m *Manager) detach(id string) error {
	m.drainCallbacks(id)
	if m.unverified.Contains(id) {
		return contextstore.ErrUnverified
	}
	if m.registrar != nil {
		if err := m.registrar.UnregisterLambda(m.lifecycleCtx, id); err != nil {
			m.unverified.Observe(id, err)
			return fmt.Errorf("unregister %s: %w", id, err)
		}
	}
	return nil
}

// Remove deletes an instance only after its running callbacks have exited.
func (m *Manager) Remove(id string) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	if m.RestoreUncertain() || m.unverified.Any() {
		return contextstore.ErrUnverified
	}
	spec, err := m.specForID(id)
	if err != nil {
		return err
	}
	if err := m.stop(spec); err != nil {
		return err
	}
	if m.strategyStore != nil {
		if err := m.strategyStore.Delete(m.lifecycleCtx, spec.ID); err != nil {
			m.unverified.Observe(spec.ID, err)
			return fmt.Errorf("%w: delete %s: %w", ErrPersistence, spec.ID, err)
		}
	}
	m.mu.Lock()
	delete(m.specs, spec.ID)
	delete(m.pendingStops, spec.ID)
	delete(m.baseline, config.ResourceKey(spec.ID))
	delete(m.dynamicInstances, config.ResourceKey(spec.ID))
	m.mu.Unlock()
	return nil
}

// Update never starts a new execution owner. Only an in-place settings
// edit can restart the running VM; changing strategy, digest or scope
// requires a separate Start. An explicit catalog refresh uses replace directly.
func (m *Manager) Update(ctx context.Context, input config.LambdaSpec) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	if m.unverified.Any() {
		return contextstore.ErrUnverified
	}
	current, err := m.specForID(input.ID)
	if err != nil {
		return err
	}
	input = cloneSpec(input)
	if err := input.Normalize(); err != nil {
		return fmt.Errorf("update scope: %w", err)
	}
	id, err := js.ParseSelector(input.Strategy.Identifier)
	if err != nil {
		return fmt.Errorf("invalid selector: %w", err)
	}
	same := id.Name == current.Strategy.Identifier && (input.Strategy.Selector == current.Strategy.Selector ||
		input.Strategy.Selector == "" && input.Strategy.Hash == "" && input.Strategy.Tag == "" && id.Tag == "" && id.Hash == "")
	if same && input.Strategy.Hash == "" {
		input.Strategy.Selector = current.Strategy.Selector
		input.Strategy.Hash = current.Strategy.Hash
	}
	retain := same && input.Strategy.Hash == current.Strategy.Hash
	if retain && input.Strategy.Contract == 0 {
		input.Strategy.Contract = current.Strategy.Contract
	}
	next, err := m.resolveSpec(input, retain)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("update canceled: %w", err)
	}
	if !sameDefinition(current, next) {
		// Persist the stop before the new definition. If saving the edit
		// fails, a restart cannot silently bring the new strategy online.
		if err := m.stop(current); err != nil {
			return err
		}
	}
	return m.replace(ctx, current, next)
}

func sameDefinition(previous, next config.LambdaSpec) bool {
	return previous.ID == next.ID && previous.Strategy.Identifier == next.Strategy.Identifier && previous.Strategy.Hash == next.Strategy.Hash && previous.Strategy.Contract == next.Strategy.Contract && equalProviderSymbols(previous.ProviderSymbols, next.ProviderSymbols)
}

// A name is a UI handle, not execution ownership. Only a config-only
// edit of the same effective revision and scope keeps the original ID.
func originFor(previous config.LambdaSpec, next *config.LambdaSpec) string {
	if previous.OriginID != "" && sameDefinition(previous, *next) {
		// Providers consume a set. A reorder is not a new order owner;
		// keep the established ordering for reproducible callbacks and storage.
		next.ProviderSymbols = cloneProviderSymbols(previous.ProviderSymbols)
		return previous.OriginID
	}
	return uuid.NewString()
}

// replace checks the replacement VM before interrupting a running strategy.
func (m *Manager) replace(ctx context.Context, previous, next config.LambdaSpec) error {
	if m.unverified.Any() {
		return contextstore.ErrUnverified
	}
	next.OriginID = originFor(previous, &next)
	if m.pendingStops[previous.ID] {
		if err := m.stop(previous); err != nil {
			return err
		}
	}
	if !m.isRunning(previous.ID) {
		if err := m.saveState(next, false); err != nil {
			return err
		}
		m.publishSpec(next, m.IsDynamic(previous.ID), m.IsBaseline(previous.ID))
		return nil
	}
	prepared, err := m.prepare(ctx, next)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		prepared.close()
		return fmt.Errorf("replace canceled: %w", err)
	}
	if err := m.stop(previous); err != nil {
		prepared.close()
		return err
	}
	if err := m.activate(ctx, next, prepared, true); err != nil {
		if errors.Is(err, contextstore.ErrUnverified) {
			return err
		}
		if m.pendingStops[previous.ID] {
			if cleanupErr := m.stop(previous); cleanupErr != nil {
				return errors.Join(err, cleanupErr)
			}
		}
		if restartErr := m.start(m.lifecycleCtx, previous, true); restartErr != nil {
			return fmt.Errorf("replace %s: %w; restart previous revision: %w", next.ID, err, restartErr)
		}
		return fmt.Errorf("replace %s (previous revision restarted): %w", next.ID, err)
	}
	return nil
}

// InstanceSummary provides a flattened overview of a lambda instance.
type InstanceSummary struct {
	OriginID           string                `json:"originId"`
	OpenOrders         int                   `json:"openOrders"`
	PendingStop        bool                  `json:"pendingStop"`
	ID                 string                `json:"id"`
	StrategyIdentifier string                `json:"strategyIdentifier"`
	DryRun             bool                  `json:"dryRun"`
	StrategyTag        string                `json:"strategyTag,omitempty"`
	StrategyHash       string                `json:"strategyHash,omitempty"`
	StrategySelector   string                `json:"strategySelector,omitempty"`
	Providers          []string              `json:"providers"`
	AggregatedSymbols  []string              `json:"aggregatedSymbols"`
	Running            bool                  `json:"running"`
	Usage              *RevisionUsageSummary `json:"usage,omitempty"`
}

// InstanceSnapshot captures the detailed state of a lambda instance.
type InstanceSnapshot struct {
	OriginID          string                            `json:"originId"`
	OpenOrders        int                               `json:"openOrders"`
	PendingStop       bool                              `json:"pendingStop"`
	ID                string                            `json:"id"`
	Strategy          config.LambdaStrategySpec         `json:"strategy"`
	Providers         []string                          `json:"providers"`
	ProviderSymbols   map[string]config.ProviderSymbols `json:"scope"`
	AggregatedSymbols []string                          `json:"aggregatedSymbols"`
	Running           bool                              `json:"running"`
	Usage             *RevisionUsageSummary             `json:"usage,omitempty"`
}

// Instances returns summaries of all lambda instances.
func (m *Manager) Instances() []InstanceSummary {
	m.mu.RLock()
	defer m.mu.RUnlock()
	counts := m.riskManager.Reservations()
	out := make([]InstanceSummary, 0, len(m.specs))
	for id, spec := range m.specs {
		_, running := m.instances[id]
		usage := m.revisionUsageSummaryLocked(spec)
		out = append(out, summaryOf(spec, running, m.pendingStops[id], counts[spec.OriginID], usage))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Instance returns a snapshot of a specific lambda instance by ID.
func (m *Manager) Instance(id string) (InstanceSnapshot, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	spec, ok := m.specs[strings.TrimSpace(id)]
	if !ok {
		var empty InstanceSnapshot
		return empty, false
	}
	_, running := m.instances[spec.ID]
	return snapshotOf(spec, running, m.pendingStops[spec.ID], m.riskManager.Reservations()[spec.OriginID], m.revisionUsageSummaryLocked(spec)), true
}

func summaryOf(spec config.LambdaSpec, running, pending bool, open int, usage *RevisionUsageSummary) InstanceSummary {
	providers := append([]string(nil), spec.Providers...)
	aggregated := spec.AllSymbols()
	return InstanceSummary{
		OriginID:           spec.OriginID,
		OpenOrders:         open,
		PendingStop:        pending,
		ID:                 spec.ID,
		StrategyIdentifier: spec.Strategy.Identifier,
		DryRun:             spec.Strategy.Config["dry_run"] != false,
		StrategyTag:        spec.Strategy.Tag,
		StrategyHash:       spec.Strategy.Hash,
		StrategySelector:   spec.Strategy.Selector,
		Providers:          providers,
		AggregatedSymbols:  aggregated,
		Running:            running,
		Usage:              cloneRevisionUsage(usage),
	}
}

func snapshotOf(spec config.LambdaSpec, running, pending bool, open int, usage *RevisionUsageSummary) InstanceSnapshot {
	strategyConfig := copyMap(spec.Strategy.Config)
	providers := append([]string(nil), spec.Providers...)
	assignments := cloneProviderSymbols(spec.ProviderSymbols)
	aggregated := spec.AllSymbols()
	return InstanceSnapshot{
		OriginID:    spec.OriginID,
		OpenOrders:  open,
		PendingStop: pending,
		ID:          spec.ID,
		Strategy: config.LambdaStrategySpec{
			Identifier: spec.Strategy.Identifier,
			Config:     strategyConfig,
			Selector:   spec.Strategy.Selector,
			Tag:        spec.Strategy.Tag,
			Hash:       spec.Strategy.Hash,
			Contract:   spec.Strategy.Contract,
		},
		Providers:         providers,
		ProviderSymbols:   assignments,
		AggregatedSymbols: aggregated,
		Running:           running,
		Usage:             cloneRevisionUsage(usage),
	}
}

func cloneSpec(spec config.LambdaSpec) config.LambdaSpec {
	clone := spec
	clone.Strategy.Config = copyMap(spec.Strategy.Config)
	clone.Strategy.Selector = spec.Strategy.Selector
	clone.Strategy.Tag = spec.Strategy.Tag
	clone.Strategy.Hash = spec.Strategy.Hash
	clone.Providers = append([]string(nil), spec.Providers...)
	clone.ProviderSymbols = cloneProviderSymbols(spec.ProviderSymbols)
	return clone
}

func cloneProviderSymbols(src map[string]config.ProviderSymbols) map[string]config.ProviderSymbols {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]config.ProviderSymbols, len(src))
	for name, assignment := range src {
		cloned := config.ProviderSymbols{
			Symbols: append([]string(nil), assignment.Symbols...),
		}
		dst[name] = cloned
	}
	return dst
}

func copyMap(src map[string]any) map[string]any {
	if src == nil {
		return map[string]any{}
	}
	return schema.CloneMap(src)
}

func cloneSymbolMap(src map[string]config.ProviderSymbols) map[string][]string {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string][]string, len(src))
	for provider, assignment := range src {
		out[provider] = append([]string(nil), assignment.Symbols...)
	}
	return out
}

func buildProviderSymbols(symbols map[string][]string) map[string]config.ProviderSymbols {
	if len(symbols) == 0 {
		return make(map[string]config.ProviderSymbols)
	}
	out := make(map[string]config.ProviderSymbols, len(symbols))
	for provider, vals := range symbols {
		out[provider] = config.ProviderSymbols{Symbols: append([]string(nil), vals...)}
	}
	return out
}

func equalProviderSymbols(a, b map[string]config.ProviderSymbols) bool {
	if len(a) != len(b) {
		return false
	}
	for name, assignmentA := range a {
		assignmentB, ok := b[name]
		if !ok {
			return false
		}
		if len(assignmentA.Symbols) != len(assignmentB.Symbols) {
			return false
		}
		selected := make(map[string]bool, len(assignmentA.Symbols))
		for _, symbol := range assignmentA.Symbols {
			selected[symbol] = true
		}
		for _, symbol := range assignmentB.Symbols {
			if !selected[symbol] {
				return false
			}
		}
	}
	return true
}

func buildRouteDeclarations(strategy core.TradingStrategy, spec config.LambdaSpec) []dispatcher.RouteDeclaration {
	events := strategy.SubscribedEvents()
	routes := make([]dispatcher.RouteDeclaration, 0, len(events)*len(spec.Providers))
	for _, name := range spec.Providers {
		symbols := spec.ProviderSymbols[name].Symbols
		for _, event := range events {
			for _, typ := range schema.RoutesForEvent(event) {
				var filters map[string]any
				switch typ {
				case schema.RouteTypeOrderbookSnapshot, schema.RouteTypeTrade, schema.RouteTypeTicker, schema.RouteTypeExecutionReport, schema.RouteTypeKlineSummary, schema.RouteTypeInstrumentUpdate, schema.RouteTypeRiskControl:
					filters = map[string]any{"instrument": symbols}
				case schema.RouteTypeAccountBalance:
					assets := schema.ScopeCurrencies(symbols)
					if len(assets) == 0 {
						continue
					}
					filters = map[string]any{"currency": assets}
				case schema.RouteTypeExtension:
					filters = nil
				}
				routes = append(routes, dispatcher.RouteDeclaration{Provider: name, Type: typ, Filters: filters})
			}
		}
	}
	return routes
}
