package httpserver

import (
	"errors"
	"net/http"

	"github.com/coachpo/meltica/internal/app/control"
	"github.com/coachpo/meltica/internal/app/lambda/runtime"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/app/transfer"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/providerstore"
)

func (s *httpServer) contextService() control.Service {
	return control.Service{Instances: s.manager, Providers: s.providers, Store: s.contextStore, BaselineProviders: s.baseProviders, CheckTransfers: nil}
}

func (s *httpServer) handleContextBackupExport(w http.ResponseWriter, _ *http.Request) {
	if s.manager == nil || s.providers == nil {
		writeError(w, http.StatusServiceUnavailable, "runtime managers unavailable")
		return
	}
	s.control.RLock()
	if s.contextBlocked() {
		s.control.RUnlock()
		s.writeContextUnavailable(w)
		return
	}
	backup := s.contextService().Export()
	s.control.RUnlock()
	writeJSON(w, http.StatusOK, backup)
}

func (s *httpServer) handleContextBackupRestore(w http.ResponseWriter, r *http.Request) {
	if s.manager == nil || s.providers == nil {
		writeError(w, http.StatusServiceUnavailable, "runtime managers unavailable")
		return
	}
	var payload control.Backup
	if err := decodeBody(r, &payload, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	// Check the wire shape before redaction and normalization can turn
	// missing settings into a valid but unintended empty configuration.
	for _, spec := range payload.Providers {
		if spec.Config == nil {
			writeError(w, http.StatusBadRequest, "provider config object required")
			return
		}
	}
	for _, spec := range payload.Lambdas {
		if spec.Strategy.Config == nil {
			writeError(w, http.StatusBadRequest, "strategy.config object required")
			return
		}
	}
	service := s.contextService()
	service.CheckTransfers = func(names []string) error { return s.verifyTransferReview(r, names) }
	if err := service.Restore(r.Context(), payload); err != nil {
		switch {
		case errors.Is(err, transfer.ErrReviewRequired), errors.Is(err, transfer.ErrReviewChanged), errors.Is(err, transfer.ErrReviewUnavailable):
			writeTransferReviewError(w, err)
		case errors.Is(err, contextstore.ErrUnverified):
			s.writeContextUnavailable(w)
		case errors.Is(err, runtime.ErrResume):
			writeJSON(w, http.StatusInternalServerError, map[string]string{
				"status": "error", "error": "context_resume_failed",
				"message": "restore failed; at least one previous instance could not resume, verify stopped instances",
			})
		case errors.Is(err, providerstore.ErrProviderInUse):
			writeError(w, http.StatusConflict, providerstore.ErrProviderInUse.Error())
		case errors.Is(err, provider.ErrStopPending):
			writeError(w, http.StatusConflict, provider.ErrStopPending.Error())
		case errors.Is(err, provider.ErrProviderStarting):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, contextstore.ErrNotApplied), errors.Is(err, provider.ErrPersistence):
			writeJSON(w, http.StatusInternalServerError, map[string]string{
				"status": "error", "error": "context_not_applied", "message": "context persistence failed",
			})
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "restored"})
}
