package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres/sqlc"
	json "github.com/goccy/go-json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// OrderStore binds all account writes to the gateway's current writer.
type OrderStore struct {
	pool         *pgxpool.Pool
	queries      *sqlc.Queries
	verifyWriter func(context.Context) error
}

// NewOrderStore uses the same session check as configuration and transfer claims.
func NewOrderStore(pool *pgxpool.Pool, verifyWriter func(context.Context) error) *OrderStore {
	var queries *sqlc.Queries
	if pool != nil {
		queries = sqlc.New(pool)
	}
	return &OrderStore{pool: pool, queries: queries, verifyWriter: verifyWriter}
}

const (
	defaultOrderLimit     = 50
	maxOrderLimit         = 500
	defaultExecutionLimit = 100
	defaultBalanceLimit   = 100
)

type orderTx struct {
	store   *OrderStore
	queries *sqlc.Queries
}

func (s *OrderStore) ensureQueries() (*sqlc.Queries, error) {
	if s.pool == nil || s.queries == nil {
		return nil, fmt.Errorf("order store: nil pool")
	}
	return s.queries, nil
}

func (s *OrderStore) createOrderWith(ctx context.Context, queries *sqlc.Queries, order orderstore.Order) error {
	if queries == nil {
		return fmt.Errorf("order store: nil queries")
	}
	orderID, err := parseUUID(strings.TrimSpace(order.ID))
	if err != nil {
		return err
	}
	providerID, err := s.lookupProviderID(ctx, queries, order.Provider)
	if err != nil {
		return err
	}
	strategyID, err := s.lookupStrategyUUID(ctx, queries, order.StrategyInstance)
	if err != nil {
		return err
	}
	if !strategyID.Valid || order.OriginID != strategyID.String() {
		return fmt.Errorf("order store: active origin required")
	}
	quantity, err := numericFromString(order.Quantity)
	if err != nil {
		return fmt.Errorf("order store: quantity: %w", err)
	}
	price, err := numericFromOptional(order.Price)
	if err != nil {
		return fmt.Errorf("order store: price: %w", err)
	}
	metadata, err := encodeMetadata(order.Metadata)
	if err != nil {
		return fmt.Errorf("order store: encode metadata: %w", err)
	}
	placedAt := order.PlacedAt
	if placedAt == 0 {
		placedAt = time.Now().UnixMilli()
	}

	params := sqlc.InsertOrderParams{
		OwnerKey:           order.Owner,
		ID:                 orderID,
		ProviderID:         providerID,
		StrategyInstanceID: strategyID,
		ClientOrderID:      strings.TrimSpace(order.ClientOrderID),
		Instrument:         strings.TrimSpace(order.Symbol),
		Side:               strings.TrimSpace(order.Side),
		OrderType:          strings.TrimSpace(order.Type),
		Quantity:           quantity,
		Price:              price,
		State:              strings.TrimSpace(order.State),
		ExternalOrderRef:   textFromString(order.ExternalReference),
		PlacedAt:           timestamptzFromMillis(placedAt),
		AcknowledgedAt:     nullTimestamptz(),
		CompletedAt:        nullTimestamptz(),
		Metadata:           metadata,
	}
	if _, err := queries.InsertOrder(ctx, params); err != nil {
		return fmt.Errorf("order store: insert order: %w", err)
	}
	return nil
}

func identityError(err error) error {
	var postgresErr *pgconn.PgError
	if errors.As(err, &postgresErr) && postgresErr.Code == "23505" && postgresErr.ConstraintName == "orders_venue_identity" {
		return orderstore.ErrVenueIdentity
	}
	return err
}

func (s *OrderStore) updateOrderWith(ctx context.Context, queries *sqlc.Queries, update orderstore.OrderUpdate) error {
	if queries == nil {
		return fmt.Errorf("order store: nil queries")
	}
	orderID, err := parseUUID(strings.TrimSpace(update.ID))
	if err != nil {
		return err
	}
	if strings.TrimSpace(update.State) == "" {
		return fmt.Errorf("order store: state required")
	}
	metadata, err := encodeMetadata(update.Metadata)
	if err != nil {
		return fmt.Errorf("order store: encode metadata: %w", err)
	}
	params := sqlc.UpdateOrderStateParams{
		OnlyPending:      update.OnlyPending,
		ExternalOrderRef: textFromString(update.ExternalReference),
		State:            strings.TrimSpace(update.State),
		AcknowledgedAt:   timestamptzFromPtr(update.AcknowledgedAt),
		CompletedAt:      timestamptzFromPtr(update.CompletedAt),
		Metadata:         metadata,
		ID:               orderID,
	}
	if _, err := queries.UpdateOrderState(ctx, params); err != nil {
		return fmt.Errorf("order store: update order: %w", identityError(err))
	}
	return nil
}

