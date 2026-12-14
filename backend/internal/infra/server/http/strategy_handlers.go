package httpserver

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/app/lambda/runtime"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/domain/contextstore"
)

func (s *httpServer) getStrategies(w http.ResponseWriter, _ *http.Request) {
	catalog := s.manager.StrategyCatalog()
	writeJSON(w, http.StatusOK, map[string]any{"strategies": catalog})
}

func (s *httpServer) getStrategy(w http.ResponseWriter, r *http.Request) {
	name := strings.Trim(strings.TrimPrefix(r.URL.Path, strategyDetailPrefix), "/")
	if name == "" {
		writeError(w, http.StatusNotFound, "strategy name required")
		return
	}
	meta, ok := s.manager.StrategyDetail(name)
	if !ok {
		writeError(w, http.StatusNotFound, "strategy not found")
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

func (s *httpServer) canReadSource(r *http.Request) bool {
	return s.accessToken != "" && subtle.ConstantTimeCompare([]byte(bearerToken(r)), []byte(s.accessToken)) == 1
}

// Public catalog metadata is sufficient to identify a publisher and commit.
// Local repository paths and private remote addresses are operator data.
func hideAddresses(module *js.ModuleSummary) {
	module.Origin.RepositoryURL = ""
	for i := range module.Revisions {
		module.Revisions[i].Origin.RepositoryURL = ""
	}
}

func (s *httpServer) listStrategyModules(w http.ResponseWriter, r *http.Request) {
	modules := []js.ModuleSummary{}
	if s.manager != nil {
		modules = s.manager.StrategyModules()
		if !s.canReadSource(r) {
			for i := range modules {
				hideAddresses(&modules[i])
			}
		}
	}
	values := r.URL.Query()
	if values.Has("runningOnly") {
		writeError(w, http.StatusBadRequest, "runningOnly is no longer supported; use /strategies/modules/{selector}/usage")
		return
	}
	filtered, total, offset, limit, err := filterModuleSummaries(modules, values)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	response := map[string]any{
		"modules": filtered,
		"total":   total,
		"offset":  offset,
	}
	if limit >= 0 {
		response["limit"] = limit
	}
	writeJSON(w, http.StatusOK, response)
}

func filterModuleSummaries(modules []js.ModuleSummary, values url.Values) ([]js.ModuleSummary, int, int, int, error) {
	strategyFilter := strings.TrimSpace(values.Get("strategy"))
	hashFilter := strings.TrimSpace(values.Get("hash"))

	limit := -1
	if raw := values.Get("limit"); raw != "" {
		val, err := strconv.Atoi(raw)
		if err != nil || val < 0 {
			return nil, 0, 0, 0, fmt.Errorf("limit must be a non-negative integer")
		}
		limit = val
	}
	offset := 0
	if raw := values.Get("offset"); raw != "" {
		val, err := strconv.Atoi(raw)
		if err != nil || val < 0 {
			return nil, 0, 0, 0, fmt.Errorf("offset must be a non-negative integer")
		}
		offset = val
	}

	filtered := make([]js.ModuleSummary, 0, len(modules))
	for _, module := range modules {
		if strategyFilter != "" && !strings.EqualFold(module.Name, strategyFilter) {
			continue
		}
		if filteredModule, include := applyModuleFilters(module, hashFilter); include {
			filtered = append(filtered, filteredModule)
		}
	}

	total := len(filtered)
	if total == 0 {
		return filtered, 0, offset, limit, nil
	}

	if offset > total {
		offset = total
	}
	end := total
	if limit >= 0 && limit < end-offset {
		end = offset + limit
	}
	paged := filtered[offset:end]
	return paged, total, offset, limit, nil
}

func applyModuleFilters(module js.ModuleSummary, hashFilter string) (js.ModuleSummary, bool) {
	filtered := module
	filtered.Revisions = filterModuleRevisions(module.Revisions, hashFilter)

	if strings.TrimSpace(hashFilter) != "" {
		if len(filtered.Revisions) == 0 {
			var empty js.ModuleSummary
			return empty, false
		}
	}
	return filtered, true
}

func filterModuleRevisions(revisions []js.ModuleRevision, hashFilter string) []js.ModuleRevision {
	if len(revisions) == 0 {
		return nil
	}
	normalized := strings.TrimSpace(hashFilter)
	out := make([]js.ModuleRevision, 0, len(revisions))
	for _, revision := range revisions {
		if normalized != "" && !strings.EqualFold(revision.Hash, normalized) {
			continue
		}
		revCopy := revision
		out = append(out, revCopy)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *httpServer) buildInstanceLinksFromSummary(summary runtime.InstanceSummary) instanceLinks {
	selector := buildUsageSelector(summary.StrategySelector, summary.StrategyIdentifier, summary.StrategyHash)
	return instanceLinks{
		Self:  instanceDetailPrefix + url.PathEscape(summary.ID),
		Usage: buildModuleUsageURL(selector),
	}
}

func (s *httpServer) buildInstanceLinksFromSnapshot(snapshot runtime.InstanceSnapshot) instanceLinks {
	selector := buildUsageSelector(snapshot.Strategy.Selector, snapshot.Strategy.Identifier, snapshot.Strategy.Hash)
	return instanceLinks{
		Self:  instanceDetailPrefix + url.PathEscape(snapshot.ID),
		Usage: buildModuleUsageURL(selector),
	}
}

func buildUsageSelector(selector, identifier, hash string) string {
	name := strings.ToLower(strings.TrimSpace(identifier))
	normalizedHash := strings.TrimSpace(hash)
	if name == "" || normalizedHash == "" {
		return strings.TrimSpace(selector)
	}
	return fmt.Sprintf("%s@%s", name, normalizedHash)
}

func buildModuleUsageURL(selector string) string {
	trimmed := strings.TrimSpace(selector)
	if trimmed == "" {
		return ""
	}
	return strategyModulePrefix + url.PathEscape(trimmed) + strategyUsageSuffix
}

func (s *httpServer) createStrategyModule(w http.ResponseWriter, r *http.Request) {
	s.writeStrategyModule(w, r, "", http.StatusCreated)
}

func (s *httpServer) writeStrategyModule(w http.ResponseWriter, r *http.Request, target string, status int) {
	if s.manager == nil {
		writeError(w, http.StatusServiceUnavailable, "strategy manager unavailable")
		return
	}
	var payload strategyModulePayload
	if err := decodeBody(r, &payload, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	if strings.TrimSpace(payload.Source) == "" {
		writeError(w, http.StatusBadRequest, "source required")
		return
	}
	values := r.URL.Query()
	control := s.controlRevision()
	resolution, err := s.manager.UpsertStrategy(r.Context(), []byte(payload.Source), js.Upload{Target: target, Preview: values.Has("preview"), Review: values.Get("review"), MoveLatest: payload.MoveLatest, MoveTag: payload.MoveTag, ControlRevision: control, Bindings: nil, Verify: func() error {
		if control != s.controlRevision() {
			return errControlChanged
		}
		return nil
	}})
	if err != nil {
		s.writeStrategyModuleError(w, err)
		return
	}
	if !s.canReadSource(r) {
		resolution.Module.Origin.RepositoryURL = ""
	}
	if resolution.Review != nil {
		writeJSON(w, http.StatusOK, map[string]any{"status": "validated", "module": moduleResolutionPayload(resolution), "review": resolution.Review})
		return
	}
	writeJSON(w, status, map[string]any{
		"status": "pending_refresh",
		"module": moduleResolutionPayload(resolution),
	})
}

func (s *httpServer) handleStrategyModule(w http.ResponseWriter, r *http.Request) {
	rawPath := strings.Trim(strings.TrimPrefix(r.URL.Path, strategyModulePrefix), "/")
	if rawPath == "" {
		methodNotAllowed(w, http.MethodGet, http.MethodPut, http.MethodDelete)
		return
	}
	segments := strings.Split(rawPath, "/")
	name := segments[0]
	if name == "" {
		writeError(w, http.StatusNotFound, "module identifier required")
		return
	}
	if len(segments) >= 3 && strings.EqualFold(segments[1], "tags") {
		tag := segments[2]
		if tag == "" {
			writeError(w, http.StatusNotFound, "tag identifier required")
			return
		}
		if len(segments) != 3 {
			writeError(w, http.StatusNotFound, "invalid module tag path")
			return
		}
		switch r.Method {
		case http.MethodPut:
			s.assignStrategyModuleTag(w, r, name, tag)
		case http.MethodDelete:
			if noActionFields(w, r) {
				s.deleteStrategyModuleTag(w, r, name, tag)
			}
		default:
			methodNotAllowed(w, http.MethodPut, http.MethodDelete)
		}
		return
	}
	if len(segments) == 2 {
		switch segments[1] {
		case strings.TrimPrefix(strategySourceSuffix, "/"):
			if r.Method != http.MethodGet {
				methodNotAllowed(w, http.MethodGet)
				return
			}
			s.getStrategyModuleSource(w, r, name)
			return
		case strings.TrimPrefix(strategyUsageSuffix, "/"):
			if r.Method != http.MethodGet {
				methodNotAllowed(w, http.MethodGet)
				return
			}
			s.getStrategyModuleUsage(w, r, name)
			return
		default:
			writeError(w, http.StatusNotFound, "invalid module path")
			return
		}
	}
	if len(segments) != 1 {
		writeError(w, http.StatusNotFound, "invalid module path")
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.getStrategyModule(w, r, name)
	case http.MethodPut:
		s.writeStrategyModule(w, r, name, http.StatusOK)
	case http.MethodDelete:
		if s.requireReview(w, r) && noActionFields(w, r) {
			s.deleteStrategyModule(w, r, name)
		}
	default:
		methodNotAllowed(w, http.MethodGet, http.MethodPut, http.MethodDelete)
	}
}

func (s *httpServer) getStrategyModule(w http.ResponseWriter, r *http.Request, name string) {
	if s.manager == nil {
		writeError(w, http.StatusServiceUnavailable, "strategy manager unavailable")
		return
	}
	summary, err := s.manager.StrategyModule(name)
	if err != nil {
		s.writeStrategyModuleError(w, err)
		return
	}
	if !s.canReadSource(r) {
		hideAddresses(&summary)
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *httpServer) getStrategyModuleUsage(w http.ResponseWriter, r *http.Request, selector string) {
	if s.manager == nil {
		writeError(w, http.StatusServiceUnavailable, "strategy manager unavailable")
		return
	}

	query := r.URL.Query()

	includeStopped := false
	if raw := query.Get("includeStopped"); raw != "" {
		val, err := strconv.ParseBool(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "includeStopped must be a boolean")
			return
		}
		includeStopped = val
	}

	limit := -1
	if raw := query.Get("limit"); raw != "" {
		val, err := strconv.Atoi(raw)
		if err != nil || val < 0 {
			writeError(w, http.StatusBadRequest, "limit must be a non-negative integer")
			return
		}
		limit = val
	}

	offset := 0
	if raw := query.Get("offset"); raw != "" {
		val, err := strconv.Atoi(raw)
		if err != nil || val < 0 {
			writeError(w, http.StatusBadRequest, "offset must be a non-negative integer")
			return
		}
		offset = val
	}

	usage, canonical, instances, err := s.manager.RevisionUsageDetail(selector, includeStopped)
	if err != nil {
		s.writeStrategyModuleError(w, err)
		return
	}

	total := len(instances)
	if offset > total {
		offset = total
	}
	end := total
	if limit >= 0 && limit < end-offset {
		end = offset + limit
	}
	sliced := instances[offset:end]
	responseInstances := make([]instanceSummaryResponse, 0, len(sliced))
	for _, summary := range sliced {
		responseInstances = append(responseInstances, instanceSummaryResponse{
			InstanceSummary: summary,
			Baseline:        s.manager.IsBaseline(summary.ID),
			Links:           s.buildInstanceLinksFromSummary(summary),
		})
	}

	var limitValue any
	if limit >= 0 {
		limitValue = limit
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"selector":  canonical,
		"strategy":  usage.Strategy,
		"hash":      usage.Hash,
		"usage":     usage,
		"instances": responseInstances,
		"total":     total,
		"offset":    offset,
		"limit":     limitValue,
	})
}

func (s *httpServer) exportStrategyRegistry(w http.ResponseWriter, r *http.Request) {
	if s.manager == nil {
		writeError(w, http.StatusServiceUnavailable, "strategy manager unavailable")
		return
	}
	registry, usage, err := s.manager.RegistryExport()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	revision := registry.Revision()
	private := s.canReadSource(r)
	for name, entry := range registry {
		if len(entry.Hashes) == 0 {
			delete(registry, name)
			continue
		}
		if !private {
			if entry.Owner != nil {
				entry.Owner.RepositoryURL = ""
			}
			for hash, location := range entry.Hashes {
				location.Origin.RepositoryURL = ""
				entry.Hashes[hash] = location
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"registry": registry, "registryRevision": revision,
		"usage": usage,
	})
}

func (s *httpServer) registryGuard(r *http.Request) func() error {
	reviewed := r.Header.Get(revisionHeader)
	return func() error {
		if s.controlRevision() != reviewed || s.contextBlocked() {
			return errControlChanged
		}
		return r.Context().Err()
	}
}

func (s *httpServer) deleteStrategyModule(w http.ResponseWriter, r *http.Request, name string) {
	if s.manager == nil {
		writeError(w, http.StatusServiceUnavailable, "strategy manager unavailable")
		return
	}
	if err := s.manager.RemoveStrategy(name, s.registryGuard(r)); err != nil {
		s.writeStrategyModuleError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *httpServer) assignStrategyModuleTag(w http.ResponseWriter, r *http.Request, name, tag string) {
	if s.manager == nil {
		writeError(w, http.StatusServiceUnavailable, "strategy manager unavailable")
		return
	}
	var payload strategyTagPayload
	if err := decodeBody(r, &payload, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	hash := strings.TrimSpace(payload.Hash)
	if hash == "" {
		writeError(w, http.StatusBadRequest, "hash required")
		return
	}
	refresh := true
	if payload.Refresh != nil {
		refresh = *payload.Refresh
	}
	if !s.requireReview(w, r) {
		return
	}
	if refresh && payload.RegistryRevision == "" {
		writeError(w, http.StatusPreconditionRequired, "review the registry before refreshing")
		return
	}
	previous, err := s.manager.AssignStrategyTag(r.Context(), name, tag, hash, refresh, js.TagReview{RegistryRevision: payload.RegistryRevision, Verify: s.registryGuard(r)})
	if errors.Is(err, js.ErrRegistryChanged) && !errors.Is(err, runtime.ErrTagAssigned) {
		writeError(w, http.StatusPreconditionFailed, js.ErrRegistryChanged.Error())
		return
	}
	if err != nil {
		s.writeStrategyModuleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "tag_assigned",
		"strategy":     name,
		"tag":          tag,
		"hash":         hash,
		"previousHash": previous,
		"refresh":      refresh,
	})
}

func (s *httpServer) deleteStrategyModuleTag(w http.ResponseWriter, r *http.Request, name, tag string) {
	if s.manager == nil {
		writeError(w, http.StatusServiceUnavailable, "strategy manager unavailable")
		return
	}
	allowOrphan := r.URL.Query().Get("allowOrphan") == "true"
	if !s.requireReview(w, r) {
		return
	}
	hash, err := s.manager.DeleteStrategyTag(name, tag, allowOrphan, s.registryGuard(r))
	if err != nil {
		s.writeStrategyModuleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":      "tag_deleted",
		"strategy":    name,
		"tag":         tag,
		"hash":        hash,
		"allowOrphan": allowOrphan,
	})
}

func (s *httpServer) getStrategyModuleSource(w http.ResponseWriter, r *http.Request, name string) {
	if s.manager == nil {
		writeError(w, http.StatusServiceUnavailable, "strategy manager unavailable")
		return
	}
	source, err := s.manager.StrategySource(name, s.canReadSource(r))
	if errors.Is(err, js.ErrSourceRestricted) {
		if s.accessToken == "" {
			writeError(w, http.StatusForbidden, "configure gateway authentication before viewing Git source")
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="meltica-control-plane"`)
		writeError(w, http.StatusUnauthorized, "missing or invalid bearer token")
		return
	}
	if err != nil {
		if errors.Is(err, js.ErrModuleNotFound) {
			writeError(w, http.StatusNotFound, js.ErrModuleNotFound.Error())
		} else {
			writeError(w, 500, "strategy source unavailable")
		}
		return
	}
	// The operator reads the original bytes. Browsers must never treat an
	// uploaded strategy as an executable script from the gateway origin.
	serveScript(w, r, source)
}

func (s *httpServer) refreshStrategies(w http.ResponseWriter, r *http.Request) {
	if s.manager == nil {
		writeError(w, http.StatusServiceUnavailable, "strategy manager unavailable")
		return
	}
	var payload strategyRefreshPayload
	if err := decodeBody(r, &payload, true); err != nil {
		writeDecodeError(w, err)
		return
	}

	if payload.RegistryRevision == "" {
		writeError(w, http.StatusPreconditionRequired, "review the registry before refreshing")
		return
	}
	status := "partial_refresh"
	if len(payload.Hashes) == 0 && len(payload.Strategies) == 0 {
		status = "refreshed"
	}

	results, err := s.manager.RefreshJavaScriptStrategiesWithTargets(r.Context(), runtime.RefreshTargets{
		Verify:           s.registryGuard(r),
		RegistryRevision: payload.RegistryRevision,
		Hashes:           payload.Hashes,
		Strategies:       payload.Strategies,
	})
	if errors.Is(err, js.ErrRegistryChanged) {
		// The loader rejected this direct refresh before publishing anything.
		writeError(w, http.StatusPreconditionFailed, err.Error())
		return
	}
	if err != nil {
		s.writeStrategyModuleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  status,
		"results": results,
	})
}

func moduleResolutionPayload(res js.ModuleResolution) map[string]any {
	if res.Name == "" && res.Hash == "" {
		return nil
	}
	payload := map[string]any{
		"name": res.Name,
		"hash": res.Hash,
		"tag":  res.Tag,
	}
	if res.Alias != "" {
		payload["alias"] = res.Alias
	}
	if res.Module != nil {
		payload["file"] = res.Module.Filename
		payload["path"] = res.Module.Path
		payload["origin"] = res.Module.Origin
		payload["contract"] = res.Module.Contract
	}
	return payload
}

func (s *httpServer) writeStrategyModuleError(w http.ResponseWriter, err error) {
	tag := errors.Is(err, runtime.ErrTagAssigned)
	var partial *runtime.IncompleteRefreshError
	if errors.As(err, &partial) {
		message := "Catalog reloaded. Check the listed instances before a new review."
		if tag {
			message = "Tag assigned. Catalog reloaded. Check the listed instances before a new review."
		}
		details := map[string]any{"tagAssigned": tag, "results": partial.Results, "issues": partial.Issues}
		if state := s.contextStatus(); state.State != contextReady {
			details["context"] = state
		}
		writeJSON(w, http.StatusConflict, map[string]any{
			"status": "error", "error": "refresh_incomplete", "message": message,
			"details": details,
		})
		return
	}
	if tag && !errors.Is(err, js.ErrRegistryChanged) {
		writeError(w, http.StatusConflict, "tag was assigned but the catalog could not be reloaded; check the registry and instance pins")
		return
	}
	var cleanup *js.RevisionCleanupError
	if errors.As(err, &cleanup) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"status": "error", "error": "revision_cleanup_incomplete",
			"message": "Removed from registry. Verify the listed local files. Do not repeat the deletion.",
			"details": map[string]any{"selector": cleanup.Selector, "remainingHashes": cleanup.RemainingHashes},
		})
		return
	}
	var pinned *runtime.PinnedRevisionError
	if errors.As(err, &pinned) {
		usage := map[string]any{"count": len(pinned.Instances), "instances": pinned.Instances}
		if pinned.Hash != "" {
			usage["hash"] = pinned.Hash
		}
		writeJSON(w, http.StatusConflict, map[string]any{
			"status": "error", "error": "strategy_revision_in_use", "message": pinned.Error(),
			"details": map[string]any{"selector": pinned.Selector, "usage": usage},
		})
		return
	}
	if diagErr, ok := js.AsDiagnosticError(err); ok {
		diagnostics := diagErr.Diagnostics()
		payload := map[string]any{
			"status":  "error",
			"error":   "strategy_validation_failed",
			"message": diagErr.Error(),
		}
		if len(diagnostics) > 0 {
			payload["diagnostics"] = diagnostics
		}
		if payload["message"] == "" {
			payload["message"] = "strategy validation failed"
		}
		writeJSON(w, http.StatusUnprocessableEntity, payload)
		return
	}
	switch {
	case errors.Is(err, errControlChanged):
		writeError(w, http.StatusPreconditionFailed, errControlChanged.Error())
	case errors.Is(err, contextstore.ErrUnverified):
		writeError(w, 503, "source update unconfirmed; verify the sources and registry before retrying")
	case errors.Is(err, js.ErrRegistryChanged):
		// A tag update committed before its optional refresh. This is
		// not a failed precondition: invalidate all outstanding reviews.
		writeError(w, http.StatusConflict, "tag was assigned but the registry changed; inspect instance pins before refreshing again")
	case errors.Is(err, js.ErrStaleReview):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, provider.ErrPersistence), errors.Is(err, runtime.ErrPersistence):
		s.writeManagerError(w, err)
	case errors.Is(err, js.ErrModuleNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	default:
		writeError(w, http.StatusBadRequest, err.Error())
	}
}
