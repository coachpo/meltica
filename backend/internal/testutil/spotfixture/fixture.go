// Package spotfixture drives the actual gateway submission boundary with
// a test-supplied venue and in-memory ledger for a single order.
package spotfixture

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/app/lambda/core"
	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/app/spending"
	execution "github.com/coachpo/meltica/internal/app/spot"
	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/spot"
	"github.com/coachpo/meltica/internal/infra/pool"
	"github.com/shopspring/decimal"
)

type journal struct{ funds.Store }

func (journal) UnsettledDebit(context.Context, string, string, string, string, []string) (bool, error) {
	return false, nil
}

type orders struct {
	orderstore.Store
	saved orderstore.Order
}

func (*orders) OpenOrders(context.Context, []string) ([]orderstore.Reservation, error) {
	return nil, nil
}
func (o *orders) CreateOrder(_ context.Context, v orderstore.Order) error {
	if v.Owner == "" || v.Metadata["debitAsset"] == "" || v.Metadata["debitWallet"] == "" {
		return fmt.Errorf("unbound debit")
	}
	o.saved = v
	return nil
}
func (o *orders) BindReceipt(_ context.Context, key orderstore.Key, owner, external string) error {
	if o.saved.Owner != owner || o.saved.ClientOrderID != key.ClientOrderID || o.saved.Provider != key.Provider || o.saved.Symbol != key.Symbol || o.saved.Metadata["awaitingDispatch"] == true || o.saved.ExternalReference != "" || external == "" {
		return fmt.Errorf("wrong placement receipt")
	}
	o.saved.ExternalReference = external
	return nil
}

func (o *orders) ArmOrder(_ context.Context, id, owner string) error {
	if o.saved.ID != id || o.saved.Owner != owner || o.saved.Metadata["awaitingDispatch"] != true {
		return fmt.Errorf("invalid dispatch phase")
	}
	delete(o.saved.Metadata, "awaitingDispatch")
	return nil
}
func (o *orders) UpdateOrder(_ context.Context, v orderstore.OrderUpdate) error {
	if o.saved.ID != v.ID || o.saved.State != "PENDING" || v.State != "REJECTED" {
		return fmt.Errorf("invalid compensation")
	}
	o.saved.State = v.State
	return nil
}
func (o *orders) RaiseReservation(_ context.Context, id, owner, price string) error {
	if o.saved.ClientOrderID != id || o.saved.State != "PENDING" || o.saved.Owner != owner {
		return fmt.Errorf("invalid reservation")
	}
	o.saved.Metadata["reservationPrice"] = price
	return nil
}

// Submit passes a strategy signal through the actual risk reservation,
// preflight and send boundary. Supply only closed in-memory transports.
func Submit(t *testing.T, venue spot.Venue, signal schema.Signal, side schema.TradeSide, qty, px string) error {
	t.Helper()
	venues := func(name string) spot.Venue {
		if name != signal.Provider {
			return nil
		}
		return venue
	}
	pm := pool.NewPoolManager()
	if err := pm.RegisterPool("OrderRequest", 2, 4, func() any { return new(schema.OrderRequest) }); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		if err := pm.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	}()
	var limits risk.Limits
	limits.OrderBurst, limits.OrderThrottle = 4, 10
	controls := risk.NewManager(limits)
	controls.ObserveMarketPrice(schema.MarketKey{Provider: signal.Provider, Symbol: signal.Symbol}, decimal.NewFromInt(100), signal)
	store := new(orders)
	exec := &execution.Coordinator{Ledger: &ledger.Ledger{Risk: controls, Orders: store}, Accounts: spending.New(new(journal), controls.PendingIDs, controls.VerifyWriter), Resolve: venues}
	cfg := core.Config{OriginID: "fixture", Providers: []string{signal.Provider}, ProviderSymbols: map[string][]string{signal.Provider: {signal.Symbol}}, DryRun: false, QuoteSource: nil}
	bot := core.NewBaseLambda("fixture", cfg, nil, exec, pm, nil, controls, store)
	var err error
	if px == "" {
		err = bot.SubmitMarketOrder(t.Context(), signal, signal.Provider, signal.Symbol, side, qty)
	} else {
		err = bot.SubmitOrder(t.Context(), signal, signal.Provider, signal.Symbol, side, qty, &px)
	}
	if err != nil {
		return fmt.Errorf("order: %w", err)
	}
	if store.saved.State != "PENDING" || store.saved.ExternalReference == "" {
		t.Fatal("order not persisted")
	}
	return nil
}
