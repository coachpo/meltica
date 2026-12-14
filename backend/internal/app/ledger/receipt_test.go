package ledger_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
)

type observerStore struct {
	orderstore.Store
	bound     string
	projected []string
}

func (s *observerStore) BindReceipt(_ context.Context, _ orderstore.Key, _, id string) error {
	s.bound = id
	return nil
}
func (s *observerStore) WithTransaction(_ context.Context, _ func(context.Context, orderstore.Tx) error) error {
	s.projected = append(s.projected, s.bound)
	return nil
}

func TestEarlyReportWaitsOnlyForItsOwnPlacement(t *testing.T) {
	for _, lost := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			s := new(observerStore)
			l := &ledger.Ledger{Orders: s, Risk: risk.NewManager(risk.Limits{})}
			key := orderstore.Key{Provider: "demo", Symbol: "X-Y", ClientOrderID: "pending"}
			apply := func(id string) error {
				return l.Apply(ctx, &schema.Event{Type: schema.EventTypeExecReport, Provider: key.Provider, Symbol: key.Symbol, Payload: schema.ExecReportPayload{ClientOrderID: id}})
			}
			complete := make(chan error, 1)
			err := l.Place(ctx, key, "wallet", func(bind func(string) error) error {
				go func() { complete <- apply(key.ClientOrderID) }()
				synctest.Wait()
				if len(s.projected) != 0 {
					t.Fatal("WS projected before placement response")
				}
				if err := apply("another"); err != nil || len(s.projected) != 1 || s.projected[0] != "" {
					t.Fatal("unrelated orders blocked", err)
				}
				if lost {
					return schema.ErrOrderOutcomeUnknown
				}
				if err := bind("42"); err != nil {
					return err
				}
				synctest.Wait()
				if len(complete) != 1 {
					t.Fatal("adapter cannot enqueue FULL while WS waits")
				}
				return nil
			})
			if lost != errors.Is(err, schema.ErrOrderOutcomeUnknown) {
				t.Fatalf("outcome: %v", err)
			}
			if err := <-complete; err != nil || len(s.projected) != 2 || (s.projected[1] == "42") == lost {
				t.Fatal("receipt visibility", s.projected, err)
			}
		})
	}
}

type receiptTx struct{ orderstore.Tx }

func (receiptTx) LockOrder(context.Context, orderstore.Key) (orderstore.Progress, bool, error) {
	return orderstore.Progress{ID: "stored", OriginID: "origin", State: "PENDING", ExternalReference: "42", Quantity: "1", Side: "Buy", Type: "Market"}, true, nil
}
func (receiptTx) UpdateOrder(context.Context, orderstore.OrderUpdate) error { return nil }

type receiptStore struct{ observerStore }

func (*receiptStore) WithTransaction(ctx context.Context, fn func(context.Context, orderstore.Tx) error) error {
	return fn(ctx, receiptTx{})
}
func TestSuccessfulEarlyProjectionDoesNotFenceAnotherAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		m := risk.NewManager(risk.Limits{})
		l := &ledger.Ledger{Risk: m, Orders: new(receiptStore)}
		key := orderstore.Key{ClientOrderID: "pending", Provider: "demo", Symbol: "X-Y"}
		if err := m.Restore(orderstore.Exposure{Open: []orderstore.Reservation{{Key: key, OriginID: "origin", State: "PENDING", Side: "Buy", Type: "Market", Price: "10", Quantity: "1", Filled: "0"}}}); err != nil {
			t.Fatal(err)
		}
		before := m.Generation()
		complete := make(chan error, 1)
		err := l.Place(ctx, key, "wallet", func(bind func(string) error) error {
			go func() {
				p := schema.ExecReportPayload{ClientOrderID: key.ClientOrderID, ExchangeOrderID: "42", State: schema.ExecReportStateCANCELLED, Quantity: "1", FilledQuantity: "0", Side: schema.TradeSideBuy, OrderType: schema.OrderTypeMarket, Timestamp: time.Now()}
				complete <- l.Apply(ctx, &schema.Event{Type: schema.EventTypeExecReport, Provider: key.Provider, Symbol: key.Symbol, Payload: p})
			}()
			synctest.Wait()
			return bind("42")
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := <-complete; err != nil {
			t.Fatal(err)
		}
		if _, s := m.Snapshot(); s.Reservations != 0 || s.Halted || m.Generation() != before {
			t.Fatal("ordinary early receipt invalidated unrelated permits", s, m.Generation(), before)
		}
	})
}
