// Package runtime manages lambda lifecycle orchestration and strategy execution.
package runtime

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/app/lambda/strategies"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/telemetry"
)

// RefreshTargets narrows refresh operations to specific strategies or revision hashes.
type RefreshTargets struct {
	Verify           func() error
	RegistryRevision string
	Strategies       []string
	Hashes           []string
}

// RefreshResult captures the outcome of a targeted refresh operation.
type RefreshResult struct {
	Selector     string   `json:"selector"`
	Strategy     string   `json:"strategy,omitempty"`
	Hash         string   `json:"hash,omitempty"`
	PreviousHash string   `json:"previousHash,omitempty"`
	Instances    []string `json:"instances,omitempty"`
	Reason       string   `json:"reason"`
}

func (m *Manager) recordStrategyValidationFailure(err error) {
	if m == nil {
		return
	}
	diagErr, ok := js.AsDiagnosticError(err)
	if !ok {
		return
	}
	diagnostics := diagErr.Diagnostics()
	if m.logger != nil {
		if len(diagnostics) == 0 {
			m.logger.Printf("strategy validation failed: %v", diagErr)
		} else {
			for _, diag := range diagnostics {
				m.logger.Printf("strategy validation failed: stage=%s message=%s line=%d column=%d hint=%s",
					diag.Stage, diag.Message, diag.Line, diag.Column, diag.Hint)
			}
		}
	}
	if m.uploadValidationFailures == nil {
		return
	}
	env := telemetry.Environment()
	ctx := context.Background()
	if len(diagnostics) == 0 {
		m.uploadValidationFailures.Add(ctx, 1, metric.WithAttributes(
			attribute.String("environment", env),
			attribute.String("stage", "unknown"),
		))
		return
	}
	for _, diag := range diagnostics {
		stage := string(diag.Stage)
		if stage == "" {
			stage = "unknown"
		}
		m.uploadValidationFailures.Add(ctx, 1, metric.WithAttributes(
			attribute.String("environment", env),
			attribute.String("stage", stage),
		))
	}
}

// RefreshJavaScriptStrategies reloads the catalog and follows every floating selector.
func (m *Manager) RefreshJavaScriptStrategies(ctx context.Context) error {
	var targets RefreshTargets
	_, err := m.RefreshJavaScriptStrategiesWithTargets(ctx, targets)
	return err
}

// RefreshJavaScriptStrategiesWithTargets refreshes the catalog but moves only
// instances matching a supplied name, case-sensitive alias or current hash.
func (m *Manager) RefreshJavaScriptStrategiesWithTargets(ctx context.Context, targets RefreshTargets) ([]RefreshResult, error) {
	m.changes.Lock()
	defer m.changes.Unlock()
	return m.refresh(ctx, targets)
}

func (m *Manager) refresh(ctx context.Context, targets RefreshTargets) ([]RefreshResult, error) {
	if m.unverified.Any() {
		return nil, contextstore.ErrUnverified
	}
	requested := make(map[string]bool)
	for _, raw := range targets.Strategies {
		ref, err := js.ParseSelector(raw)
		if err != nil {
			return nil, fmt.Errorf("refresh selector: %w", err)
		}
		requested[ref.String()] = false
	}
	for _, raw := range targets.Hashes {
		ref, err := js.ParseSelector(raw)
		if err != nil || ref.Name != "" {
			return nil, fmt.Errorf("invalid refresh hash %q", raw)
		}
		requested[ref.Hash] = false
	}
	if err := m.jsLoader.RefreshCatalog(ctx, targets.RegistryRevision, targets.Verify); err != nil {
		return nil, fmt.Errorf("refresh registry: %w", err)
	}
	results := make([]RefreshResult, 0)
	var incomplete IncompleteRefreshError
	for _, instance := range m.Instances() {
		match := len(requested) == 0
		keys := []string{instance.StrategyIdentifier, instance.StrategyHash, instance.StrategySelector}
		if instance.StrategySelector == instance.StrategyIdentifier {
			keys = append(keys, instance.StrategyIdentifier+":latest")
		}
		for _, key := range keys {
			if _, ok := requested[key]; ok {
				match = true
				requested[key] = true
			}
		}
		if !match {
			continue
		}
		spec, err := m.specForID(instance.ID)
		if err != nil {
			incomplete.record(instance, "resolve", err)
			incomplete.Results = results
			return results, &incomplete
		}
		result := RefreshResult{Selector: spec.Strategy.Selector, Strategy: spec.Strategy.Identifier,
			Hash: spec.Strategy.Hash, PreviousHash: spec.Strategy.Hash, Instances: []string{spec.ID}, Reason: "alreadyPinned"}
		res, err := m.jsLoader.ResolveReference(spec.Strategy.Selector)
		var stage string
		switch {
		case errors.Is(err, js.ErrModuleNotFound):
			result.Reason = "retired"
			stage = "stop"
			if m.unverified.Any() {
				err = contextstore.ErrUnverified
			} else {
				err = m.stop(spec)
			}
		case err != nil:
			incomplete.record(instance, "resolve", err)
			incomplete.Results = results
			return results, &incomplete
		case spec.Strategy.Hash != res.Hash || spec.Strategy.Tag != res.Tag:
			update := cloneSpec(spec)
			update.Strategy.Hash = res.Hash
			update.Strategy.Contract = schema.ScriptContract(res.Module.Contract)
			update.Strategy.Tag = res.Tag
			// A moved alias may introduce new input requirements. Apply the
			// same validation as startup before saving even a stopped pin.
			stage = "configuration"
			update, err = m.resolveSpec(update, false)
			if err == nil {
				stage = "replace"
				err = m.replace(ctx, spec, update)
			}
			result.Reason = "refreshed"
			result.Hash = res.Hash
		}
		if err != nil {
			incomplete.record(instance, stage, err)
			continue
		}
		results = append(results, result)
	}
	for key, found := range requested {
		if found {
			continue
		}
		var result RefreshResult
		result.Selector = key
		result.Reason = "unmatched"
		results = append(results, result)
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].Selector < results[j].Selector })
	if len(incomplete.Issues) != 0 {
		incomplete.Results = results
		return results, &incomplete
	}
	return results, nil
}

