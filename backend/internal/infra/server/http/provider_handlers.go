package httpserver

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/providerstore"

	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/infra/config"
)

type providerSummaryResponse struct {
	provider.RuntimeMetadata
	Baseline bool `json:"baseline"`
}
type providerDetailResponse struct {
	provider.RuntimeDetail
	Baseline bool `json:"baseline"`
}

func (s *httpServer) configuredProvider(name string) bool {
	_, configured := s.baseProviders[config.ResourceKey(name)]
	return configured
}

func (s *httpServer) providerResponse(detail provider.RuntimeDetail) providerDetailResponse {
	detail.DependentInstances = s.instancesUsingProvider(detail.Name)
	detail.DependentInstanceCount = len(detail.DependentInstances)
	return providerDetailResponse{RuntimeDetail: detail, Baseline: s.configuredProvider(detail.Name)}
}

func (s *httpServer) writeProviderReceipt(w http.ResponseWriter, code int, detail provider.RuntimeDetail) {
	if code == http.StatusAccepted {
		w.Header().Set("Location", providerDetailPrefix+url.PathEscape(detail.Name))
	}
	writeJSON(w, code, s.providerResponse(detail))
}

func (s *httpServer) listProviders(w http.ResponseWriter, _ *http.Request) {
	if s.providers == nil {
		writeJSON(w, http.StatusOK, map[string]any{"providers": []provider.RuntimeMetadata{}})
		return
	}
	s.control.RLock()
	metadata := s.providers.ProviderMetadataSnapshot()
	usage := s.providerUsage()
	s.control.RUnlock()
	responses := make([]providerSummaryResponse, len(metadata))
	for i := range metadata {
		nameKey := metadata[i].Name
		if dependents, ok := usage[nameKey]; ok {
			metadata[i].DependentInstances = slices.Clone(dependents)
			metadata[i].DependentInstanceCount = len(dependents)
		} else {
			metadata[i].DependentInstances = []string{}
			metadata[i].DependentInstanceCount = 0
		}
		responses[i] = providerSummaryResponse{RuntimeMetadata: metadata[i], Baseline: s.configuredProvider(nameKey)}
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": responses})
}

func (s *httpServer) beginProviderCommit() (func(), error) {
	s.control.Lock()
	if s.contextBlocked() {
		s.control.Unlock()
		return nil, contextstore.ErrUnverified
	}
	return s.control.Unlock, nil
}

func (s *httpServer) createProvider(w http.ResponseWriter, r *http.Request) {
	if s.providers == nil {
		writeError(w, http.StatusServiceUnavailable, "provider manager unavailable")
		return
	}
	payload, err := decodeProviderPayload(r)
	if err != nil {
		writeDecodeError(w, err)
		return
	}
	payload.Name = strings.TrimSpace(payload.Name)
	if payload.Name == "" {
		writeError(w, http.StatusBadRequest, "name required")
		return
	}
	spec, enabled, err := buildProviderSpecFromPayload(payload)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.providers.Registry().HasAdapter(spec.Adapter) {
		writeError(w, http.StatusBadRequest, "unknown provider adapter")
		return
	}
	detail, err := s.providers.Create(r.Context(), spec, false)
	if err != nil {
		s.writeProviderError(w, err)
		return
	}
	s.finishProviderSave(w, detail, enabled, http.StatusAccepted)
}

func (s *httpServer) writeProviderDetail(w http.ResponseWriter, name string) {
	if name == "" {
		writeError(w, http.StatusNotFound, "provider name required")
		return
	}
	if s.providers == nil {
		writeError(w, http.StatusNotFound, "provider not found")
		return
	}
	s.control.RLock()
	meta, ok := s.providers.ProviderMetadataFor(name)
	if !ok {
		s.control.RUnlock()
		writeError(w, http.StatusNotFound, "provider not found")
		return
	}
	response := s.providerResponse(meta)
	s.control.RUnlock()
	writeJSON(w, http.StatusOK, response)
}

func (s *httpServer) handleProvider(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, providerDetailPrefix), "/")
	if rest == "" {
		writeError(w, http.StatusNotFound, "provider name required")
		return
	}

	name, action, hasAction := strings.Cut(rest, "/")
	name = strings.TrimSpace(name)
	if name == "" {
		writeError(w, http.StatusNotFound, "provider name required")
		return
	}

	if !hasAction {
		s.handleProviderResource(w, r, name)
		return
	}

	action = strings.TrimSpace(action)
	s.handleProviderAction(w, r, name, action)
}

