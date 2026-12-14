// Package dispatcher provides dynamic routing capabilities for event-driven systems.
package dispatcher

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"

	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/schema"
)

// RouteChange distinguishes normal changes from in-memory compensation
// after an unverified write has frozen the durable configuration.
type RouteChange struct {
	Route       Route
	Active      bool
	RuntimeOnly bool
}

// ProviderRouter defines the capabilities required to activate or deactivate provider routes.
type ProviderRouter interface {
	ApplyRoute(ctx context.Context, change RouteChange) error
}

// RouteDeclaration captures a lambda's routing requirement.
type RouteDeclaration struct {
	Provider string
	Type     schema.RouteType
	Filters  map[string]any
}

// LambdaBatchRegistration captures a lambda registration to be applied in bulk.
type LambdaBatchRegistration struct {
	ID     string
	Routes []RouteDeclaration
}

// Registrar coordinates dynamic routing updates based on active lambdas.
type Registrar struct {
	mu      sync.Mutex
	table   *Table
	router  ProviderRouter
	lambdas map[string][]RouteDeclaration
}

// NewRegistrar constructs a dynamic route registrar.
func NewRegistrar(table *Table, router ProviderRouter) *Registrar {
	if table == nil {
		table = NewTable()
	}
	return &Registrar{mu: sync.Mutex{}, table: table, router: router, lambdas: make(map[string][]RouteDeclaration)}
}

// RegisterLambda declares or updates the routing requirements for a lambda instance.
func (r *Registrar) RegisterLambda(ctx context.Context, lambdaID string, routes []RouteDeclaration) error {
	return r.RegisterLambdaBatch(ctx, []LambdaBatchRegistration{{ID: lambdaID, Routes: routes}})
}

// RegisterLambdaBatch returns only after all route changes are acknowledged.
func (r *Registrar) RegisterLambdaBatch(ctx context.Context, regs []LambdaBatchRegistration) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("register lambda batch context: %w", err)
	}
	if len(regs) == 0 {
		return nil
	}

	normalized := make(map[string][]RouteDeclaration, len(regs))
	for i, entry := range regs {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			return fmt.Errorf("lambda batch[%d]: id required", i)
		}
		if _, duplicate := normalized[id]; duplicate {
			return fmt.Errorf("duplicate registration for %s", id)
		}
		routes := make([]RouteDeclaration, len(entry.Routes))
		for j, route := range entry.Routes {
			route.Provider = strings.TrimSpace(route.Provider)
			if route.Provider == "" {
				return fmt.Errorf("lambda %s route[%d]: provider required", id, j)
			}
			if err := route.Type.Validate(); err != nil {
				return fmt.Errorf("lambda %s route[%d]: %w", id, j, err)
			}
			route.Filters = schema.CloneMap(route.Filters)
			routes[j] = route
		}
		normalized[id] = routes
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	next := maps.Clone(r.lambdas)
	maps.Copy(next, normalized)
	return r.applyRoutes(ctx, next)
}

// UnregisterLambda removes routing requirements for a lambda instance.
func (r *Registrar) UnregisterLambda(ctx context.Context, lambdaID string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("unregister lambda context: %w", err)
	}
	lambdaID = strings.TrimSpace(lambdaID)
	if lambdaID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	next := maps.Clone(r.lambdas)
	delete(next, lambdaID)
	return r.applyRoutes(ctx, next)
}

func (r *Registrar) applyRoutes(ctx context.Context, state map[string][]RouteDeclaration) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("apply routes context: %w", err)
	}

	desired := make(map[RouteKey]Route)

	for _, routes := range state {
		for _, decl := range routes {
			key := RouteKey{Provider: decl.Provider, Type: decl.Type}.normalize()
			route := desired[key]
			route.Provider = decl.Provider
			route.Type = decl.Type
			route.Filters = mergeFilters(route.Filters, decl.Filters)
			desired[key] = route
		}
	}

	// Validate the full target before touching adapters. Readers see one
	// table version even when several producers must acknowledge changes.
	staged := NewTable()
	for _, route := range desired {
		if err := staged.Upsert(route); err != nil {
			return err
		}
	}
	current := r.table.Routes()
	keys := make([]RouteKey, 0, len(current)+len(desired))
	for key, route := range desired {
		if prev, ok := current[key]; !ok || !EqualRoutes(prev, route) {
			keys = append(keys, key)
		}
	}
	for key := range current {
		if _, ok := desired[key]; !ok {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Provider != keys[j].Provider {
			return keys[i].Provider < keys[j].Provider
		}
		return keys[i].Type < keys[j].Type
	})
	if r.router != nil {
		for i, key := range keys {
			if err := r.changeRoute(ctx, key, current, desired, false); err != nil {
				cancelSafe := context.WithoutCancel(ctx)
				for j := i - 1; j >= 0; j-- {
					prevKey := keys[j]
					if restoreErr := r.changeRoute(cancelSafe, prevKey, desired, current, errors.Is(err, contextstore.ErrUnverified)); restoreErr != nil {
						err = errors.Join(err, fmt.Errorf("restore route: %w", restoreErr))
						// Keep the last acknowledged state retryable.
						if route, exists := desired[prevKey]; exists {
							current[prevKey] = route
						} else {
							delete(current, prevKey)
						}
						r.table.replace(maps.Clone(current))
					}
				}
				return err
			}
		}
	}
	if len(keys) > 0 {
		r.table.replace(staged.routes)
	}
	r.lambdas = state
	return nil
}

