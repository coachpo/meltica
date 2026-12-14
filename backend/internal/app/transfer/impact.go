package transfer

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	json "github.com/goccy/go-json"

	"github.com/coachpo/meltica/internal/domain/funds"
)

var (
	// ErrReviewUnavailable means no connection change was attempted.
	ErrReviewUnavailable = errors.New("cannot verify unresolved transfers; restore journal access and review again")
	// ErrReviewChanged requires an explicit review of newly affected requests.
	ErrReviewChanged = errors.New("unresolved transfers changed; review this action again")
	// ErrReviewRequired means an affected open request was never acknowledged.
	ErrReviewRequired = errors.New("review unresolved transfers before changing this connection")
)

// Hold identifies the original connection needed to check an unresolved
// debit. ReviewKey acknowledges this row only; it cannot move funds.
type Hold struct {
	funds.Intent
	ID        string `json:"id"`
	Venue     string `json:"venue"`
	Account   string `json:"account"`
	State     string `json:"state"`
	ReviewKey string `json:"reviewKey"`
}

// Impact reads the full set of open requests on these exact aliases, never
// other aliases sharing their wallet, and never an external account.
func (s *Service) Impact(ctx context.Context, names []string, revision string) ([]Hold, error) {
	rows, err := s.journal.Unresolved(ctx, names)
	if err != nil {
		return nil, ErrReviewUnavailable
	}
	holds := make([]Hold, 0, len(rows))
	for _, r := range rows {
		// A preview already discloses its future request ID. An operator must
		// have read the record after the claim, not just guessed its ID.
		mac := hmac.New(sha256.New, s.key[:])
		_ = json.NewEncoder(mac).Encode([]string{"connection-review", revision, r.Provider, r.ID, r.Claim})
		holds = append(holds, Hold{Intent: r.Intent, ID: r.ID, Venue: r.Venue, Account: r.Account, State: r.State, ReviewKey: hex.EncodeToString(mac.Sum(nil))})
	}
	return holds, nil
}

// VerifyImpact runs under the control writer before the first side effect.
// It cannot take a wallet lane: a transfer holding that lane may be waiting
// for the control reader. An old hold clearing is not a new exposure.
func (s *Service) VerifyImpact(ctx context.Context, names []string, revision string, keys []string) error {
	rows, err := s.Impact(ctx, names, revision)
	if err != nil {
		return err
	}
	if len(rows) > 0 && len(keys) == 0 {
		return ErrReviewRequired
	}
	reviewed := make(map[string]bool, len(keys))
	for _, key := range keys {
		reviewed[key] = true
	}
	for _, row := range rows {
		if !reviewed[row.ReviewKey] {
			return ErrReviewChanged
		}
	}
	return nil
}
