package provider

import (
	"context"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/domain/schema"
)

// Instance represents a runtime provider with event streaming capabilities.
type Instance interface {
	Name() string
	Start(ctx context.Context) error
	// Events closes promptly on cancellation; ownership of queued events remains with the dispatcher.
	Events() <-chan *schema.Event
	Errors() <-chan error
	SubscribeRoute(route dispatcher.Route) error
	UnsubscribeRoute(route dispatcher.Route) error
	Catalog() InstrumentCatalog
}