func (s *httpServer) handleProviderResource(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method == http.MethodDelete && !noActionFields(w, r) {
		return
	}
	if (r.Method == http.MethodDelete || r.Method == http.MethodPut) && s.configuredProvider(name) {
		writeError(w, http.StatusConflict, "provider is managed by the gateway configuration; change the configuration and restart")
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.writeProviderDetail(w, name)
	case http.MethodPut:
		if s.providers == nil {
			writeError(w, http.StatusServiceUnavailable, "provider manager unavailable")
			return
		}
		payload, err := decodeProviderPayload(r)
		if err != nil {
			writeDecodeError(w, err)
			return
		}
		if strings.TrimSpace(payload.Name) == "" {
			payload.Name = name
		} else if strings.TrimSpace(payload.Name) != name {
			writeError(w, http.StatusBadRequest, "provider name mismatch")
			return
		}
		spec, enabled, err := buildProviderSpecFromPayload(payload)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if !s.providers.Registry().HasAdapter(spec.Adapter) {
			writeError(w, http.StatusBadRequest, "unknown provider adapter")
			return
		}
		if !s.providers.HasProvider(name) {
			writeError(w, http.StatusNotFound, "provider not found")
			return
		}
		for _, id := range s.instancesUsingProvider(name) {
			if current, ok := s.manager.Instance(id); ok && current.Running {
				writeError(w, http.StatusConflict, "stop dependent instance "+id+" before editing this provider")
				return
			}
		}
		changed, err := s.providers.ChangesAccount(spec, payload.ClearCredentials)
		if err != nil {
			s.writeProviderError(w, err)
			return
		}
		if changed {
			if err := s.verifyTransferReview(r, []string{name}); err != nil {
				writeTransferReviewError(w, err)
				return
			}
		}
		// A failed unsubscribe can outlive a stopped VM. Finish that cleanup
		// before discarding the provider's subscription manager.
		if stops := s.stopProviderDependents(name); stops.err != nil {
			s.writeProviderProgress(w, name, "dependents", stops.attempted, stops.err)
			return
		}
		var detail provider.RuntimeDetail
		if payload.ClearCredentials {
			detail, err = s.providers.Update(r.Context(), spec, false)
		} else {
			detail, err = s.providers.UpdateSettings(r.Context(), spec)
		}
		if err != nil {
			s.writeProviderError(w, err)
			return
		}
		s.finishProviderSave(w, detail, enabled, http.StatusOK)
	case http.MethodDelete:
		if s.providers == nil {
			writeError(w, http.StatusServiceUnavailable, "provider manager unavailable")
			return
		}
		dependents := s.instancesUsingProvider(name)
		if len(dependents) > 0 {
			writeError(w, http.StatusConflict, fmt.Sprintf("provider %s is in use by instances: %s", name, strings.Join(dependents, ", ")))
			return
		}
		if !s.providers.HasProvider(name) {
			writeError(w, http.StatusNotFound, "provider not found")
			return
		}
		if err := s.verifyTransferReview(r, []string{name}); err != nil {
			writeTransferReviewError(w, err)
			return
		}
		if err := s.providers.Remove(name); err != nil {
			s.writeProviderError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "removed", "name": name})
	default:
		methodNotAllowed(w, http.MethodDelete, http.MethodGet, http.MethodPut)
	}
}

