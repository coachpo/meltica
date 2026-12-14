package schema

import (
	"errors"
	"time"
)

// ErrOrderOutcomeUnknown means the venue may have accepted the order.
// Keep its risk reservation until a definitive report arrives.
var ErrOrderOutcomeUnknown = errors.New("order outcome unknown")

// Signal binds a strategy callback to its originating feed and event time.
// These fields are copied before entering the VM; scripts cannot choose a newer stamp.
type Signal struct {
	Symbol   string
	Provider string
	At       time.Time
	Feed     EventType
	Stream   uint64
	Private  uint64
}

// OrderRequest represents an order submission from a consumer.
type OrderRequest struct {
	returned      bool
	Signal        Signal    `json:"-"`
	GateVersion   uint64    `json:"-"`
	ClientOrderID string    `json:"clientOrderId"`
	ConsumerID    string    `json:"consumerId"`
	Provider      string    `json:"provider"`
	Symbol        string    `json:"symbol"`
	Side          TradeSide `json:"side"`
	OrderType     OrderType `json:"orderType"`
	Price         *string   `json:"price,omitempty"`
	Quantity      string    `json:"quantity"`
	TIF           string    `json:"tif"`
	Timestamp     time.Time `json:"timestamp"`
}

// Reset zeroes the order request for pool reuse.
func (o *OrderRequest) Reset() {
	if o == nil {
		return
	}
	returned := o.returned
	var empty OrderRequest
	*o = empty
	o.returned = returned
}

// SetReturned toggles the pool ownership flag.
func (o *OrderRequest) SetReturned(flag bool) {
	if o == nil {
		return
	}
	o.returned = flag
}

// IsReturned reports whether the request is in the pool.
func (o *OrderRequest) IsReturned() bool {
	if o == nil {
		return false
	}
	return o.returned
}