// StrategyCatalog returns the active default revision of each registered strategy.
func (m *Manager) StrategyCatalog() []strategies.Metadata {
	modules := m.jsLoader.List()
	out := make([]strategies.Metadata, 0, len(modules))
	for _, module := range modules {
		out = append(out, sortedMetadata(module.Metadata))
	}
	return out
}

func sortedMetadata(meta strategies.Metadata) strategies.Metadata {
	sort.Slice(meta.Config, func(i, j int) bool { return meta.Config[i].Name < meta.Config[j].Name })
	return meta
}

// StrategyDetail returns metadata for a registered strategy selector.
func (m *Manager) StrategyDetail(name string) (strategies.Metadata, bool) {
	module, err := m.jsLoader.Get(name)
	if err != nil {
		var empty strategies.Metadata
		return empty, false
	}
	return sortedMetadata(module.Metadata), true
}

// StrategyModules returns metadata for the currently loaded JavaScript strategy modules.
func (m *Manager) StrategyModules() []js.ModuleSummary {
	if m == nil || m.jsLoader == nil {
		return nil
	}
	usage := convertModuleUsageSnapshots(m.RevisionUsageSnapshot())
	return m.jsLoader.ListWithUsage(usage)
}

// StrategyModule returns module metadata for a specific strategy.
func (m *Manager) StrategyModule(name string) (js.ModuleSummary, error) {
	if m == nil || m.jsLoader == nil {
		return js.ModuleSummary{}, js.ErrModuleNotFound
	}
	usage := convertModuleUsageSnapshots(m.RevisionUsageSnapshot())
	summary, err := m.jsLoader.ModuleWithUsage(name, usage)
	if err != nil {
		return js.ModuleSummary{}, fmt.Errorf("strategy module %q: %w", name, err)
	}
	return summary, nil
}

// ResolveStrategySelector resolves a module selector into the corresponding revision.
func (m *Manager) ResolveStrategySelector(selector string) (js.ModuleResolution, error) {
	if m == nil || m.jsLoader == nil {
		var empty js.ModuleResolution
		return empty, fmt.Errorf("strategy loader unavailable")
	}
	resolution, err := m.jsLoader.ResolveReference(selector)
	if err != nil {
		var empty js.ModuleResolution
		return empty, fmt.Errorf("resolve selector %q: %w", selector, err)
	}
	return resolution, nil
}

// RegistryExport returns the registry manifest alongside usage summaries.
func (m *Manager) RegistryExport() (js.RegistrySnapshot, []RevisionUsageSummary, error) {
	if m == nil || m.jsLoader == nil {
		return nil, nil, fmt.Errorf("strategy loader unavailable")
	}
	snapshot, err := m.jsLoader.RegistrySnapshot()
	if err != nil {
		return nil, nil, fmt.Errorf("registry snapshot: %w", err)
	}
	usage := m.RevisionUsageSnapshot()
	return snapshot, usage, nil
}

// StrategySource retrieves the raw JavaScript source for the named strategy.
func (m *Manager) StrategySource(name string, authorized bool) ([]byte, error) {
	if m == nil || m.jsLoader == nil {
		return nil, js.ErrModuleNotFound
	}
	source, err := m.jsLoader.Read(name, authorized)
	if err != nil {
		return nil, fmt.Errorf("strategy source %q: %w", name, err)
	}
	return source, nil
}