func (s *OrderStore) recordExecutionWith(ctx context.Context, queries *sqlc.Queries, execution orderstore.Execution) error {
	if queries == nil {
		return fmt.Errorf("order store: nil queries")
	}
	orderID, err := parseUUID(strings.TrimSpace(execution.OrderID))
	if err != nil {
		return err
	}
	providerID, err := s.lookupProviderID(ctx, queries, execution.Provider)
	if err != nil {
		return err
	}
	fillQty, err := numericFromString(execution.Quantity)
	if err != nil {
		return fmt.Errorf("order store: execution quantity: %w", err)
	}
	fillPrice, err := numericFromString(execution.Price)
	if err != nil {
		return fmt.Errorf("order store: execution price: %w", err)
	}
	fee, err := numericFromOptional(execution.Fee)
	if err != nil {
		return fmt.Errorf("order store: execution fee: %w", err)
	}
	metadata, err := encodeMetadata(execution.Metadata)
	if err != nil {
		return fmt.Errorf("order store: encode metadata: %w", err)
	}
	params := sqlc.InsertExecutionParams{
		OrderID:      orderID,
		ProviderID:   providerID,
		ExecutionID:  strings.TrimSpace(execution.ExecutionID),
		FillQuantity: fillQty,
		FillPrice:    fillPrice,
		Fee:          fee,
		FeeAsset:     textFromPtr(execution.FeeAsset),
		Liquidity:    strings.TrimSpace(execution.Liquidity),
		TradedAt:     timestamptzFromMillis(execution.TradedAt),
		Metadata:     metadata,
	}
	if _, err := queries.InsertExecution(ctx, params); err != nil {
		return fmt.Errorf("order store: upsert execution: %w", err)
	}
	return nil
}

func (s *OrderStore) upsertBalanceWith(ctx context.Context, queries *sqlc.Queries, balance orderstore.BalanceSnapshot) error {
	if queries == nil {
		return fmt.Errorf("order store: nil queries")
	}
	providerID, err := s.lookupProviderID(ctx, queries, balance.Provider)
	if err != nil {
		return err
	}
	total, err := numericFromString(balance.Total)
	if err != nil {
		return fmt.Errorf("order store: balance total: %w", err)
	}
	available, err := numericFromString(balance.Available)
	if err != nil {
		return fmt.Errorf("order store: balance available: %w", err)
	}
	metadata, err := encodeMetadata(balance.Metadata)
	if err != nil {
		return fmt.Errorf("order store: encode metadata: %w", err)
	}
	params := sqlc.UpsertBalanceSnapshotParams{
		ProviderID: providerID,
		Asset:      strings.ToUpper(strings.TrimSpace(balance.Asset)),
		Total:      total,
		Available:  available,
		SnapshotAt: timestamptzFromMillis(balance.SnapshotAt),
		Metadata:   metadata,
	}
	if _, err := queries.UpsertBalanceSnapshot(ctx, params); err != nil {
		return fmt.Errorf("order store: upsert balance: %w", err)
	}
	return nil
}

// CreateOrder inserts a new order snapshot.
func (s *OrderStore) CreateOrder(ctx context.Context, order orderstore.Order) error {
	return s.write(ctx, func(queries *sqlc.Queries) error {
		return s.createOrderWith(ctx, queries, order)
	})
}

// UpdateOrder updates order state details.
func (s *OrderStore) UpdateOrder(ctx context.Context, update orderstore.OrderUpdate) error {
	return s.write(ctx, func(queries *sqlc.Queries) error {
		return s.updateOrderWith(ctx, queries, update)
	})
}

// RecordExecution upserts an execution record.
func (s *OrderStore) RecordExecution(ctx context.Context, execution orderstore.Execution) error {
	return s.write(ctx, func(queries *sqlc.Queries) error {
		return s.recordExecutionWith(ctx, queries, execution)
	})
}

