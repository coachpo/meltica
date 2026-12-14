package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/infra/config"
)

// WalletFactory constructs an account-only client from explicitly declared
// credential settings. It cannot inherit URLs or other operator inputs.
type WalletFactory func(map[string]string) funds.Client

type walletFactory struct {
	fields []string
	build  WalletFactory
}

// RegisterWallet enables the venue's manual transfer protocol, not the
// operator permission to use it. Omitted credentials permit public feeds.
func (r *Registry) RegisterWallet(adapter string, fields []string, build WalletFactory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.wallets[adapter] = walletFactory{fields: slices.Clone(fields), build: build}
}

func (r *Registry) wallet(adapter string) walletFactory {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.wallets[adapter]
}

// Keep credential fields together in one envelope. In particular a public
// option edited later must not shadow a previously supplied flat key.
func (f walletFactory) normalize(cfg map[string]any) error {
	if f.build == nil {
		return nil
	}
	nested, ok := cfg["config"].(map[string]any)
	if cfg["config"] != nil && !ok {
		return fmt.Errorf("adapter config must be an object")
	}
	if !ok {
		nested = make(map[string]any)
	}
	for k, v := range cfg {
		if k == "config" || k == "provider_name" || k == "identifier" {
			continue
		}
		if _, duplicate := nested[k]; duplicate {
			return fmt.Errorf("ambiguous adapter settings")
		}
		nested[k] = v
		delete(cfg, k)
	}
	if len(nested) > 0 {
		cfg["config"] = nested
	}
	return nil
}

func (f walletFactory) credentials(spec config.ProviderSpec) (map[string]string, error) {
	if f.build == nil {
		return nil, nil
	}
	nested, _ := spec.Config["config"].(map[string]any)
	keys := make(map[string]string, len(f.fields))
	for _, name := range f.fields {
		raw, exists := nested[name]
		if !exists {
			continue
		}
		value, ok := raw.(string)
		if !ok || strings.ContainsAny(value, "\r\n\x00") {
			return nil, funds.ErrCredentials
		}
		if value = strings.TrimSpace(value); value != "" {
			keys[name] = value
		}
	}
	if len(keys) > 0 && len(keys) != len(f.fields) {
		return nil, funds.ErrCredentials
	}
	return keys, nil
}

// Wallet resolves an exact, case-sensitive provider without starting its
// market adapter, subscribing to anything or exposing raw credentials.
func (m *Manager) Wallet(name string) (funds.Client, string, []string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	state, ok := m.states[name]
	var spec config.ProviderSpec
	if ok {
		spec = state.spec
	}
	if !ok {
		return nil, "", nil, funds.ErrUnknownProvider
	}
	f := m.registry.wallet(spec.Adapter)
	if f.build == nil {
		return nil, "", nil, funds.ErrRoute
	}
	credentials, err := f.credentials(spec)
	if err != nil || len(credentials) == 0 {
		return nil, "", nil, funds.ErrCredentials
	}
	signature := sha256.New()
	_, _ = signature.Write([]byte(spec.Adapter))
	for _, field := range f.fields {
		_, _ = signature.Write([]byte("\x00" + credentials[field]))
	}
	// A second local alias with the same API key is another known user
	// of the same wallet. Different keys cannot be correlated without
	// additional private account requests.
	var aliases []string
	for alias, state := range m.states {
		if state.spec.Adapter != spec.Adapter {
			continue
		}
		other, err := f.credentials(state.spec)
		if err == nil && other["api_key"] == credentials["api_key"] {
			aliases = append(aliases, alias)
		}
	}
	slices.Sort(aliases)
	return f.build(credentials), hex.EncodeToString(signature.Sum(nil)), aliases, nil
}

// ChangesAccount compares the effective credentials, including same-adapter
// preservation and explicit removal. It never constructs a venue client.
func (m *Manager) ChangesAccount(spec config.ProviderSpec, clearExisting bool) (bool, error) {
	spec = normalizeProviderSpec(spec)
	m.mu.RLock()
	state, ok := m.states[spec.Name]
	if !ok {
		m.mu.RUnlock()
		return false, ErrProviderNotFound
	}
	old := state.spec
	m.mu.RUnlock()
	return m.prepareWallet(&spec, old, !clearExisting)
}

// Use the same credential merge for preview and persistence. The candidate
// is an owned, normalized copy and is never published by the review.
func (m *Manager) prepareWallet(spec *config.ProviderSpec, old config.ProviderSpec, keep bool) (bool, error) {
	wallet := m.registry.wallet(spec.Adapter)
	if err := wallet.normalize(spec.Config); err != nil {
		return false, err
	}
	if keep && old.Adapter == spec.Adapter {
		spec.Config = preserveCredentials(old.Config, spec.Config)
	}
	after, err := wallet.credentials(*spec)
	if err != nil {
		return false, err
	}
	if old.Adapter != spec.Adapter {
		return true, nil
	}
	before, err := wallet.credentials(old)
	if err != nil {
		return false, err
	}
	return !maps.Equal(before, after), nil
}
