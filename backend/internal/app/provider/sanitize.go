package provider

import (
	"github.com/coachpo/meltica/internal/domain/schema"

	"github.com/coachpo/meltica/internal/infra/config"
)

// SanitizeProviderSpec returns a copy without sensitive settings.
func SanitizeProviderSpec(spec config.ProviderSpec) config.ProviderSpec {
	spec.Config = schema.RedactConfig(spec.Config)
	return spec
}

// Only preserve omitted sensitive values. Non-secret options can be removed,
// and a change of adapter must never carry credentials to another venue.
func preserveCredentials(previous, next map[string]any) map[string]any {
	if next == nil {
		next = make(map[string]any)
	}
	for key, value := range previous {
		if schema.SensitiveKey(key) {
			if _, ok := next[key]; !ok {
				next[key] = value
			}
			continue
		}
		nested, ok := value.(map[string]any)
		if !ok {
			continue
		}
		child, ok := next[key].(map[string]any)
		if next[key] != nil && !ok {
			continue
		}
		merged := preserveCredentials(nested, child)
		if len(merged) > 0 {
			next[key] = merged
		}
	}
	return next
}
