// Package control coordinates operations spanning provider and strategy managers.
package control

import (
	"context"
	"errors"
	"fmt"

	"github.com/coachpo/meltica/internal/app/lambda/runtime"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/config"
)

// Backup is a complete replacement for the dynamic context. It contains
// neither connection secrets nor an instruction to start trading.
type Backup struct {
	Providers []config.ProviderSpec `json:"providers"`
	Lambdas   []config.LambdaSpec   `json:"lambdas"`
	Risk      schema.RiskConfig     `json:"risk"`
}

// Service operates under the control plane's shared mutation lock.
type Service struct {
	Instances         *runtime.Manager
	Providers         *provider.Manager
	Store             contextstore.Store
	BaselineProviders map[string]struct{}
	// CheckTransfers, when provided, checks the exact old aliases that lose
	// account access. It runs before stopping a VM or changing a route.
	CheckTransfers func([]string) error
}

// Export excludes baseline resources, which are supplied by the gateway.
func (s Service) Export() Backup {
	result := Backup{Risk: s.Instances.RiskLimits().Config(), Providers: []config.ProviderSpec{}, Lambdas: []config.LambdaSpec{}}
	for _, spec := range s.Providers.SanitizedProviderSpecs() {
		if _, ok := s.BaselineProviders[config.ResourceKey(spec.Name)]; !ok {
			result.Providers = append(result.Providers, spec)
		}
	}
	for _, summary := range s.Instances.Instances() {
		if s.Instances.IsBaseline(summary.ID) {
			continue
		}
		item, _ := s.Instances.Instance(summary.ID)
		item.Strategy.Config = schema.RedactConfig(item.Strategy.Config)
		result.Lambdas = append(result.Lambdas, config.LambdaSpec{OriginID: "", ID: item.ID, Strategy: item.Strategy, ProviderSymbols: item.ProviderSymbols, Providers: item.Providers})
	}
	return result
}

// Restore validates references and pins, commits durable changes, then
// publishes the stopped context. Risk overrides apply to this process only.
func (s Service) Restore(ctx context.Context, input Backup) error {
	limits, err := risk.ParseLimits(input.Risk)
	if err != nil {
		return fmt.Errorf("risk: %w", err)
	}
	if input.Providers == nil || input.Lambdas == nil {
		return fmt.Errorf("providers and lambdas arrays required")
	}
	plan, err := s.Providers.PlanReplacement(input.Providers, s.BaselineProviders)
	if err != nil {
		return fmt.Errorf("prepare providers: %w", err)
	}
	available := make(map[string]string, len(plan.Providers))
	for _, item := range plan.Providers {
		available[item.Name] = item.Adapter
	}
	affected := plan.RemoveProviders
	for _, item := range s.Providers.ProviderMetadataSnapshot() {
		if _, baseline := s.BaselineProviders[config.ResourceKey(item.Name)]; baseline {
			available[item.Name] = item.Identifier
		} else if next, keep := available[item.Name]; keep && next != item.Identifier {
			affected = append(affected, item.Name)
		}
	}
	for _, summary := range s.Instances.Instances() {
		if !s.Instances.IsBaseline(summary.ID) {
			continue
		}
		for _, name := range summary.Providers {
			if _, baseline := s.BaselineProviders[config.ResourceKey(name)]; !baseline {
				return fmt.Errorf("provider %s required by baseline instance %s", name, summary.ID)
			}
		}
	}
	targets := make([]config.LambdaSpec, 0, len(input.Lambdas))
	for _, spec := range input.Lambdas {
		spec.Strategy.Config = schema.RedactConfig(spec.Strategy.Config)
		if err := spec.Normalize(); err != nil {
			return fmt.Errorf("prepare scope: %w", err)
		}
		for _, name := range spec.Providers {
			if available[name] == "" {
				return fmt.Errorf("lambda %s references unknown provider %s", spec.ID, name)
			}
		}
		targets = append(targets, spec)
	}
	if len(affected) > 0 && s.CheckTransfers != nil {
		if err := s.CheckTransfers(affected); err != nil {
			return fmt.Errorf("review affected transfers: %w", err)
		}
	}
	err = s.Instances.ReplaceDynamic(ctx, targets, plan, func(replacement contextstore.Replacement) error {
		return s.Providers.CommitReplacement(ctx, replacement, s.Store)
	})
	if err != nil {
		if errors.Is(err, contextstore.ErrUnverified) && s.Instances.RestoreUncertain() {
			s.Providers.QuiesceReplacement(plan)
		}
		return fmt.Errorf("restore instances: %w", err)
	}
	s.Instances.UpdateRiskLimits(limits)
	return nil
}