func (s *httpServer) handleProviderAction(w http.ResponseWriter, r *http.Request, name, action string) {
	switch action {
	case "start":
		if !lifecyclePost(w, r) {
			return
		}
		if s.providers == nil {
			writeError(w, http.StatusServiceUnavailable, "provider manager unavailable")
			return
		}
		detail, err := s.providers.StartProviderAsync(name, s.beginProviderCommit)
		if err != nil {
			s.writeProviderError(w, err)
			return
		}
		s.writeProviderReceipt(w, http.StatusAccepted, detail)
	case "stop":
		if !lifecyclePost(w, r) {
			return
		}
		if s.providers == nil {
			writeError(w, http.StatusServiceUnavailable, "provider manager unavailable")
			return
		}
		if !s.providers.HasProvider(name) {
			writeError(w, http.StatusNotFound, "provider not found")
			return
		}
		stops := s.stopProviderDependents(name)
		if stops.blocked {
			s.writeProviderProgress(w, name, "dependents", stops.attempted, stops.err)
			return
		}
		detail, err := s.providers.StopProvider(name)
		if stops.err != nil || errors.Is(err, provider.ErrPersistence) || errors.Is(err, contextstore.ErrUnverified) {
			s.writeProviderProgress(w, name, "disconnect", stops.attempted, errors.Join(stops.err, err))
			return
		}
		if err != nil {
			s.writeProviderError(w, err)
			return
		}
		s.writeProviderReceipt(w, http.StatusOK, detail)
	case providerBalancesSuffix:
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		s.handleProviderBalances(w, r, name)
	default:
		writeError(w, http.StatusNotFound, "unsupported action")
	}
}

func (s *httpServer) listAdapters(w http.ResponseWriter, _ *http.Request) {
	if s.providers == nil {
		writeJSON(w, http.StatusOK, map[string]any{"adapters": []provider.AdapterMetadata{}})
		return
	}
	reg := s.providers.Registry()
	if reg == nil {
		writeJSON(w, http.StatusOK, map[string]any{"adapters": []provider.AdapterMetadata{}})
		return
	}
	metadata := reg.AdapterMetadataSnapshot()
	writeJSON(w, http.StatusOK, map[string]any{"adapters": metadata})
}

func (s *httpServer) getAdapter(w http.ResponseWriter, r *http.Request) {
	identifier := strings.Trim(strings.TrimPrefix(r.URL.Path, adapterDetailPrefix), "/")
	if identifier == "" {
		writeError(w, http.StatusNotFound, "adapter identifier required")
		return
	}
	if s.providers == nil {
		writeError(w, http.StatusNotFound, "adapter not found")
		return
	}
	reg := s.providers.Registry()
	if reg == nil {
		writeError(w, http.StatusNotFound, "adapter not found")
		return
	}
	meta, ok := reg.AdapterMetadata(identifier)
	if !ok {
		writeError(w, http.StatusNotFound, "adapter not found")
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

func (s *httpServer) writeProviderError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, contextstore.ErrUnverified):
		s.writeContextUnavailable(w)
	case errors.Is(err, providerstore.ErrProviderInUse):
		writeError(w, http.StatusConflict, providerstore.ErrProviderInUse.Error())
	case errors.Is(err, provider.ErrPersistence):
		writeError(w, http.StatusInternalServerError, "provider persistence failed")
	case errors.Is(err, provider.ErrProviderExists):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, provider.ErrProviderNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, provider.ErrStopPending):
		writeError(w, http.StatusConflict, provider.ErrStopPending.Error())
	case errors.Is(err, provider.ErrProviderRunning):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, provider.ErrProviderStarting):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, provider.ErrProviderNotRunning):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusBadRequest, err.Error())
	}
}

