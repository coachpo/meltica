package dispatcher

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coachpo/meltica/internal/domain/errs"
	"github.com/coachpo/meltica/internal/domain/schema"
)

// Route captures dispatcher routing metadata for a canonical type.
type Route struct {
	Provider string
	Type     schema.RouteType
	WSTopics []string
	RestFns  []RestFn
	Filters  []FilterRule
}

// RestFn configures a REST polling routine used by the dispatcher.
type RestFn struct {
	Name     string
	Endpoint string
	Interval time.Duration
	Parser   string
}

// FilterRule defines a predicate applied to raw instances before canonicalisation.
type FilterRule struct {
	Field string
	Op    string
	Value any
}

// Table stores canonical routes keyed by type.
type Table struct {
	mu      sync.RWMutex
	routes  map[RouteKey]Route
	version atomic.Int64
}

// RouteKey uniquely identifies a route dimension for a provider and canonical type.
type RouteKey struct {
	Provider string
	Type     schema.RouteType
}

// Providers are looked up by their exact configured names. Lowercasing
// here merges distinct allowed names (for example i and İ).
func (k RouteKey) normalize() RouteKey {
	return RouteKey{
		Provider: strings.TrimSpace(k.Provider),
		Type:     schema.NormalizeRouteType(k.Type),
	}
}

// NewTable constructs an empty dispatch table.
func NewTable() *Table {
	table := new(Table)
	table.routes = make(map[RouteKey]Route)
	return table
}

// Upsert inserts or replaces the provided route.
func (t *Table) Upsert(route Route) error {
	if err := route.Type.Validate(); err != nil {
		return fmt.Errorf("validate route type: %w", err)
	}
	route.Type = schema.NormalizeRouteType(route.Type)
	route.Provider = strings.TrimSpace(route.Provider)
	if route.Provider == "" {
		return fmt.Errorf("provider required")
	}
	for _, fn := range route.RestFns {
		if err := validateRestFn(fn); err != nil {
			return err
		}
	}
	for i, filter := range route.Filters {
		if err := filter.Validate(); err != nil {
			return fmt.Errorf("route %s filter[%d]: %w", route.Type, i, errs.New("dispatcher/route", errs.CodeInvalid, errs.WithCause(err)))
		}
	}

	key := RouteKey{Provider: route.Provider, Type: route.Type}.normalize()

	t.mu.Lock()
	t.routes[key] = route
	t.mu.Unlock()
	return nil
}

func (t *Table) replace(routes map[RouteKey]Route) {
	t.mu.Lock()
	t.routes = routes
	t.NextVersion()
	t.mu.Unlock()
}

// Remove deletes the route if present.
func (t *Table) Remove(provider string, typ schema.RouteType) {
	key := RouteKey{Provider: provider, Type: typ}.normalize()
	t.mu.Lock()
	delete(t.routes, key)
	t.mu.Unlock()
}

// Lookup returns the route if present.
func (t *Table) Lookup(provider string, typ schema.RouteType) (Route, bool) {
	key := RouteKey{Provider: provider, Type: typ}.normalize()
	t.mu.RLock()
	route, ok := t.routes[key]
	t.mu.RUnlock()
	return route, ok
}

// Routes returns a shallow copy of all routes keyed by provider+type.
func (t *Table) Routes() map[RouteKey]Route {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make(map[RouteKey]Route, len(t.routes))
	for k, v := range t.routes {
		out[k] = v
	}
	return out
}

// SetVersion updates the routing table version.
func (t *Table) SetVersion(version int64) {
	t.version.Store(version)
}

// Version returns the current routing table version.
func (t *Table) Version() int64 {
	return t.version.Load()
}

// NextVersion increments and returns the routing version.
func (t *Table) NextVersion() int64 {
	return t.version.Add(1)
}

// Match reports whether the route accepts the provided raw instance.
func (r Route) Match(raw schema.RawInstance) bool {
	for _, filter := range r.Filters {
		if !filter.Match(raw) {
			return false
		}
	}
	return true
}

// Validate ensures the rule definition is well-formed.
func (rule FilterRule) Validate() error {
	if strings.TrimSpace(rule.Field) == "" {
		return fmt.Errorf("field required")
	}
	if strings.TrimSpace(rule.Op) == "" {
		return fmt.Errorf("operator required")
	}
	return nil
}

// Match evaluates the rule against a raw instance.
func (rule FilterRule) Match(raw schema.RawInstance) bool {
	path := strings.Split(rule.Field, ".")
	value, ok := resolvePath(path, raw)
	if !ok {
		return false
	}
	switch strings.ToLower(rule.Op) {
	case "eq":
		return compareEqual(value, rule.Value)
	case "neq":
		return !compareEqual(value, rule.Value)
	case "in":
		return contains(value, rule.Value)
	case "prefix":
		return hasPrefix(value, rule.Value)
	default:
		return false
	}
}

func validateRestFn(fn RestFn) error {
	if strings.TrimSpace(fn.Name) == "" {
		return fmt.Errorf("REST route %q: %w", fn.Name, errs.New("dispatcher/rest", errs.CodeInvalid, errs.WithMessage("name required")))
	}
	if strings.TrimSpace(fn.Endpoint) == "" {
		return fmt.Errorf("REST route %q: %w", fn.Name, errs.New("dispatcher/rest", errs.CodeInvalid, errs.WithMessage("endpoint required")))
	}
	if fn.Interval <= 0 {
		return fmt.Errorf("REST route %q: %w", fn.Name, errs.New("dispatcher/rest", errs.CodeInvalid, errs.WithMessage("interval must be >0")))
	}
	return nil
}

func resolvePath(path []string, raw any) (any, bool) {
	if len(path) == 0 {
		return raw, true
	}
	var current map[string]any
	switch v := raw.(type) {
	case map[string]any:
		current = v
	case schema.RawInstance:
		current = map[string]any(v)
	default:
		return nil, false
	}
	value, ok := current[path[0]]
	if !ok {
		return nil, false
	}
	return resolvePath(path[1:], value)
}

func compareEqual(lhs any, rhs any) bool {
	return fmt.Sprint(lhs) == fmt.Sprint(rhs)
}

func hasPrefix(lhs any, rhs any) bool {
	needle := fmt.Sprint(rhs)
	return strings.HasPrefix(strings.ToUpper(fmt.Sprint(lhs)), strings.ToUpper(needle))
}

func contains(value any, set any) bool {
	switch s := set.(type) {
	case []any:
		for _, item := range s {
			if compareEqual(value, item) {
				return true
			}
		}
	case []string:
		lhs := fmt.Sprint(value)
		for _, item := range s {
			if lhs == item {
				return true
			}
		}
	case string:
		return strings.Contains(strings.ToUpper(s), strings.ToUpper(fmt.Sprint(value)))
	case map[string]any:
		_, ok := s[fmt.Sprint(value)]
		return ok
	}
	return false
}
