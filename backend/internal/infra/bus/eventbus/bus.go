// Package eventbus defines pub/sub interfaces for canonical events.
package eventbus

import (
	"context"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/pool"
)

// DefaultExtensionPayloadCapBytes is the fallback cap applied to extension event payload sizes.
const DefaultExtensionPayloadCapBytes = 100 * 1024

// SubscriptionID uniquely identifies a bus subscription.
type SubscriptionID string

// Bus delivers canonical events to interested subscribers.
type Bus interface {
	// Publish takes ownership of evt for pooled-event reclamation once called,
	// including publish-failure paths.
	Publish(ctx context.Context, evt *schema.Event) error
	Subscribe(ctx context.Context, typ schema.EventType) (SubscriptionID, *Subscription, error)
	Unsubscribe(id SubscriptionID)
	Close()
}

// TradePublisher can group consecutive queued trades from one provider.
// It owns every event on entry and must return one result per input, in order.
// No other event type may enter this path.
type TradePublisher interface {
	PublishTrades(ctx context.Context, events []*schema.Event) []error
}

// MemoryConfig configures the in-memory bus buffers.
type MemoryConfig struct {
	BufferSize               int
	FanoutWorkers            int
	ExtensionPayloadCapBytes int
	Pools                    *pool.PoolManager
}

func (c MemoryConfig) normalize() MemoryConfig {
	if c.BufferSize <= 0 {
		c.BufferSize = 64
	}
	if c.FanoutWorkers <= 0 {
		c.FanoutWorkers = 4
	}
	if c.ExtensionPayloadCapBytes <= 0 {
		c.ExtensionPayloadCapBytes = DefaultExtensionPayloadCapBytes
	}
	return c
}