func (r *Registrar) changeRoute(ctx context.Context, key RouteKey, from, to map[RouteKey]Route, runtimeOnly bool) error {
	route, active := to[key]
	if !active {
		route = from[key]
	}
	change := RouteChange{Route: route, Active: active, RuntimeOnly: runtimeOnly}
	if err := r.router.ApplyRoute(ctx, change); err != nil {
		action := "activate"
		if !active {
			action = "deactivate"
		}
		return fmt.Errorf("%s %s/%s: %w", action, route.Provider, route.Type, err)
	}
	return nil
}

// Instruments returns the sorted symbols of the provider-scoped route.
func (r Route) Instruments() []string {
	set := make(map[string]struct{})
	for _, filter := range r.Filters {
		if !strings.EqualFold(filter.Field, "instrument") {
			continue
		}
		for _, raw := range flattenValues(filter.Value) {
			if symbol := strings.ToUpper(strings.TrimSpace(raw)); symbol != "" {
				set[symbol] = struct{}{}
			}
		}
	}
	result := make([]string, 0, len(set))
	for symbol := range set {
		result = append(result, symbol)
	}
	sort.Strings(result)
	return result
}

func mergeFilters(existing []FilterRule, overrides map[string]any) []FilterRule {
	if len(overrides) == 0 {
		return normalizeFilters(existing)
	}

	fieldSets := make(map[string]map[string]struct{})

	accumulate := func(field string, value any) {
		field = strings.TrimSpace(field)
		if field == "" {
			return
		}
		set, ok := fieldSets[field]
		if !ok {
			set = make(map[string]struct{})
			fieldSets[field] = set
		}
		for _, entry := range flattenValues(value) {
			set[entry] = struct{}{}
		}
	}

	for _, rule := range existing {
		accumulate(rule.Field, rule.Value)
	}

	for field, value := range overrides {
		accumulate(field, value)
	}

	out := make([]FilterRule, 0, len(fieldSets))
	for field, values := range fieldSets {
		normValues := make([]string, 0, len(values))
		for value := range values {
			normValues = append(normValues, value)
		}
		sort.Strings(normValues)
		rule := FilterRule{
			Field: field,
			Op:    "",
			Value: nil,
		}
		if len(normValues) == 1 {
			rule.Op = "eq"
			rule.Value = normValues[0]
		} else {
			rule.Op = "in"
			rule.Value = normValues
		}
		out = append(out, rule)
	}

	return normalizeFilters(out)
}

func flattenValues(value any) []string {
	switch v := value.(type) {
	case nil:
		return nil
	case string:
		return []string{strings.TrimSpace(v)}
	case []string:
		out := make([]string, 0, len(v))
		for _, entry := range v {
			out = append(out, strings.TrimSpace(entry))
		}
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, entry := range v {
			out = append(out, strings.TrimSpace(fmt.Sprint(entry)))
		}
		return out
	default:
		return []string{strings.TrimSpace(fmt.Sprint(value))}
	}
}

func normalizeFilters(filters []FilterRule) []FilterRule {
	if len(filters) == 0 {
		return nil
	}
	out := make([]FilterRule, len(filters))
	for i, filter := range filters {
		filter.Field = strings.TrimSpace(filter.Field)
		filter.Op = strings.TrimSpace(strings.ToLower(filter.Op))
		if filter.Op == "" {
			if _, ok := filter.Value.([]string); ok {
				filter.Op = "in"
			} else {
				filter.Op = "eq"
			}
		}
		switch v := filter.Value.(type) {
		case []string:
			values := make([]string, 0, len(v))
			for _, entry := range v {
				values = append(values, strings.TrimSpace(entry))
			}
			sort.Strings(values)
			filter.Value = values
		case []any:
			values := make([]string, 0, len(v))
			for _, entry := range v {
				values = append(values, strings.TrimSpace(fmt.Sprint(entry)))
			}
			sort.Strings(values)
			filter.Value = values
			if filter.Op == "eq" {
				if len(values) == 1 {
					filter.Value = values[0]
				} else {
					filter.Op = "in"
				}
			}
		case string:
			filter.Value = strings.TrimSpace(v)
		}
		out[i] = filter
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Field == out[j].Field {
			return out[i].Op < out[j].Op
		}
		return out[i].Field < out[j].Field
	})
	return out
}