// UpsertBalance records balances snapshots.
func (s *OrderStore) UpsertBalance(ctx context.Context, balance orderstore.BalanceSnapshot) error {
	return s.write(ctx, func(queries *sqlc.Queries) error {
		return s.upsertBalanceWith(ctx, queries, balance)
	})
}

// WithTransaction executes the supplied callback within a database transaction.
func (s *OrderStore) WithTransaction(ctx context.Context, fn func(context.Context, orderstore.Tx) error) error {
	if fn == nil {
		return fmt.Errorf("order store: transaction callback required")
	}
	return s.write(ctx, func(q *sqlc.Queries) error {
		return fn(ctx, &orderTx{store: s, queries: q})
	})
}

// A writer can lose its dedicated session while a pooled transaction
// is still alive. Take the startup barrier before verifying ownership:
// a successor must see the commit or refuse to restore across it.
func (s *OrderStore) write(ctx context.Context, apply func(*sqlc.Queries) error) error {
	baseQueries, err := s.ensureQueries()
	if err != nil {
		return err
	}
	var txOptions pgx.TxOptions
	txOptions.IsoLevel = pgx.ReadCommitted
	txOptions.AccessMode = pgx.ReadWrite
	txOptions.DeferrableMode = pgx.NotDeferrable
	txOptions.BeginQuery = ""
	txOptions.CommitQuery = ""

	tx, err := s.pool.BeginTx(ctx, txOptions)
	if err != nil {
		return fmt.Errorf("order store: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := baseQueries.WithTx(tx)
	barrier, err := q.BeginContextWrite(ctx)
	if err != nil {
		return fmt.Errorf("order store: startup barrier: %w", err)
	}
	if !barrier.Acquired {
		return errors.New("order store: startup in progress")
	}
	if err := s.verifyWriter(ctx); err != nil {
		return fmt.Errorf("order store: verify writer: %w", err)
	}
	if err := apply(q); err != nil {
		return fmt.Errorf("order store: transaction: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("order store: commit tx: %w", err)
	}
	return nil
}

// ListOrders retrieves persisted orders matching the supplied query filters.
func (s *OrderStore) ListOrders(ctx context.Context, query orderstore.OrderQuery) ([]orderstore.OrderRecord, error) {
	queries, err := s.ensureQueries()
	if err != nil {
		return nil, err
	}
	limit := clampLimit(query.Limit, defaultOrderLimit, maxOrderLimit)
	origin, err := optionalUUID(query.OriginID)
	if err != nil {
		return nil, fmt.Errorf("query origin: %w", err)
	}
	id, err := optionalUUID(query.OrderID)
	if err != nil {
		return nil, fmt.Errorf("query order: %w", err)
	}
	params := sqlc.ListOrdersParams{
		Search: strings.TrimSpace(query.Search), OrderID: id, OriginID: origin, SkipRows: safeInt32(query.Offset), ArchivedOnly: query.ArchivedOnly,
		StrategyInstance: textFromString(query.StrategyInstance),
		ProviderAlias:    textFromString(query.Provider),
		States:           normalizedStates(query.States),
		Limit:            safeInt32(limit),
	}
	rows, err := queries.ListOrders(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("order store: list orders: %w", err)
	}
	records := make([]orderstore.OrderRecord, 0, len(rows))
	for _, row := range rows {
		metadata, err := decodeMetadata(row.MetadataJson)
		if err != nil {
			return nil, err
		}
		order := orderstore.Order{
			OriginID:          row.OriginID,
			Owner:             "",
			ID:                row.OrderID,
			Provider:          row.ProviderAlias,
			StrategyInstance:  row.StrategyInstanceID,
			ClientOrderID:     row.ClientOrderID,
			Symbol:            row.Instrument,
			Side:              row.Side,
			Type:              row.OrderType,
			Quantity:          row.QuantityText,
			Price:             nil,
			State:             row.State,
			ExternalReference: "",
			PlacedAt:          timestamptzToMillis(row.PlacedAt),
			Metadata:          metadata,
		}
		if len(order.Metadata) == 0 {
			order.Metadata = nil
		}
		if price := strings.TrimSpace(row.PriceText); price != "" {
			order.Price = &price
		}
		if ref, ok := textToString(row.ExternalOrderRef); ok {
			order.ExternalReference = ref
		}
		record := orderstore.OrderRecord{
			RetiredAt: timestamptzToMillisPtr(row.RetiredAt), Strategy: row.Strategy, StrategyHash: row.StrategyHash,
			Order:          order,
			AcknowledgedAt: timestamptzToMillisPtr(row.AcknowledgedAt),
			CompletedAt:    timestamptzToMillisPtr(row.CompletedAt),
			CreatedAt:      row.CreatedAt.Time.UnixMilli(),
			UpdatedAt:      row.UpdatedAt.Time.UnixMilli(),
		}
		if len(record.Metadata) == 0 {
			record.Metadata = nil
		}
		records = append(records, record)
	}
	return records, nil
}

// ListExecutions retrieves execution records matching the supplied query filters.
func (s *OrderStore) ListExecutions(ctx context.Context, query orderstore.ExecutionQuery) ([]orderstore.ExecutionRecord, error) {
	queries, err := s.ensureQueries()
	if err != nil {
		return nil, err
	}
	limit := clampLimit(query.Limit, defaultExecutionLimit, maxOrderLimit)
	orderUUID, err := optionalUUID(query.OrderID)
	if err != nil {
		return nil, fmt.Errorf("order store: execution order id: %w", err)
	}
	params := sqlc.ListExecutionsParams{
		SkipRows:         safeInt32(query.Offset),
		StrategyInstance: textFromString(query.StrategyInstance),
		ProviderAlias:    textFromString(query.Provider),
		OrderID:          orderUUID,
		Limit:            safeInt32(limit),
	}
	rows, err := queries.ListExecutions(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("order store: list executions: %w", err)
	}
	records := make([]orderstore.ExecutionRecord, 0, len(rows))
	for _, row := range rows {
		metadata, err := decodeMetadata(row.MetadataJson)
		if err != nil {
			return nil, err
		}
		exec := orderstore.Execution{
			OrderID:     row.OrderID,
			Provider:    row.ProviderAlias,
			ExecutionID: row.ExecutionID,
			Quantity:    row.FillQuantityText,
			Price:       row.FillPriceText,
			Fee:         nil,
			FeeAsset:    nil,
			Liquidity:   "",
			TradedAt:    timestamptzToMillis(row.TradedAt),
			Metadata:    metadata,
		}
		if len(exec.Metadata) == 0 {
			exec.Metadata = nil
		}
		if fee := strings.TrimSpace(row.FeeText); fee != "" {
			exec.Fee = &fee
		}
		if asset, ok := textToString(row.FeeAsset); ok {
			exec.FeeAsset = &asset
		}
		if liquidity, ok := textToString(row.Liquidity); ok {
			exec.Liquidity = liquidity
		}
		record := orderstore.ExecutionRecord{
			OriginID:         row.OriginID,
			Execution:        exec,
			StrategyInstance: row.StrategyInstanceID,
			CreatedAt:        row.CreatedAt.Time.UnixMilli(),
		}
		if len(record.Metadata) == 0 {
			record.Metadata = nil
		}
		records = append(records, record)
	}
	return records, nil
}

// ListBalances retrieves balance snapshots matching the supplied query filters.
func (s *OrderStore) ListBalances(ctx context.Context, query orderstore.BalanceQuery) ([]orderstore.BalanceRecord, error) {
	if strings.TrimSpace(query.Provider) == "" {
		return nil, fmt.Errorf("order store: provider alias required")
	}
	queries, err := s.ensureQueries()
	if err != nil {
		return nil, err
	}
	limit := clampLimit(query.Limit, defaultBalanceLimit, maxOrderLimit)
	assetFilter := strings.TrimSpace(query.Asset)
	if assetFilter != "" {
		assetFilter = strings.ToUpper(assetFilter)
	}
	params := sqlc.ListBalancesParams{
		ProviderAlias: textFromString(query.Provider),
		Asset:         textFromString(assetFilter),
		Limit:         safeInt32(limit),
	}
	rows, err := queries.ListBalances(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("order store: list balances: %w", err)
	}
	records := make([]orderstore.BalanceRecord, 0, len(rows))
	for _, row := range rows {
		metadata, err := decodeMetadata(row.MetadataJson)
		if err != nil {
			return nil, err
		}
		record := orderstore.BalanceRecord{
			BalanceSnapshot: orderstore.BalanceSnapshot{
				Provider:   row.ProviderAlias,
				Asset:      row.Asset,
				Total:      row.TotalText,
				Available:  row.AvailableText,
				SnapshotAt: row.SnapshotAt.UnixMilli(),
				Metadata:   metadata,
			},
			CreatedAt: row.CreatedAt.Time.UnixMilli(),
			UpdatedAt: row.UpdatedAt.Time.UnixMilli(),
		}
		if len(record.Metadata) == 0 { // BalanceRecord.Metadata refers to snapshot Metadata
			record.Metadata = nil
		}
		records = append(records, record)
	}
	return records, nil
}

func (t *orderTx) LockOrder(ctx context.Context, key orderstore.Key) (orderstore.Progress, bool, error) {
	var empty orderstore.Progress
	row, err := t.queries.LockOrder(ctx, sqlc.LockOrderParams{
		ProviderAlias: key.Provider,
		Instrument:    key.Symbol, ClientOrderID: key.ClientOrderID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, false, nil
	}
	if err != nil {
		return empty, false, fmt.Errorf("order store: lock order: %w", err)
	}
	metadata, err := decodeMetadata(row.Metadata)
	if err != nil {
		return empty, false, err
	}
	return orderstore.Progress{OriginID: row.OriginID, Retired: row.RetiredAt.Valid, Side: row.Side, Type: row.OrderType, Price: row.LimitPrice, ExternalReference: row.ExternalRef, ID: row.OrderID, Quantity: row.Quantity, StrategyInstance: row.InstanceID, State: row.State, Metadata: metadata}, true, nil
}

func (t *orderTx) VenueIDAlreadyBound(ctx context.Context, orderID, external string) (bool, error) {
	id, err := parseUUID(orderID)
	if err != nil {
		return false, err
	}
	claimed, err := t.queries.VenueIDAlreadyBound(ctx, sqlc.VenueIDAlreadyBoundParams{OrderID: id, ExternalRef: external})
	if err != nil {
		return false, fmt.Errorf("order store: check receipt ownership: %w", err)
	}
	return claimed, nil
}

func (t *orderTx) ExecutionSpans(ctx context.Context, orderID string) ([]orderstore.ExecutionSpan, error) {
	id, err := parseUUID(orderID)
	if err != nil {
		return nil, err
	}
	rows, err := t.queries.ExecutionSpans(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("order store: execution spans: %w", err)
	}
	spans := make([]orderstore.ExecutionSpan, len(rows))
	for i, r := range rows {
		spans[i] = orderstore.ExecutionSpan{End: r.ExecutionID, Quantity: r.Quantity, Price: r.Price, Fee: r.Fee, FeeAsset: r.FeeAsset, TradeID: r.TradeID}
	}
	return spans, nil
}

func (t *orderTx) CompleteExecutionFee(ctx context.Context, orderID, executionID, amount, asset, lastQuantity string) error {
	id, err := parseUUID(orderID)
	if err != nil {
		return err
	}
	fee, err := numericFromString(amount)
	if err != nil {
		return err
	}
	if err := t.queries.CompleteExecutionFee(ctx, sqlc.CompleteExecutionFeeParams{
		OrderID: id, ExecutionID: executionID, Fee: fee, FeeAsset: asset, LastQty: lastQuantity,
	}); err != nil {
		return fmt.Errorf("order store: complete fee: %w", err)
	}
	return nil
}

// LoadExposure reads all recorded fills and open commitments during startup,
// before replay and provider ingestion start. History pagination never applies.
func (s *OrderStore) LoadExposure(ctx context.Context) (orderstore.Exposure, error) {
	var empty orderstore.Exposure
	q, err := s.ensureQueries()
	if err != nil {
		return empty, err
	}
	fills, err := q.ListExecutedPositions(ctx)
	if err != nil {
		return empty, fmt.Errorf("order store: load positions: %w", err)
	}
	rows, err := s.OpenOrders(ctx, nil)
	if err != nil {
		return empty, fmt.Errorf("order store: load open orders: %w", err)
	}
	result := orderstore.Exposure{
		Positions: make(map[string]string, len(fills)),
		Open:      rows,
	}
	for _, fill := range fills {
		result.Positions[fill.Instrument] = fill.Quantity
	}
	return result, nil
}

// BindReceipt records a verified venue identity without treating a successful
// placement response as an account acknowledgement or a terminal state.
func (s *OrderStore) BindReceipt(ctx context.Context, key orderstore.Key, owner, external string) error {
	return s.write(ctx, func(q *sqlc.Queries) error {
		n, err := q.BindOrderReceipt(ctx, sqlc.BindOrderReceiptParams{
			ProviderAlias: key.Provider, Instrument: key.Symbol, ClientID: key.ClientOrderID, OwnerKey: owner, ExternalRef: external,
		})
		if err != nil {
			return fmt.Errorf("bind order receipt: %w", identityError(err))
		}
		if n != 1 {
			return fmt.Errorf("armed order not available for receipt")
		}
		return nil
	})
}

// ArmOrder removes the durable never-sent marker exactly once. A failed
// initial insert response cannot leave an unrecoverable exchange order.
func (s *OrderStore) ArmOrder(ctx context.Context, id, owner string) error {
	return s.write(ctx, func(q *sqlc.Queries) error {
		n, err := q.ArmOrder(ctx, sqlc.ArmOrderParams{ID: id, OwnerKey: owner})
		if err != nil {
			return fmt.Errorf("arm order: %w", err)
		}
		if n != 1 {
			return fmt.Errorf("pending order not available for dispatch")
		}
		return nil
	})
}

// RaiseReservation synchronizes an increased market valuation before any
// submission. It cannot change a different owner's order or a terminal row.
func (s *OrderStore) RaiseReservation(ctx context.Context, id, owner, price string) error {
	return s.write(ctx, func(q *sqlc.Queries) error {
		n, err := q.RaiseReservation(ctx, sqlc.RaiseReservationParams{ID: id, OwnerKey: owner, Valuation: price})
		if err != nil {
			return fmt.Errorf("update market reservation: %w", err)
		}
		if n != 1 {
			return fmt.Errorf("pending reservation changed")
		}
		return nil
	})
}

// OpenOrders returns unpaged nonterminal reservations and explicitly
// requested rows whose previous transaction result was not confirmed.
func (s *OrderStore) OpenOrders(ctx context.Context, pending []string) ([]orderstore.Reservation, error) {
	q, err := s.ensureQueries()
	if err != nil {
		return nil, err
	}
	rows, err := q.ListOpenOrders(ctx, pending)
	if err != nil {
		return nil, fmt.Errorf("list open orders: %w", err)
	}
	result := make([]orderstore.Reservation, 0, len(rows))
	for _, row := range rows {
		var boundaries map[string]string
		if err := json.Unmarshal(row.Boundaries, &boundaries); err != nil {
			return nil, fmt.Errorf("read order fill boundaries: %w", err)
		}
		result = append(result, orderstore.Reservation{
			Boundaries: boundaries,
			OriginID:   row.OriginID, AwaitingDispatch: row.AwaitingDispatch, LocalRejection: row.LocalRejection, Average: row.Average, Owner: row.OwnerKey, State: row.State, Type: row.OrderType, ExternalReference: row.ExternalRef,
			Key:              orderstore.Key{Provider: row.Alias, Symbol: row.Instrument, ClientOrderID: row.ClientOrderID},
			StrategyInstance: row.InstanceID, Side: row.Side, Quantity: row.Quantity, Price: row.Price, Filled: row.Filled,
		})
	}
	return result, nil
}

func (t *orderTx) CreateOrder(ctx context.Context, order orderstore.Order) error {
	if t == nil || t.queries == nil {
		return fmt.Errorf("order store: nil transaction")
	}
	return t.store.createOrderWith(ctx, t.queries, order)
}

func (t *orderTx) UpdateOrder(ctx context.Context, update orderstore.OrderUpdate) error {
	if t == nil || t.queries == nil {
		return fmt.Errorf("order store: nil transaction")
	}
	return t.store.updateOrderWith(ctx, t.queries, update)
}

func (t *orderTx) RecordExecution(ctx context.Context, execution orderstore.Execution) error {
	if t == nil || t.queries == nil {
		return fmt.Errorf("order store: nil transaction")
	}
	return t.store.recordExecutionWith(ctx, t.queries, execution)
}

func (t *orderTx) UpsertBalance(ctx context.Context, balance orderstore.BalanceSnapshot) error {
	if t == nil || t.queries == nil {
		return fmt.Errorf("order store: nil transaction")
	}
	return t.store.upsertBalanceWith(ctx, t.queries, balance)
}

func encodeMetadata(meta map[string]any) ([]byte, error) {
	if len(meta) == 0 {
		return []byte("{}"), nil
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return nil, fmt.Errorf("order store: encode metadata: %w", err)
	}
	return data, nil
}

func clampLimit(value, fallback, maximum int) int {
	if value <= 0 {
		return fallback
	}
	if value > maximum {
		return maximum
	}
	return value
}

func normalizedStates(states []string) []string {
	if len(states) == 0 {
		return nil
	}
	out := make([]string, 0, len(states))
	for _, state := range states {
		trimmed := strings.ToUpper(strings.TrimSpace(state))
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func decodeMetadata(raw []byte) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var meta map[string]any
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, fmt.Errorf("order store: decode metadata: %w", err)
	}
	if len(meta) == 0 {
		return nil, nil
	}
	return meta, nil
}

func (s *OrderStore) lookupProviderID(ctx context.Context, queries *sqlc.Queries, provider string) (int64, error) {
	trimmed := strings.TrimSpace(provider)
	if trimmed == "" {
		return 0, fmt.Errorf("order store: provider required")
	}
	id, err := queries.GetProviderID(ctx, trimmed)
	if err != nil {
		return 0, fmt.Errorf("order store: lookup provider %s: %w", trimmed, err)
	}
	return id, nil
}

func (s *OrderStore) lookupStrategyUUID(ctx context.Context, queries *sqlc.Queries, instance string) (pgtype.UUID, error) {
	trimmed := strings.TrimSpace(instance)
	if trimmed == "" {
		return nullUUID(), nil
	}
	id, err := queries.GetStrategyInternalID(ctx, trimmed)
	if err != nil {
		return nullUUID(), fmt.Errorf("order store: lookup strategy %s: %w", trimmed, err)
	}
	return id, nil
}

func parseUUID(value string) (pgtype.UUID, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nullUUID(), fmt.Errorf("order store: id required")
	}
	parsed, err := uuid.Parse(trimmed)
	if err != nil {
		return nullUUID(), fmt.Errorf("order store: parse uuid: %w", err)
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, nil
}

func textFromString(value string) pgtype.Text {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nullText()
	}
	return pgtype.Text{String: trimmed, Valid: true}
}

func textFromPtr(ptr *string) pgtype.Text {
	if ptr == nil {
		return nullText()
	}
	return textFromString(*ptr)
}

func timestamptzFromMillis(value int64) pgtype.Timestamptz {
	if value == 0 {
		return nullTimestamptz()
	}
	return pgtype.Timestamptz{
		Time:             time.UnixMilli(value).UTC(),
		InfinityModifier: pgtype.Finite,
		Valid:            true,
	}
}

func timestamptzFromPtr(ptr *int64) pgtype.Timestamptz {
	if ptr == nil {
		return nullTimestamptz()
	}
	return timestamptzFromMillis(*ptr)
}

func timestamptzToMillis(value pgtype.Timestamptz) int64 {
	if !value.Valid {
		return 0
	}
	return value.Time.UnixMilli()
}

func timestamptzToMillisPtr(value pgtype.Timestamptz) *int64 {
	if !value.Valid {
		return nil
	}
	v := value.Time.UnixMilli()
	return &v
}

func textToString(value pgtype.Text) (string, bool) {
	if !value.Valid {
		return "", false
	}
	trimmed := strings.TrimSpace(value.String)
	if trimmed == "" {
		return "", false
	}
	return trimmed, true
}

func optionalUUID(value string) (pgtype.UUID, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nullUUID(), nil
	}
	return parseUUID(trimmed)
}

func nullText() pgtype.Text {
	return pgtype.Text{
		String: "",
		Valid:  false,
	}
}

func nullTimestamptz() pgtype.Timestamptz {
	return pgtype.Timestamptz{
		Time:             time.Time{},
		InfinityModifier: pgtype.Finite,
		Valid:            false,
	}
}

func nullUUID() pgtype.UUID {
	return pgtype.UUID{
		Bytes: [16]byte{},
		Valid: false,
	}
}

func safeInt32(value int) int32 {
	if value > math.MaxInt32 {
		return math.MaxInt32
	}
	if value < math.MinInt32 {
		return math.MinInt32
	}
	return int32(value)
}
