// Package orderstore defines order lifecycle contracts. Numeric timestamps
// are Unix milliseconds, including balance snapshots and execution history.
package orderstore

import "context"

// Order represents the persisted snapshot of an order submission.
type Order struct {
	OriginID          string         `json:"originId,omitempty"`
	Owner             string         `json:"-"`
	ID                string         `json:"id"`
	Provider          string         `json:"provider"`
	StrategyInstance  string         `json:"strategyInstance"`
	ClientOrderID     string         `json:"clientOrderId"`
	Symbol            string         `json:"symbol"`
	Side              string         `json:"side"`
	Type              string         `json:"type"`
	Quantity          string         `json:"quantity"`
	Price             *string        `json:"price,omitempty"`
	State             string         `json:"state"`
	ExternalReference string         `json:"externalReference,omitempty"`
	PlacedAt          int64          `json:"placedAt"`
	Metadata          map[string]any `json:"metadata,omitempty"`
}

// OrderUpdate captures state transitions for an existing order.
type OrderUpdate struct {
	OnlyPending       bool           `json:"-"`
	ExternalReference string         `json:"externalReference,omitempty"`
	ID                string         `json:"id"`
	State             string         `json:"state"`
	AcknowledgedAt    *int64         `json:"acknowledgedAt,omitempty"`
	CompletedAt       *int64         `json:"completedAt,omitempty"`
	Metadata          map[string]any `json:"metadata,omitempty"`
}

// Execution represents a trade fill associated with an order.
type Execution struct {
	OrderID     string         `json:"orderId"`
	Provider    string         `json:"provider"`
	ExecutionID string         `json:"executionId"`
	Quantity    string         `json:"quantity"`
	Price       string         `json:"price"`
	Fee         *string        `json:"fee,omitempty"`
	FeeAsset    *string        `json:"feeAsset,omitempty"`
	Liquidity   string         `json:"liquidity,omitempty"`
	TradedAt    int64          `json:"tradedAt"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

// BalanceSnapshot captures account balance updates.
type BalanceSnapshot struct {
	Provider   string         `json:"provider"`
	Asset      string         `json:"asset"`
	Total      string         `json:"total"`
	Available  string         `json:"available"`
	SnapshotAt int64          `json:"snapshotAt"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

// OrderRecord represents a stored order enriched with timestamps.
type OrderRecord struct {
	RetiredAt    *int64 `json:"retiredAt,omitempty"`
	Strategy     string `json:"strategy,omitempty"`
	StrategyHash string `json:"strategyHash,omitempty"`
	Order
	AcknowledgedAt *int64 `json:"acknowledgedAt,omitempty"`
	CompletedAt    *int64 `json:"completedAt,omitempty"`
	CreatedAt      int64  `json:"createdAt"`
	UpdatedAt      int64  `json:"updatedAt"`
}

// ExecutionRecord represents a stored execution enriched with metadata.
type ExecutionRecord struct {
	OriginID string `json:"originId,omitempty"`
	Execution
	StrategyInstance string `json:"strategyInstance"`
	CreatedAt        int64  `json:"createdAt"`
}

// BalanceRecord represents a stored balance snapshot enriched with audit timestamps.
type BalanceRecord struct {
	BalanceSnapshot
	CreatedAt int64 `json:"createdAt"`
	UpdatedAt int64 `json:"updatedAt"`
}

// OrderQuery scopes order lookups.
type OrderQuery struct {
	Offset           int      `json:"offset"`
	OriginID         string   `json:"originId,omitempty"`
	OrderID          string   `json:"orderId,omitempty"`
	ArchivedOnly     bool     `json:"archivedOnly"`
	Search           string   `json:"search,omitempty"`
	StrategyInstance string   `json:"strategyInstance"`
	Provider         string   `json:"provider,omitempty"`
	States           []string `json:"states,omitempty"`
	Limit            int      `json:"limit,omitempty"`
}

// ExecutionQuery scopes execution lookups.
type ExecutionQuery struct {
	Offset           int    `json:"offset"`
	StrategyInstance string `json:"strategyInstance"`
	Provider         string `json:"provider,omitempty"`
	OrderID          string `json:"orderId,omitempty"`
	Limit            int    `json:"limit,omitempty"`
}

// BalanceQuery scopes balance lookups.
type BalanceQuery struct {
	Provider string `json:"provider"`
	Asset    string `json:"asset,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

// Key identifies the owner and venue scope of an incoming execution report.
type Key struct {
	Provider, Symbol, ClientOrderID string
}

// Progress is the last persisted order state under a row lock.
type Progress struct {
	OriginID                             string
	Retired                              bool
	Side, Type, Price, ExternalReference string
	Quantity                             string
	StrategyInstance                     string
	ID                                   string
	State                                string
	Metadata                             map[string]any
}

// Reservation is the unfilled part of a persisted, non-terminal order.
type Reservation struct {
	Key
	Boundaries                                     map[string]string
	AwaitingDispatch                               bool
	OriginID                                       string
	LocalRejection                                 bool
	Owner, State, Type, ExternalReference, Average string
	StrategyInstance                               string
	Side                                           string
	Quantity                                       string
	Price                                          string
	Filled                                         string
}

// Exposure is the gateway's net recorded fills and remaining order commitments,
// not a statement of the account balance at a venue.
type Exposure struct {
	Positions map[string]string
	Open      []Reservation
}

// Writer records order, execution and balance changes.
type Writer interface {
	CreateOrder(ctx context.Context, order Order) error
	UpdateOrder(ctx context.Context, update OrderUpdate) error
	RecordExecution(ctx context.Context, execution Execution) error
	UpsertBalance(ctx context.Context, balance BalanceSnapshot) error
}

// ExecutionSpan is an existing fill or aggregate ending at a cumulative
// quantity. A complete venue response can refine it but not change its value.
type ExecutionSpan struct {
	End, Quantity, Price, Fee, FeeAsset, TradeID string
}

// Tx holds the order lock until state and incremental fills commit together.
type Tx interface {
	Writer
	LockOrder(ctx context.Context, key Key) (Progress, bool, error)
	VenueIDAlreadyBound(ctx context.Context, orderID, external string) (bool, error)
	ExecutionSpans(ctx context.Context, orderID string) ([]ExecutionSpan, error)
	CompleteExecutionFee(ctx context.Context, orderID, executionID, amount, asset, lastQuantity string) error
}

// Store defines the contract for order persistence operations.
type Store interface {
	Reader
	Writer
	WithTransaction(ctx context.Context, fn func(context.Context, Tx) error) error
	LoadExposure(ctx context.Context) (Exposure, error)
	OpenOrders(ctx context.Context, pending []string) ([]Reservation, error)
	RaiseReservation(ctx context.Context, id, owner, price string) error
	BindReceipt(ctx context.Context, key Key, owner, external string) error
	ArmOrder(ctx context.Context, id, owner string) error
}

// Reader exposes persisted account and execution history to the control plane.
type Reader interface {
	ListOrders(ctx context.Context, query OrderQuery) ([]OrderRecord, error)
	ListExecutions(ctx context.Context, query ExecutionQuery) ([]ExecutionRecord, error)
	ListBalances(ctx context.Context, query BalanceQuery) ([]BalanceRecord, error)
}
