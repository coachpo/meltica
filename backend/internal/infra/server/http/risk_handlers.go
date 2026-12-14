package httpserver

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coachpo/meltica/internal/app/provider"
	execution "github.com/coachpo/meltica/internal/app/spot"

	"github.com/coachpo/meltica/internal/domain/spot"

	"github.com/coachpo/meltica/internal/app/risk"

	"github.com/coachpo/meltica/internal/domain/schema"
)

func (s *httpServer) getRiskLimits(w http.ResponseWriter, _ *http.Request) {
	limits, state := s.manager.RiskSnapshot()
	writeJSON(w, http.StatusOK, map[string]any{"limits": limits, "state": state, "manualControl": s.manualGate})
}

func (s *httpServer) updateRiskLimits(w http.ResponseWriter, r *http.Request) {
	var cfg schema.RiskConfig
	err := decodeBody(r, &cfg, false)
	if err != nil {
		writeDecodeError(w, err)
		return
	}
	_, err = s.manager.ApplyRiskConfig(cfg)
	if err != nil {
		writeDecodeError(w, err)
		return
	}
	limits, state := s.manager.RiskSnapshot()
	writeJSON(w, http.StatusOK, map[string]any{"status": "updated", "limits": limits, "state": state, "manualControl": s.manualGate})
}

func (s *httpServer) halt(w http.ResponseWriter, r *http.Request) {
	if !s.manualGate {
		writeError(w, http.StatusForbidden, "configure gateway authentication before controlling the order gate")
		return
	}
	var input struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeBody(r, &input, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	if !input.Confirm {
		writeError(w, 400, "confirm the halt of new orders")
		return
	}
	state, err := s.manager.HaltOrders()
	writeGate(w, state, err)
}
func (s *httpServer) resume(w http.ResponseWriter, r *http.Request) {
	if !s.manualGate {
		writeError(w, http.StatusForbidden, "configure gateway authentication before controlling the order gate")
		return
	}
	var input struct {
		Confirm  bool   `json:"confirm"`
		Revision string `json:"revision"`
	}
	if err := decodeBody(r, &input, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	if !input.Confirm || input.Revision == "" {
		writeError(w, 400, "confirm the reviewed halt revision")
		return
	}
	if r.Context().Err() != nil {
		writeError(w, http.StatusRequestTimeout, "request canceled")
		return
	}
	if !s.requireReview(w, r) {
		return
	}
	state, err := s.manager.ResumeOrders(input.Revision)
	writeGate(w, state, err)
}
func writeGate(w http.ResponseWriter, state risk.State, err error) {
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, state)
	case errors.Is(err, risk.ErrGateChanged), errors.Is(err, risk.ErrInvalidResume):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusServiceUnavailable, risk.ErrGateStorage.Error())
	}
}

func (s *httpServer) reconcileOrders(w http.ResponseWriter, r *http.Request) {
	if !s.manualGate {
		writeError(w, http.StatusForbidden, "configure gateway authentication before reconciling orders")
		return
	}
	var input struct {
		Provider string `json:"provider"`
		Revision string `json:"revision"`
		Confirm  bool   `json:"confirm"`
	}
	if err := decodeBody(r, &input, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	name := strings.TrimSpace(input.Provider)
	if name == "" || input.Revision == "" || !input.Confirm {
		writeError(w, http.StatusBadRequest, "confirm a provider for reconciliation")
		return
	}
	if s.providers == nil || !s.providers.HasProvider(name) {
		writeError(w, http.StatusNotFound, "provider not found")
		return
	}
	venue, err := s.providers.ReviewedSpot(name, input.Revision)
	if err != nil {
		if errors.Is(err, provider.ErrProviderNotRunning) {
			writeError(w, http.StatusConflict, "running spot provider required")
		} else {
			writeError(w, http.StatusConflict, "gateway state changed; review this action again")
		}
		return
	}
	result, err := s.manager.ReconcileOrders(r.Context(), name, venue)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, struct {
			execution.Result
			Revision string `json:"revision"`
			Checked  int64  `json:"checked"`
		}{Result: result, Revision: input.Revision, Checked: time.Now().UnixMilli()})
	case errors.Is(err, spot.ErrPrivate):
		writeError(w, http.StatusConflict, "running spot provider required")
	case errors.Is(err, spot.ErrAccount):
		writeError(w, http.StatusBadGateway, "account identity unverified")
	default:
		writeError(w, http.StatusServiceUnavailable, "order reconciliation unavailable")
	}
}