func (s *httpServer) handleProviderBalances(w http.ResponseWriter, r *http.Request, name string) {
	if s.orderStore == nil {
		writeError(w, http.StatusServiceUnavailable, "order store unavailable")
		return
	}
	values := r.URL.Query()
	limit, err := parseLimitParam(values.Get("limit"), defaultBalancesLimit)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	asset := strings.TrimSpace(values.Get("asset"))
	records, err := s.orderStore.ListBalances(r.Context(), orderstore.BalanceQuery{
		Provider: strings.TrimSpace(name),
		Asset:    asset,
		Limit:    limit,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	response := map[string]any{
		"balances": records,
		"count":    len(records),
	}
	writeJSON(w, http.StatusOK, response)
}

func decodeProviderPayload(r *http.Request) (providerPayload, error) {
	var payload providerPayload
	err := decodeBody(r, &payload, false)
	if err == nil && payload.Adapter.Config == nil {
		err = fmt.Errorf("adapter.config object required")
	}
	return payload, err
}

func buildProviderSpecFromPayload(payload providerPayload) (config.ProviderSpec, bool, error) {
	enabled := true
	if payload.Enabled != nil {
		enabled = *payload.Enabled
	}

	name := strings.TrimSpace(payload.Name)
	if name == "" {
		return config.ProviderSpec{}, false, fmt.Errorf("name required")
	}

	identifier := strings.TrimSpace(payload.Adapter.Identifier)
	if identifier == "" {
		return config.ProviderSpec{}, false, fmt.Errorf("adapter.identifier required")
	}

	adapterConfig := map[string]any{
		"identifier": identifier,
	}
	cleanConfig := sanitizeAdapterConfig(payload.Adapter.Config)
	if len(cleanConfig) > 0 {
		adapterConfig["config"] = cleanConfig
	}

	specs, err := config.BuildProviderSpecs(map[config.Provider]map[string]any{
		config.Provider(name): {
			"adapter": adapterConfig,
		},
	})
	if err != nil {
		return config.ProviderSpec{}, false, fmt.Errorf("build provider spec: %w", err)
	}
	if len(specs) == 0 {
		return config.ProviderSpec{}, false, fmt.Errorf("provider spec not generated")
	}
	return specs[0], enabled, nil
}

func sanitizeAdapterConfig(input map[string]any) map[string]any {
	if len(input) == 0 {
		return nil
	}
	clean := make(map[string]any, len(input))
	for key, value := range input {
		if key == "" {
			continue
		}
		if sanitized, ok := sanitizeConfigValue(value); ok {
			clean[key] = sanitized
		}
	}
	if len(clean) == 0 {
		return nil
	}
	return clean
}

func sanitizeConfigValue(value any) (any, bool) {
	switch v := value.(type) {
	case nil:
		return nil, false
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return nil, false
		}
		return trimmed, true
	case []any:
		clean, ok := sanitizeConfigSlice(v)
		if !ok {
			return nil, false
		}
		return clean, true
	case map[string]any:
		clean := sanitizeAdapterConfig(v)
		if len(clean) == 0 {
			return nil, false
		}
		return clean, true
	default:
		return v, true
	}
}

func sanitizeConfigSlice(values []any) ([]any, bool) {
	if len(values) == 0 {
		return nil, false
	}
	clean := make([]any, 0, len(values))
	for _, elem := range values {
		if sanitized, ok := sanitizeConfigValue(elem); ok {
			clean = append(clean, sanitized)
		}
	}
	if len(clean) == 0 {
		return nil, false
	}
	return clean, true
}

func (s *httpServer) providerUsage() map[string][]string {
	usage := make(map[string][]string)
	if s.manager == nil {
		return usage
	}
	for _, summary := range s.manager.Instances() {
		for _, name := range summary.Providers {
			usage[name] = append(usage[name], summary.ID)
		}
	}
	return usage
}

func (s *httpServer) instancesUsingProvider(name string) []string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return []string{}
	}
	usage := s.providerUsage()
	list := usage[trimmed]
	if len(list) == 0 {
		return []string{}
	}
	return slices.Clone(list)
}
