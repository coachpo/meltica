package httpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coachpo/meltica/internal/app/transfer"
)

const transferReviewHeader = "X-Meltica-Transfer-Review"

func (a transfersAPI) impact(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	names := q["provider"]
	if err != nil || len(q) != 1 || len(names) == 0 {
		writeError(w, http.StatusBadRequest, "provider names required")
		return
	}
	slices.Sort(names)
	for i, name := range names {
		if name == "" || strings.TrimSpace(name) != name || (i > 0 && name == names[i-1]) {
			writeError(w, http.StatusBadRequest, "distinct provider names required")
			return
		}
	}
	a.server.control.RLock()
	revision := a.server.controlRevision()
	a.server.control.RUnlock()
	rows, err := a.service.Impact(r.Context(), names, revision)
	if err != nil {
		writeTransferReviewError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": names, "transfers": rows})
}

// Called only inside serializeMutations. No transfer can claim a new ID
// between this local read and the provider or context change.
func (s *httpServer) verifyTransferReview(r *http.Request, names []string) error {
	if s.transferReview == nil || len(names) == 0 {
		return nil
	}
	values := r.Header.Values(transferReviewHeader)
	var keys []string
	if len(values) > 1 {
		return transfer.ErrReviewChanged
	}
	if len(values) == 1 {
		keys = strings.Split(values[0], ",")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.transferReview.VerifyImpact(ctx, names, s.controlRevision(), keys); err != nil {
		return fmt.Errorf("transfer review: %w", err)
	}
	return nil
}

func writeTransferReviewError(w http.ResponseWriter, err error) {
	status, code := http.StatusPreconditionFailed, "transfer_review_changed"
	message := transfer.ErrReviewChanged.Error()
	switch {
	case errors.Is(err, transfer.ErrReviewRequired):
		status, code, message = http.StatusPreconditionRequired, "transfer_review_required", transfer.ErrReviewRequired.Error()
	case errors.Is(err, transfer.ErrReviewUnavailable):
		status, code, message = http.StatusServiceUnavailable, "transfer_review_unavailable", transfer.ErrReviewUnavailable.Error()
		// A storage read refusal has no partial effects and must not expire
		// unrelated approvals, unlike an unverified configuration commit.
		markUntouched(w)
	}
	writeJSON(w, status, map[string]string{"status": "error", "error": code, "message": message})
}
