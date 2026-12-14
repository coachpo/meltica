package spot_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/outboxstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	json "github.com/goccy/go-json"
)

// Save a report without projecting it, as if the gateway exited immediately
// after the outbox commit. No candidate ID has reached the risk journal.
func (f *fixture) enqueueReceipt(t *testing.T, report schema.ExecReportPayload) {
	t.Helper()
	data, err := json.Marshal(schema.Event{EventID: "early", Type: schema.EventTypeExecReport, Provider: "main", Symbol: "BTC-USDT", Payload: report})
	if err != nil {
		t.Fatal(err)
	}
	_, err = postgres.NewOutboxStore(f.db).Enqueue(t.Context(), outboxstore.Event{AggregateType: "main", AggregateID: "early", EventType: string(schema.EventTypeExecReport), Payload: data})
	if err != nil {
		t.Fatal(err)
	}
}

// Run the real startup worker once. Observe the committed marker rather
// than treating the projection callback as a delivery acknowledgement.
func (f *fixture) redeliver(t *testing.T, accounts *ledger.Ledger, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var attempts int
	if err := f.db.QueryRow(ctx, "UPDATE events_outbox SET available_at=now() WHERE aggregate_id='early' AND status='pending' RETURNING attempts").Scan(&attempts); err != nil {
		t.Fatal("missing pending receipt", err)
	}
	bus := eventbus.NewDurableBus(eventbus.NewMemoryBus(eventbus.MemoryConfig{BufferSize: 1, FanoutWorkers: 1}),
		postgres.NewOutboxStore(f.db), eventbus.WithProjection(accounts.Apply), eventbus.WithReplayInterval(time.Hour))
	defer bus.Close()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		var status string
		var count int
		if err := f.db.QueryRow(ctx, "SELECT status, attempts FROM events_outbox WHERE aggregate_id='early'").Scan(&status, &count); err != nil {
			t.Fatal(err)
		}
		if count > attempts && status != "processing" {
			if count != attempts+1 || status != want {
				t.Fatalf("replayed receipt: got %s, want %s (attempt %d)", status, want, count)
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("no durable replay result", ctx.Err())
		case <-tick.C:
		}
	}
}

