package testpostgres

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/strategystore"
)

// LostRestoreReceipt withholds confirmation after a real local database
// commit. It never writes a marker or retries the transaction.
type LostRestoreReceipt struct {
	Store    contextstore.Store
	Attempts atomic.Int32
}

// Replace returns the underlying error or an unclassified transport error.
func (s *LostRestoreReceipt) Replace(ctx context.Context, plan contextstore.Replacement) error {
	s.Attempts.Add(1)
	if err := s.Store.Replace(ctx, plan); err != nil {
		return fmt.Errorf("commit fixture context: %w", err)
	}
	return errors.New("receipt-test-detail")
}

// LostStartReceipt returns an unknown outcome after the local database has
// actually committed an activation. There is no failure switch in the gateway.
type LostStartReceipt struct {
	strategystore.Store
	ID string
}

// Save withholds the confirmation for the selected running intent only.
func (s LostStartReceipt) Save(ctx context.Context, snapshot strategystore.Snapshot) error {
	if err := s.Store.Save(ctx, snapshot); err != nil {
		return fmt.Errorf("save fixture instance: %w", err)
	}
	if snapshot.ID == s.ID && snapshot.Running {
		return fmt.Errorf("receipt-test-detail: %w", contextstore.ErrUnverified)
	}
	return nil
}
