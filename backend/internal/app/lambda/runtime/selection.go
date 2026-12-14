package runtime

import (
	"fmt"
	"strings"

	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/app/lambda/strategies"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/config"
)

// ResolveSnapshot validates a stopped restore candidate without mutating
// manager state. A backup can retain an alias that has moved since export.
func (m *Manager) ResolveSnapshot(input config.LambdaSpec) (config.LambdaSpec, error) {
	return m.resolveSpec(input, true)
}

func (m *Manager) resolveSpec(input config.LambdaSpec, keepPin bool) (config.LambdaSpec, error) {
	spec := cloneSpec(input)
	if err := spec.Normalize(); err != nil {
		return spec, fmt.Errorf("normalize scope: %w", err)
	}
	if spec.ID == "" || strings.Contains(spec.ID, "/") || spec.ID == "." || spec.ID == ".." {
		return spec, fmt.Errorf("valid lambda id required")
	}
	strategy := &spec.Strategy
	if raw, ok := strategy.Config["dry_run"]; !ok {
		strategy.Config["dry_run"] = true
	} else if _, ok := raw.(bool); !ok {
		return spec, fmt.Errorf("lambda %s: dry_run must be a boolean", spec.ID)
	}
	id, err := js.ParseSelector(strategy.Identifier)
	if err != nil || id.Name == "" {
		return spec, fmt.Errorf("lambda %s: invalid strategy identifier %q", spec.ID, strategy.Identifier)
	}
	ref := id
	switch {
	case strategy.Selector != "":
		ref, err = js.ParseSelector(strategy.Selector)
		if err != nil {
			return spec, fmt.Errorf("lambda %s: selector: %w", spec.ID, err)
		}
		if ref.Name != id.Name || (id.Tag != "" || id.Hash != "") && ref != id {
			return spec, fmt.Errorf("lambda %s: selector %q does not match identifier %q", spec.ID, strategy.Selector, strategy.Identifier)
		}
	case id.Tag == "" && id.Hash == "" && strategy.Hash != "":
		ref, err = js.ParseSelector(id.Name + "@" + strategy.Hash)
	case id.Tag == "" && id.Hash == "" && strategy.Tag != "":
		ref, err = js.ParseSelector(id.Name + ":" + strategy.Tag)
	}
	if err != nil {
		return spec, fmt.Errorf("lambda %s strategy: %w", spec.ID, err)
	}
	lookup := ref.String()
	if strategy.Hash != "" {
		pin, err := js.ParseSelector(id.Name + "@" + strategy.Hash)
		if err != nil {
			return spec, fmt.Errorf("lambda %s pin: %w", spec.ID, err)
		}
		if ref.Hash != "" && ref.Hash != pin.Hash {
			return spec, fmt.Errorf("lambda %s: conflicting revision hashes", spec.ID)
		}
		if keepPin {
			lookup = pin.String()
		}
		strategy.Hash = pin.Hash
	}
	res, err := m.jsLoader.ResolveReference(lookup)
	if err != nil {
		return spec, fmt.Errorf("lambda %s strategy %q not registered: %w", spec.ID, lookup, err)
	}
	if strategy.Hash != "" && strategy.Hash != res.Hash {
		return spec, fmt.Errorf("lambda %s: hash does not match selector", spec.ID)
	}
	if strategy.Tag != "" && strategy.Tag != res.Tag && strategy.Tag != ref.Tag {
		return spec, fmt.Errorf("lambda %s: tag does not match selector", spec.ID)
	}
	// Snapshots predating multiple APIs always used 1, regardless of
	// whether a digest was separate or embedded in the selector.
	if keepPin && strategy.Contract == 0 && (strategy.Hash != "" || ref.Hash != "") {
		strategy.Contract = 1
	}
	if strategy.Contract != 0 && int32(strategy.Contract) != res.Module.Contract {
		return spec, fmt.Errorf("lambda %s: %w", spec.ID, js.ErrContractChanged)
	}
	if err := strategies.ValidateSettings(res.Module.Metadata, res.Module.Contract, strategy.Config); err != nil {
		return spec, fmt.Errorf("lambda %s configuration: %w", spec.ID, err)
	}
	strategy.Identifier = res.Name
	strategy.Selector = ref.String()
	strategy.Hash = res.Hash
	strategy.Contract = schema.ScriptContract(res.Module.Contract)
	strategy.Tag = res.Tag
	return spec, nil
}