// UpsertStrategy stages an upload or validates it against an existing selector.
func (m *Manager) UpsertStrategy(ctx context.Context, source []byte, request js.Upload) (js.ModuleResolution, error) {
	m.changes.Lock()
	defer m.changes.Unlock()
	request.Bindings = m.bindings()
	res, err := m.jsLoader.Store(ctx, source, request)
	if err != nil {
		m.recordStrategyValidationFailure(err)
		return res, fmt.Errorf("strategy upsert: %w", err)
	}
	return res, nil
}

// AssignStrategyTag re-points the supplied tag alias to the provided revision hash.
func (m *Manager) AssignStrategyTag(ctx context.Context, name, tag, hash string, refresh bool, review js.TagReview) (string, error) {
	m.changes.Lock()
	defer m.changes.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if refresh && review.RegistryRevision == "" {
		return "", errors.New("review the registry before refreshing")
	}
	change, err := m.jsLoader.AssignTag(name, tag, hash, review)
	if err != nil {
		return "", fmt.Errorf("assign tag %s:%s: %w", name, tag, err)
	}
	if m.logger != nil {
		m.logger.Printf("strategy tag %s:%s moved from %s to %s", name, tag, change.Previous, hash)
	}
	if refresh {
		target := name + ":" + tag
		_, refreshErr := m.refresh(ctx, RefreshTargets{RegistryRevision: change.Revision, Strategies: []string{target}, Hashes: nil, Verify: func() error {
			// The alias is already durable. A changed review can stop its optional
			// refresh but cannot report the whole operation as not applied.
			if review.Verify != nil && review.Verify() != nil {
				return js.ErrRegistryChanged
			}
			return nil
		}})
		if refreshErr != nil {
			return change.Previous, fmt.Errorf("%w: %w", ErrTagAssigned, refreshErr)
		}
	}
	if m.tagAssignmentCounter != nil && !strings.EqualFold(change.Previous, hash) {
		env := telemetry.Environment()
		m.tagAssignmentCounter.Add(ctx, 1, metric.WithAttributes(
			attribute.String("environment", env),
			attribute.String("strategy", strings.ToLower(strings.TrimSpace(name))),
			attribute.String("tag", strings.ToLower(strings.TrimSpace(tag))),
		))
	}
	return change.Previous, nil
}

// DeleteStrategyTag removes a tag alias while honoring guard rails.
func (m *Manager) DeleteStrategyTag(name, tag string, allowOrphan bool, verify func() error) (string, error) {
	m.changes.Lock()
	defer m.changes.Unlock()
	hash, err := m.jsLoader.DeleteTag(name, tag, allowOrphan, verify)
	if err != nil {
		return "", fmt.Errorf("delete tag %s:%s: %w", name, tag, err)
	}
	if m.logger != nil {
		m.logger.Printf("strategy tag %s:%s removed (hash %s)", name, tag, hash)
	}
	if m.tagDeleteCounter != nil {
		env := telemetry.Environment()
		m.tagDeleteCounter.Add(context.Background(), 1, metric.WithAttributes(
			attribute.String("environment", env),
			attribute.String("strategy", strings.ToLower(strings.TrimSpace(name))),
			attribute.String("tag", strings.ToLower(strings.TrimSpace(tag))),
			attribute.Bool("allowOrphan", allowOrphan),
		))
	}
	return hash, nil
}

// PinnedRevisionError includes stopped instances as well as running ones.
// Both need their immutable sources to survive the next restart.
type PinnedRevisionError struct {
	Selector  string
	Hash      string
	Instances []string
}

func (e *PinnedRevisionError) Error() string {
	return fmt.Sprintf("strategy %s is in use by %d registered instances", e.Selector, len(e.Instances))
}

// RemoveStrategy deletes exactly the requested revision or named strategy.
func (m *Manager) RemoveStrategy(name string, verify func() error) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	ref, err := js.ParseSelector(name)
	if err != nil {
		return fmt.Errorf("strategy remove: %w", err)
	}
	var hash string
	if ref.Tag != "" || ref.Hash != "" {
		res, err := m.jsLoader.ResolveReference(ref.String())
		if err != nil {
			return fmt.Errorf("strategy remove %q: %w", name, err)
		}
		hash = res.Hash
		ref.Name = res.Name
	}
	var pins []string
	m.mu.RLock()
	for id, spec := range m.specs {
		if spec.Strategy.Identifier == ref.Name && (hash == "" || spec.Strategy.Hash == hash) {
			pins = append(pins, id)
		}
	}
	m.mu.RUnlock()
	if len(pins) > 0 {
		sort.Strings(pins)
		return &PinnedRevisionError{Selector: ref.String(), Hash: hash, Instances: pins}
	}
	if err := m.jsLoader.Delete(ref.String(), verify); err != nil {
		return fmt.Errorf("strategy remove %q: %w", name, err)
	}
	return nil
}

// StrategyDirectory returns the filesystem directory backing JavaScript strategies.
func (m *Manager) StrategyDirectory() string {
	if m == nil {
		return ""
	}
	return m.strategyDir
}