func (f *fixture) openAccounts(t *testing.T) {
	t.Helper()
	l := f.trades.Ledger
	gate, err := risk.Open(t.Context(), l.Risk.Limits(), postgres.NewRiskJournal(f.db))
	if err != nil {
		t.Fatal(err)
	}
	l.Risk = gate
	f.store.Store = postgres.NewOrderStore(f.db, gate.VerifyWriter)
	if err := l.Restore(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestInterruptedUnboundReplayWaitsForOriginalOrder(t *testing.T) {
	for _, same := range []bool{false, true} {
		t.Run(fmt.Sprintf("same-venue-id=%t", same), func(t *testing.T) {
			ctx := t.Context()
			f := setup(t)
			l := f.trades.Ledger
			f.openAccounts(t)
			f.onSend = schema.ErrOrderOutcomeUnknown
			if err := f.submit(t, "main", "40"); !errors.Is(err, schema.ErrOrderOutcomeUnknown) {
				t.Fatal(err)
			}
			receipt := f.report
			if same {
				receipt.State, receipt.FilledQuantity, receipt.AvgFillPrice = schema.ExecReportStateFILLED, "1", "40"
			} else {
				receipt.ExchangeOrderID, receipt.State = "43", schema.ExecReportStateCANCELLED
			}
			if err := postgres.NewContextStore(f.db, l.Risk.VerifyWriter).Delete(ctx, "bot"); err != nil {
				t.Fatal(err)
			}
			f.enqueueReceipt(t, receipt)
			if err := l.Risk.Close(ctx, false); err != nil {
				t.Fatal(err)
			}
			f.openAccounts(t)
			defer func() {
				if err := l.Risk.Close(ctx, true); err != nil {
					t.Error(err)
				}
			}()
			debit := funds.Intent{Route: funds.Route{From: funds.Spot, To: funds.Funding}, Provider: "alias", Amount: "1", Asset: "USDT"}
			for range 2 {
				f.redeliver(t, l, "pending")
				rows, err := f.store.OpenOrders(ctx, nil)
				if err != nil || len(rows) != 1 || rows[0].State != "PENDING" || rows[0].OriginID != f.origin || rows[0].ExternalReference != "" {
					t.Fatal("receipt authenticated itself", rows, err)
				}
				if _, s := l.Risk.Snapshot(); s.PendingProjections != 1 || s.Reservations != 1 || !s.Halted {
					t.Fatal("lost unknown debit", s)
				}
				if _, err := f.funds.Preview(ctx, debit); !errors.Is(err, funds.ErrReserved) {
					t.Fatal("unknown funds available", err)
				}
				if fills, err := f.store.ListExecutions(ctx, orderstore.ExecutionQuery{}); err != nil || len(fills) != 0 {
					t.Fatal("unverified fill", fills, err)
				}
			}
			f.known = true
			marker, reserved, executions := "quarantined", 1, 0
			if same {
				f.report = receipt
				marker, reserved, executions = "delivered", 0, 1
			}
			result, err := f.trades.Reconcile(ctx, "alias", f.venue)
			if err != nil || result.Unresolved != 0 || len(result.Orders) != 1 || result.Orders[0].State != string(f.report.State) {
				t.Fatal("lookup", result, err)
			}
			f.redeliver(t, l, marker)
			if _, s := l.Risk.Snapshot(); s.PendingProjections != 0 || s.Reservations != reserved || !s.Halted {
				t.Fatal("wrong post-lookup gate", s)
			}
			if _, err := f.funds.Preview(ctx, debit); err != nil {
				t.Fatal("verified debit remains blocked", err)
			}
			fills, err := f.store.ListExecutions(ctx, orderstore.ExecutionQuery{})
			if err != nil || len(fills) != executions || (same && fills[0].OriginID != f.origin) || f.writes != 1 || f.issued != 0 || f.lookups != 1 {
				t.Fatal(fills, err, f.writes, f.issued, f.lookups)
			}
		})
	}
}

// The regular connection pool can outlive the session that owns the
// checkpoint. Such a process must leave the outbox for its successor.
func TestSupersededWriterCannotConsumeAnAccountReceipt(t *testing.T) {
	ctx := t.Context()
	f := setup(t)
	f.openAccounts(t)
	old := f.trades.Ledger
	if err := f.submit(t, "main", "40"); err != nil {
		t.Fatal(err)
	}
	if err := f.project(ctx, f.report); err != nil {
		t.Fatal(err)
	}
	filled := f.report
	filled.State, filled.FilledQuantity, filled.AvgFillPrice = schema.ExecReportStateFILLED, "1", "40"
	f.enqueueReceipt(t, filled)
	if err := old.Risk.Close(ctx, false); err != nil {
		t.Fatal(err)
	}
	gate, err := risk.Open(ctx, old.Risk.Limits(), postgres.NewRiskJournal(f.db))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := gate.Close(ctx, true); err != nil {
			t.Error(err)
		}
	}()
	if err := postgres.NewContextStore(f.db, gate.VerifyWriter).CheckRestoreSettled(ctx); err != nil {
		t.Fatal(err)
	}
	next := &ledger.Ledger{Risk: gate, Orders: postgres.NewOrderStore(f.db, gate.VerifyWriter)}
	if err := next.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	f.redeliver(t, old, "pending")
	exposure, err := next.Orders.LoadExposure(ctx)
	if err != nil || len(exposure.Open) != 1 || len(exposure.Positions) != 0 {
		t.Fatal("stale writer changed exposure", exposure, err)
	}
	if _, s := gate.Snapshot(); s.Reservations != 1 || s.PendingProjections != 1 || !s.Halted {
		t.Fatal("order not held for recovery", s)
	}
	f.redeliver(t, next, "delivered")
	exposure, err = next.Orders.LoadExposure(ctx)
	if err != nil || len(exposure.Open) != 0 || !funds.SameAmount(exposure.Positions["BTC-USDT"], "1") {
		t.Fatal("missing position", exposure, err)
	}
	if _, s := gate.Snapshot(); s.Reservations != 0 || s.PendingProjections != 0 || !s.Halted {
		t.Fatal("bad recovery", s)
	}
	rows, err := next.Orders.ListExecutions(ctx, orderstore.ExecutionQuery{})
	if err != nil || len(rows) != 1 || rows[0].OriginID != f.origin || f.writes != 1 || f.issued != 0 {
		t.Fatal(rows, err, f.writes, f.issued)
	}
}
