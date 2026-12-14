package httpserver

import (
	"errors"
	"net/http"
	"slices"

	"github.com/coachpo/meltica/internal/app/lambda/runtime"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/domain/contextstore"
)

// A stop can drain a VM even when updating its restart intent fails. The
// order of attempts is the sorted instance inventory used by the review.
type dependentStops struct {
	attempted int
	blocked   bool
	err       error
}

func (s *httpServer) stopProviderDependents(name string) dependentStops {
	var stops dependentStops
	for _, id := range s.instancesUsingProvider(name) {
		stops.attempted++
		err := s.manager.Stop(id)
		if err == nil || errors.Is(err, runtime.ErrInstanceNotRunning) {
			continue
		}
		stops.err = errors.Join(stops.err, err)
		// Draining after an unknown durable stop remains allowed. A subsequent
		// definite failure blocks the disconnect but must not hide that freeze.
		if !errors.Is(err, contextstore.ErrUnverified) {
			stops.blocked = true
			break
		}
	}
	return stops
}

type dependentProgress struct {
	ID          string `json:"id"`
	OriginID    string `json:"originId"`
	Attempted   bool   `json:"attempted"`
	Running     bool   `json:"running"`
	PendingStop bool   `json:"pendingStop"`
}

type providerChange struct {
	Stage       string              `json:"stage"`
	Name        string              `json:"name"`
	Identifier  string              `json:"identifier"`
	Revision    string              `json:"revision"`
	Status      provider.Status     `json:"status"`
	PendingStop bool                `json:"pendingStop"`
	Dependents  []dependentProgress `json:"dependents"`
}

// Called under the control write lock after a confirmed settings write
// or a stop attempt. Report local effects, not a guess about a lost commit.
// No settings, startup diagnostics or raw persistence errors leave here.
func (s *httpServer) writeProviderProgress(w http.ResponseWriter, name, stage string, attempted int, cause error) {
	current, _ := s.providers.ProviderMetadataFor(name)
	item := providerChange{
		Stage: stage, Name: name, Identifier: current.Identifier, Revision: current.Revision,
		Status: current.Status, PendingStop: current.PendingStop, Dependents: []dependentProgress{},
	}
	if stage != "startup" && s.manager != nil {
		for _, instance := range s.manager.Instances() {
			if slices.Contains(instance.Providers, name) {
				item.Dependents = append(item.Dependents, dependentProgress{
					ID: instance.ID, OriginID: instance.OriginID, Attempted: len(item.Dependents) < attempted,
					Running: instance.Running, PendingStop: instance.PendingStop,
				})
			}
		}
	}
	state := s.contextStatus()
	status, code, message := http.StatusConflict, "provider_stop_incomplete", "stop incomplete; check the provider and dependent instances"
	if stage == "startup" {
		code, message = "provider_start_incomplete", "provider settings saved; startup not accepted"
	}
	if errors.Is(cause, contextstore.ErrUnverified) {
		status = http.StatusServiceUnavailable
		code, message = state.failure()
	}
	details := struct {
		contextStatus
		Change providerChange `json:"providerChange"`
	}{contextStatus: state, Change: item}
	writeJSON(w, status, map[string]any{"status": "error", "error": code, "message": message, "details": details})
}

// The settings transaction has already completed. Do not retry it or
// turn a rejected startup into an apparent failure of the original save.
func (s *httpServer) finishProviderSave(w http.ResponseWriter, detail provider.RuntimeDetail, enabled bool, code int) {
	if enabled {
		started, err := s.providers.StartProviderAsync(detail.Name, s.beginProviderCommit)
		if err != nil {
			s.writeProviderProgress(w, detail.Name, "startup", 0, err)
			return
		}
		detail = started
	}
	s.writeProviderReceipt(w, code, detail)
}
