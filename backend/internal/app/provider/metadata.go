package provider

import (
	"sort"

	"github.com/coachpo/meltica/internal/domain/schema"
)

// AdapterMetadata describes static metadata about a provider adapter.
type AdapterMetadata struct {
	Identifier     string           `json:"identifier"`
	DisplayName    string           `json:"displayName,omitempty"`
	Venue          string           `json:"venue,omitempty"`
	Description    string           `json:"description,omitempty"`
	Capabilities   []string         `json:"capabilities,omitempty"`
	SettingsSchema []AdapterSetting `json:"settingsSchema"`
}

// AdapterSetting details a user-configurable adapter parameter.
type AdapterSetting struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
	Default     any    `json:"default,omitempty"`
	Required    bool   `json:"required"`
}

// Clone returns a deep copy of the adapter metadata.
func (m AdapterMetadata) Clone() AdapterMetadata {
	clone := m
	clone.Capabilities = append([]string(nil), m.Capabilities...)
	clone.SettingsSchema = CloneAdapterSettings(m.SettingsSchema)
	return clone
}

// CloneAdapterSettings returns a shallow copy of the adapter settings slice.
func CloneAdapterSettings(settings []AdapterSetting) []AdapterSetting {
	out := make([]AdapterSetting, len(settings))
	copy(out, settings)
	return out
}

// RuntimeMetadata summarizes a running provider instance.
type RuntimeMetadata struct {
	Revision               string         `json:"revision"`
	PendingStop            bool           `json:"pendingStop"`
	ExecutionReady         bool           `json:"executionReady"`
	CredentialsConfigured  bool           `json:"credentialsConfigured"`
	Name                   string         `json:"name"`
	Adapter                string         `json:"adapter"`
	Identifier             string         `json:"identifier"`
	InstrumentRevision     string         `json:"instrumentRevision,omitempty"`
	InstrumentCount        int            `json:"instrumentCount"`
	Settings               map[string]any `json:"settings"`
	Running                bool           `json:"running"`
	Status                 Status         `json:"status"`
	StartupError           string         `json:"startupError,omitempty"`
	DependentInstances     []string       `json:"dependentInstances,omitempty"`
	DependentInstanceCount int            `json:"dependentInstanceCount,omitempty"`
}

// RuntimeDetail contains the detailed metadata for a provider instance.
type RuntimeDetail struct {
	RuntimeMetadata
	Instruments     []schema.Instrument `json:"instruments"`
	AdapterMetadata AdapterMetadata     `json:"adapter"`
}

// SortRuntimeMetadata sorts the slice in-place by provider name.
func SortRuntimeMetadata(meta []RuntimeMetadata) {
	sort.Slice(meta, func(i, j int) bool { return meta[i].Name < meta[j].Name })
}
