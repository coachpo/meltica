package config

import (
	"fmt"
	"sort"
	"strings"
)

// ProviderSpec describes a single provider instance and its configuration payload.
type ProviderSpec struct {
	Name    string         `json:"name"`
	Adapter string         `json:"adapter"`
	Config  map[string]any `json:"config"`
}

// BuildProviderSpecs converts provider entries from the application configuration into provider specifications.
func BuildProviderSpecs(providers map[Provider]map[string]any) ([]ProviderSpec, error) {
	if len(providers) == 0 {
		return []ProviderSpec{}, nil
	}

	specs := make([]ProviderSpec, 0, len(providers))
	for key, data := range providers {
		name := strings.TrimSpace(string(key))
		if name == "" {
			return nil, fmt.Errorf("provider name required")
		}
		if data == nil {
			return nil, fmt.Errorf("provider %q configuration required", name)
		}

		rawAdapter, ok := data["adapter"]
		if !ok {
			return nil, fmt.Errorf("provider %q missing adapter block", name)
		}

		adapterConfig, ok := rawAdapter.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("provider %q adapter block must be a map", name)
		}

		rawIdentifier, ok := adapterConfig["identifier"]
		if !ok {
			return nil, fmt.Errorf("provider %q adapter.identifier required", name)
		}
		identifierStr, ok := rawIdentifier.(string)
		if !ok || strings.TrimSpace(identifierStr) == "" {
			return nil, fmt.Errorf("provider %q adapter.identifier must be non-empty string", name)
		}

		canonical := normalizeAdapterIdentifier(identifierStr)

		config := make(map[string]any, len(adapterConfig)+1)
		for k, v := range adapterConfig {
			config[k] = v
		}
		config["provider_name"] = name
		config["identifier"] = canonical

		specs = append(specs, ProviderSpec{
			Name:    name,
			Adapter: canonical,
			Config:  config,
		})
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	return specs, nil
}
