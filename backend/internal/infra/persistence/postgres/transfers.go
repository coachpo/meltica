package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres/sqlc"
	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TransferStore journals manual internal transfers independently of orders.
type TransferStore struct {
	q    *sqlc.Queries
	pool *pgxpool.Pool
}

// NewTransferStore creates the durable transfer journal.
func NewTransferStore(pool *pgxpool.Pool) *TransferStore {
	return &TransferStore{q: sqlc.New(pool), pool: pool}
}

// ClaimWithWriter reserves the ID before contacting a transfer endpoint. A lost
// commit acknowledgement cannot authorize sending the same request again.
func (s *TransferStore) ClaimWithWriter(ctx context.Context, r funds.Record, verify func(context.Context) error) (bool, error) {
	terms, err := json.Marshal(r.Terms)
	if err != nil {
		return false, fmt.Errorf("encode transfer: %w", err)
	}
	var n int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		acquired, err := q.TryTransferClaim(ctx, r.Provider)
		if err != nil {
			return fmt.Errorf("check transfer alias: %w", err)
		}
		if !acquired {
			return funds.ErrStorage
		}
		// A prior gateway can still reach the ordinary pool even after the
		// replacement has verified an empty set on the same connection.
		if err := verify(ctx); err != nil {
			return fmt.Errorf("verify transfer writer: %w", err)
		}
		affected, err := q.ClaimTransfer(ctx, sqlc.ClaimTransferParams{ID: r.ID, Terms: terms, OwnerKey: r.Owner, ClaimHash: r.Claim, RequestedMs: r.Requested})
		if err != nil {
			return fmt.Errorf("insert transfer: %w", err)
		}
		n = affected
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("claim transfer: %w", err)
	}
	return n == 1, nil
}

func decodeRecord(row sqlc.InternalTransfer) (funds.Record, error) {
	var r funds.Record
	if err := json.Unmarshal(row.Terms, &r.Terms); err != nil {
		return r, fmt.Errorf("read transfer instruction: %w", err)
	}
	if row.RequestID.String() != r.ID {
		return r, fmt.Errorf("transfer identity mismatch")
	}
	r.Owner, r.Claim, r.Version = row.OwnerKey, row.ClaimHash, row.Version
	r.Requested, r.Updated = row.RequestedMs, row.UpdatedMs
	r.State, r.VenueID, r.Code = row.State, row.VenueID, row.Code
	return r, nil
}

// Get loads one transfer including its private owner binding.
func (s *TransferStore) Get(ctx context.Context, id string) (funds.Record, error) {
	row, err := s.q.TransferByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return funds.Record{}, funds.ErrMissing
	}
	if err != nil {
		return funds.Record{}, fmt.Errorf("get transfer: %w", err)
	}
	return decodeRecord(row)
}

// Update never overwrites a terminal state or a different venue identifier.
func (s *TransferStore) Update(ctx context.Context, r funds.Record) (bool, error) {
	n, err := s.q.UpdateTransfer(ctx, sqlc.UpdateTransferParams{ID: r.ID, Version: r.Version, UpdatedMs: r.Updated, State: r.State, VenueID: r.VenueID, Code: r.Code})
	if err != nil {
		return false, fmt.Errorf("update transfer: %w", err)
	}
	return n == 1, nil
}

// List retrieves the latest attempts, whether or not a provider still exists.
func (s *TransferStore) List(ctx context.Context, filter funds.Filter) ([]funds.Record, error) {
	rows, err := s.q.Transfers(ctx, sqlc.TransfersParams{Provider: filter.Provider, Status: filter.State, QueryText: filter.Query, PageOffset: filter.Offset, PageSize: filter.Limit})
	if err != nil {
		return nil, fmt.Errorf("list transfers: %w", err)
	}
	return decodeTransfers(rows)
}

// Unresolved is a complete, unpaginated review of the affected aliases.
// A previous INSERT may still be committing after a lost reply. Take the
// barrier first, then a new READ COMMITTED statement snapshot. Never wait
// behind a claim while a configuration write owns the control lock.
func (s *TransferStore) Unresolved(ctx context.Context, names []string) ([]funds.Record, error) {
	var options pgx.TxOptions
	options.IsoLevel = pgx.ReadCommitted
	var rows []sqlc.InternalTransfer
	err := pgx.BeginTxFunc(ctx, s.pool, options, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		acquired, err := q.TryTransferReview(ctx, names)
		if err != nil {
			return fmt.Errorf("check transfer barrier: %w", err)
		}
		if !acquired {
			return funds.ErrStorage
		}
		items, err := q.UnresolvedTransfers(ctx, names)
		if err != nil {
			return fmt.Errorf("inspect transfer holds: %w", err)
		}
		rows = items
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read transfer impact: %w", err)
	}
	return decodeTransfers(rows)
}

func decodeTransfers(rows []sqlc.InternalTransfer) ([]funds.Record, error) {
	items := make([]funds.Record, 0, len(rows))
	for _, row := range rows {
		r, err := decodeRecord(row)
		if err != nil {
			return nil, err
		}
		items = append(items, r)
	}
	return items, nil
}

// UnsettledDebit includes unresolved attempts even outside visible history.
func (s *TransferStore) UnsettledDebit(ctx context.Context, owner, wallet, asset, exceptID string, pending []string) (bool, error) {
	debit, err := s.q.UnsettledDebit(ctx, sqlc.UnsettledDebitParams{ExceptID: exceptID, Pending: pending, OwnerKey: owner, Wallet: wallet, Asset: asset})
	if err != nil {
		return false, fmt.Errorf("inspect pending debits: %w", err)
	}
	return debit, nil
}
