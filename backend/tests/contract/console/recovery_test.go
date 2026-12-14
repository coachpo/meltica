package console_test

import (
	"testing"

	"github.com/coachpo/meltica/internal/app/control"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/app/spot"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/google/uuid"
)

// A restore can retire a strategy in PostgreSQL before its receipt is
// lost. Dynamic connections stop; a configured account can still verify
// its original orders. This test has no venue capable of submitting.
func TestReconcileRetiredOrderThroughConfiguredAccountDuringRestoreFreeze(t *testing.T) {
	token := uuid.NewString()
	api := newConsole(t, t.Context(), token, "", consoleScenario{configuredAccount: true, loseRestore: true})
	request := consoleRequest(t, api, token)
	const account = "/providers/fixture-account"
	var baseline struct {
		Revision          string
		Baseline, Running bool
	}
	request("GET", account, nil, "", 200, &baseline)
	if !baseline.Baseline || !baseline.Running || baseline.Revision == "" {
		t.Fatal("configured reader unavailable")
	}
	var definition struct{ OriginID string }
	request("GET", "/strategy/instances/wallet-user", nil, "", 200, &definition)
	var doc control.Backup
	request("GET", "/context/backup", nil, "", 200, &doc)
	if len(doc.Providers) != 1 || doc.Providers[0].Name != "fixture-books" || len(doc.Lambdas) != 2 || definition.OriginID == "" {
		t.Fatal("unexpected backup scope")
	}
	doc.Lambdas = doc.Lambdas[:0]
	var state struct{ Revision string }
	request("GET", "/control/revision", nil, "", 200, &state)
	var failure struct{ Error string }
	request("POST", "/context/backup", doc, state.Revision, 503, &failure)
	if failure.Error != "context_restore_unverified" {
		t.Fatal("expected a lost restore receipt", failure)
	}
	var halt risk.State
	request("POST", "/risk/halt", map[string]bool{"confirm": true}, "", 200, &halt)
	if !halt.Halted || halt.Reservations != 2 {
		t.Fatal("missing halt or reservations", halt)
	}
	type orders struct{ Orders []orderstore.OrderRecord }
	read := func() orderstore.OrderRecord {
		t.Helper()
		var rows orders
		request("GET", "/orders?provider=fixture-account&archived=true", nil, "", 200, &rows)
		if len(rows.Orders) != 1 {
			t.Fatal("original order missing", len(rows.Orders))
		}
		row := rows.Orders[0]
		if row.OriginID != definition.OriginID || row.RetiredAt == nil || row.ClientOrderID != "checked-fixture" {
			t.Fatal("order changed origin")
		}
		return row
	}
	before := read()
	if before.State != "PENDING" {
		t.Fatal("fixture order already settled", before.State)
	}
	input := map[string]any{"confirm": true, "provider": "fixture-account", "revision": baseline.Revision}
	for range 2 {
		var result spot.Result
		request("POST", "/risk/reconcile", input, "", 200, &result)
		if result.Unresolved != 0 || len(result.Orders) != 1 || result.Orders[0].ClientOrderID != before.ClientOrderID || result.Orders[0].State != "ACK" {
			t.Fatal("lookup did not verify original order", result)
		}
		after := read()
		if after.ID != before.ID || after.State != "ACK" || after.ExternalReference != "172" {
			t.Fatal("wrong committed status")
		}
	}
	var gate struct{ State risk.State }
	request("GET", "/risk/limits", nil, "", 200, &gate)
	if !gate.State.Halted || gate.State.Reservations != 2 || gate.State.Unconfirmed != 1 {
		t.Fatal("lookup lost another hold or lifted the halt", gate.State)
	}
	var current struct{ ContextState string }
	request("GET", "/control/revision", nil, "", 200, &current)
	if current.ContextState != "restore_unverified" {
		t.Fatal("lookup unexpectedly cleared the freeze", current)
	}
	var dynamic struct{ Running bool }
	request("GET", "/providers/fixture-books", nil, "", 200, &dynamic)
	if dynamic.Running {
		t.Fatal("dynamic connection restarted")
	}
}
