package risk_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/orderstore"

	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/domain/riskstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

func TestDurableOrderGateIsExclusiveAndRequiresFreshResume(t *testing.T) {
	db := testpostgres.New(t)
	ctx := t.Context()
	limits := risk.Limits{OrderThrottle: 50, OrderBurst: 20, KillSwitchEnabled: true, MaxRiskBreaches: 2}
	open := func() *risk.Manager {
		t.Helper()
		m, err := risk.Open(ctx, limits, postgres.NewRiskJournal(db))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	closeGate := func(m *risk.Manager, clean bool) {
		t.Helper()
		if err := m.Close(ctx, clean); err != nil {
			t.Fatal(err)
		}
	}
	m := open()
	px := "100"
	req := schema.OrderRequest{Provider: "local", Symbol: "X-Y", ClientOrderID: "one", Quantity: "1", Side: schema.TradeSideBuy, OrderType: schema.OrderTypeLimit, Price: &px}
	if _, err := risk.Open(ctx, limits, postgres.NewRiskJournal(db)); err == nil {
		t.Fatal("two writers")
	}
	if _, err := m.ReserveOrder(ctx, &req); err != nil {
		t.Fatal(err)
	}
	if err := m.BeforeDispatch(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	state, err := m.HaltOrders()
	if err != nil || state.Cause != "manual" || !state.Halted {
		t.Fatal(state, err)
	}
	if err := m.BeforeDispatch(ctx, "one"); !errors.Is(err, risk.ErrKillSwitchEngaged) {
		t.Fatal(err)
	}
	closeGate(m, true)
	m = open()
	_, state2 := m.Snapshot()
	if state2.Cause != "manual" || !state2.Halted || state2.Revision == state.Revision {
		t.Fatal(state2)
	}
	if _, err := m.ResumeOrders(state.Revision); !errors.Is(err, risk.ErrGateChanged) {
		t.Fatal(err)
	}
	halt, err := m.HaltOrders()
	if err != nil || halt.Revision == state2.Revision {
		t.Fatal("repeated halt allowed stale resume")
	}
	if _, err := m.ResumeOrders(halt.Revision); err != nil {
		t.Fatal(err)
	}
	req.Quantity = "0"
	if _, err := m.ReserveOrder(ctx, &req); err == nil {
		t.Fatal("invalid quantity")
	}
	closeGate(m, true)
	m = open()
	_, counted := m.Snapshot()
	if counted.BreachCount != 1 || counted.Halted {
		t.Fatal(counted)
	}
	if _, err := m.ReserveOrder(ctx, &req); err == nil {
		t.Fatal("invalid order accepted")
	}
	closeGate(m, true)
	m = open()
	m.UpdateLimits(risk.Limits{OrderThrottle: 20, OrderBurst: 3})
	_, latched := m.Snapshot()
	if !latched.Halted || latched.Cause != "automatic" || latched.BreachCount != 2 {
		t.Fatal("automatic halt lost", latched)
	}
	if _, err := m.ResumeOrders(latched.Revision); err != nil {
		t.Fatal(err)
	}
	closeGate(m, false)
	m = open()
	_, uncertain := m.Snapshot()
	if !uncertain.Halted || uncertain.Cause != "interrupted" {
		t.Fatal("unclean session automatically enabled trading")
	}
	req.Quantity = "1"
	if _, err := m.ReserveOrder(ctx, &req); !errors.Is(err, risk.ErrKillSwitchEngaged) {
		t.Fatal(err)
	}
	if _, err := m.ResumeOrders(uncertain.Revision); !errors.Is(err, risk.ErrInvalidResume) {
		t.Fatal("resumed before exposure restored", err)
	}
	if err := m.Restore(orderstore.Exposure{}); err != nil {
		t.Fatal(err)
	}
	_, uncertain = m.Snapshot()
	if _, err := m.ResumeOrders(uncertain.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReserveOrder(ctx, &req); err != nil {
		t.Fatal(err)
	}
	closeGate(m, true)
	limits.KillSwitchEnabled = false
	limits.CircuitBreaker = risk.CircuitBreaker{Enabled: true, Threshold: 1, Cooldown: time.Hour}
	m = open()
	req.Quantity = "-1"
	_, _ = m.ReserveOrder(ctx, &req)
	_, prior := m.Snapshot()
	closeGate(m, true)
	m = open()
	_, after := m.Snapshot()
	if !after.CircuitBreakerOpen || !after.CooldownUntil.Equal(*prior.CooldownUntil) {
		t.Fatal("changed cooldown on restart", prior, after)
	}
	if _, err := m.ResumeOrders(after.Revision); !errors.Is(err, risk.ErrInvalidResume) {
		t.Fatal("reset nonlatched breaker")
	}
	closeGate(m, true)
}

type uncertainGate struct {
	save, verify error
	clean        bool
}

func (g *uncertainGate) Open(context.Context) (riskstore.Checkpoint, error) {
	return riskstore.Checkpoint{Revision: "initial"}, nil
}
func (g *uncertainGate) Save(context.Context, riskstore.Checkpoint) error { return g.save }
func (g *uncertainGate) Verify(context.Context, string) error             { return g.verify }
func (g *uncertainGate) Close(_ context.Context, clean bool) error        { g.clean = clean; return nil }
func TestUnavailableCheckpointCannotEnableNewOrders(t *testing.T) {
	for _, fail := range []string{"resume", "verify", "halt"} {
		j := new(uncertainGate)
		m, err := risk.Open(t.Context(), risk.Limits{OrderThrottle: 100, OrderBurst: 10}, j)
		if err != nil {
			t.Fatal(err)
		}
		px := "1"
		req := schema.OrderRequest{Provider: "p", Symbol: "X-Y", Side: schema.TradeSideBuy, Quantity: "1", Price: &px, OrderType: schema.OrderTypeLimit, ClientOrderID: "local"}
		if _, err := m.ReserveOrder(t.Context(), &req); err != nil {
			t.Fatal(err)
		}
		offline := errors.New("offline")
		switch fail {
		case "halt":
			j.save = offline
			_, err = m.HaltOrders()
		case "resume":
			h, _ := m.HaltOrders()
			j.save = offline
			_, err = m.ResumeOrders(h.Revision)
		case "verify":
			j.verify = offline
			err = m.BeforeDispatch(t.Context(), "local")
		}
		if !errors.Is(err, risk.ErrGateStorage) {
			t.Fatal(fail, err)
		}
		_, state := m.Snapshot()
		if !state.Halted || state.Cause != "unavailable" {
			t.Fatal(fail, state)
		}
		if _, err := m.ReserveOrder(t.Context(), &req); !errors.Is(err, risk.ErrGateStorage) {
			t.Fatal(fail, err)
		}
		if err := m.Close(t.Context(), true); !errors.Is(err, risk.ErrGateStorage) || j.clean {
			t.Fatal("authorized clean shutdown after failed persistence")
		}
	}
}
