package httpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/app/spending"
	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
	json "github.com/goccy/go-json"
	"github.com/google/uuid"
)

// This closed fixture does not construct an exchange client or start a
// provider. The HTTP handler, lifecycle, approvals and database are real.
type journalAccount struct{ reads, writes, checks atomic.Int32 }

func (a *journalAccount) Inspect(context.Context) (funds.Account, error) {
	a.reads.Add(1)
	return funds.Account{UID: "1234567890", Profile: funds.Profile{Venue: "okx", Mode: "spot", SpotPermission: funds.Conditional, TransferPermission: funds.Conditional, Wallets: []string{"funding", "trading"}, Routes: []funds.Route{{From: "funding", To: "trading"}}}}, nil
}
func (a *journalAccount) Available(context.Context, string, string) (funds.Allowance, error) {
	return funds.Allowance{Available: "2.500000000000000001", Basis: "availBal"}, nil
}
func (a *journalAccount) Issue(context.Context, funds.Terms) funds.Outcome {
	a.writes.Add(1)
	return funds.Outcome{State: funds.Pending, VenueID: "987654321123456789"}
}
func (a *journalAccount) Lookup(context.Context, funds.Record) (funds.Outcome, error) {
	a.checks.Add(1)
	return funds.Outcome{State: funds.Succeeded, VenueID: "987654321123456789"}, nil
}

func TestTransferControlIsBoundToOneApprovalAndSurvivesRestart(t *testing.T) {
	db := testpostgres.New(t)
	_, providers, instances := newContextBackupRestoreServer(t)
	wallet := new(journalAccount)
	writer := postgres.NewRiskJournal(db)
	gate, err := risk.Open(t.Context(), risk.Limits{}, writer)
	if err != nil {
		t.Fatal(err)
	}
	// A trading halt is not a loss of ownership, and must not prevent
	// an independent operator from funding this account.
	if _, err := gate.HaltOrders(); err != nil {
		t.Fatal(err)
	}
	providers.Registry().RegisterWallet("stub", []string{"api_key", "api_secret"}, func(map[string]string) funds.Client { return wallet })
	api := func(token string, enabled bool) http.Handler {
		return NewHandler(config.AppConfig{APIServer: config.APIServerConfig{AuthToken: token, ManualTransfers: enabled}}, Services{Providers: providers, Instances: instances, Transfers: spending.New(postgres.NewTransferStore(db), gate.PendingIDs, gate.VerifyWriter)})
	}
	h := api("", false)
	ctx := t.Context()
	serve := func(method, path, raw string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(raw))
		captureReview(h, req)
		if auth {
			req.Header.Set("Authorization", "Bearer fixture")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	call := func(method, path, raw string, want int) string {
		t.Helper()
		rec := serve(method, path, raw, want != 401)
		if rec.Code != want {
			t.Fatalf("%s %s => %d (want %d): %s", method, path, rec.Code, want, rec.Body.String())
		}
		reply := rec.Body.String()
		for _, hidden := range []string{"test-identity", "test-material", "1234567890", "claim_hash", "owner_key", "api_secret", `"claim":`, `"owner":`} {
			if strings.Contains(reply, hidden) {
				t.Fatal("sensitive value exposed")
			}
		}
		return reply
	}
	const inspect = `{"provider":"desk"}`
	const payload = `{"provider":"desk","from":"funding","to":"trading","amount":"2.000000000000000001","asset":"USDT"}`
	const secret = `{"api_key":"test-identity","api_secret":"test-material"}`
	if got := call("GET", "/transfers/status", "", 200); !strings.Contains(got, `"enabled":false`) {
		t.Fatal(got)
	}
	call("GET", "/transfers", "", 403)
	call("POST", "/transfers/inspect", inspect, 403)
	h = api("fixture", false)
	call("POST", "/transfers/review", payload, 403)
	h = api("fixture", true)
	for _, path := range []string{"/transfers/review", "/transfers/inspect", "/transfers", "/transfers/absent/check"} {
		call("POST", path, inspect, 401)
	}
	call("GET", "/transfers", "", 401)
	call("GET", "/transfers/absent", "", 401)
	call("POST", "/transfers/inspect", inspect, 404)
	create := func(name, settings string, want int) string {
		t.Helper()
		return call("POST", "/providers", fmt.Sprintf(`{"name":"%s","adapter":{"identifier":"stub","config":%s},"enabled":false}`, name, settings), want)
	}
	create("desk", `{"api_key":"test-identity"}`, 400)
	if got := create("desk", "{}", 202); !strings.Contains(got, `"credentialsConfigured":false`) {
		t.Fatal(got)
	}
	call("POST", "/transfers/inspect", inspect, 409)
	call("PUT", "/providers/desk", `{"adapter":{"identifier":"stub","config":{"api_secret":"test-material"}},"enabled":false}`, 400)
	if got := call("PUT", "/providers/desk", `{"adapter":{"identifier":"stub","config":`+secret+`},"enabled":false}`, 200); !strings.Contains(got, `"credentialsConfigured":true`) {
		t.Fatal(got)
	}
	create("alias", secret, 202)
	call("POST", instancesPath, createInstancePayload("dependent", "alias"), 201)
	if wallet.reads.Load() != 0 || wallet.writes.Load() != 0 {
		t.Fatal("implicit private action")
	}
	profile := call("POST", "/transfers/inspect", inspect, 200)
	if !strings.Contains(profile, `"id":"dependent"`) || !strings.Contains(profile, `"provider":"alias"`) {
		t.Fatal("missed same-key dependency", profile)
	}
	call("POST", "/transfers/review", strings.Replace(payload, "trading", "external", 1), 422)
	call("POST", "/transfers/review", strings.Replace(payload, "2.000000000000000001", "2.500000000000000002", 1), 409)
	call("POST", "/transfers/review", strings.Replace(payload, "2.000000000000000001", "1e-8", 1), 400)
	call("POST", "/transfers/review", strings.Replace(payload, `"asset"`, `"address":"unsupported","asset"`, 1), 400)
	old := call("POST", "/transfers/review", payload, 200)
	call("PUT", instanceDetailPrefix+"dependent", strings.Replace(createInstancePayload("dependent", "alias"), "BTC-USDT", "ETH-USDT", 1), 200)
	call("POST", "/transfers", `{"review":`+old+`,"confirm":true}`, 409)
	if wallet.writes.Load() != 0 {
		t.Fatal("old approval used after same-ID replacement")
	}
	reviewed := call("POST", "/transfers/review", payload, 200)
	var v funds.Review
	if err := json.Unmarshal([]byte(reviewed), &v); err != nil || len(v.Proof) != 64 || v.Available != "2.500000000000000001" {
		t.Fatal("incomplete preview", err)
	}
	approved := `{"review":` + reviewed + `,"confirm":true}`
	call("POST", "/transfers", strings.Replace(approved, `"confirm":true`, `"confirm":false`, 1), 400)
	call("POST", "/transfers", strings.Replace(approved, "2.000000000000000001", "2.0", 1), 409)
	call("POST", "/transfers", strings.Replace(approved, `"confirm":true`, `"confirm":false,"Confirm":true`, 1), 400)
	if wallet.writes.Load() != 0 {
		t.Fatal("preflight sent a transfer")
	}
	start := make(chan struct{})
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() {
			<-start
			rec := serve("POST", "/transfers", approved, true)
			var r funds.Record
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &r) != nil || r.ID != v.ID || r.Amount != "2.000000000000000001" || r.State == funds.Succeeded {
				t.Error("wrong confirmation result", rec.Code)
			}
		})
	}
	close(start)
	group.Wait()
	if wallet.writes.Load() != 1 || wallet.checks.Load() != 0 {
		t.Fatal("duplicate or automatic transfer", wallet.writes.Load())
	}
	path := "/transfers/" + v.ID
	h = api("fixture", true)
	if got := call("POST", "/transfers", approved, 200); !strings.Contains(got, `"state":"pending"`) || !strings.Contains(got, `"journalVersion":"3"`) || strings.Contains(got, v.Proof) {
		t.Fatal("missing pending state, wrong journal version or proof leaked")
	}
	call("POST", "/transfers", strings.Replace(approved, "USDT", "BTC", 1), 409)
	call("POST", path+"/check", `{"amount":"5"}`, 400)
	call("POST", path+"/check", "", 400)
	call("POST", path+"/check", `{"scope":"other"}`, 400)
	if got := call("POST", path+"/check", `{"scope":"local"}`, 200); !strings.Contains(got, `"state":"pending"`) || wallet.checks.Load() != 0 {
		t.Fatal("local check sent signed lookup", got)
	}
	if got := call("POST", path+"/check", `{"scope":"exchange"}`, 200); !strings.Contains(got, `"state":"succeeded"`) || !strings.Contains(got, `"journalVersion":"4"`) {
		t.Fatal("no confirmed result or settlement version")
	}
	call("POST", path+"/check", `{"scope":"exchange"}`, 200)
	if wallet.checks.Load() != 1 || wallet.writes.Load() != 1 {
		t.Fatal("repeated terminal action")
	}
	orphan := call("POST", "/transfers/review", payload, 200)
	// Lose only the original session. The old handler still owns the
	// regular SQL pool, but another gateway has acquired the exclusive gate.
	if err := writer.Close(ctx, false); err != nil {
		t.Fatal(err)
	}
	successor := postgres.NewRiskJournal(db)
	if _, err := successor.Open(ctx); err != nil {
		t.Fatal(err)
	}
	var abandoned funds.Review
	if err := json.Unmarshal([]byte(orphan), &abandoned); err != nil {
		t.Fatal(err)
	}
	// The new owner has already verified the alias before replacing it.
	if rows, err := postgres.NewTransferStore(db).Unresolved(ctx, []string{"desk"}); err != nil || len(rows) != 0 {
		t.Fatal("unexpected outstanding claim", err)
	}
	refused := serve("POST", "/transfers", `{"review":`+orphan+`,"confirm":true}`, true)
	if refused.Code != 500 || !strings.Contains(refused.Body.String(), funds.ErrStorage.Error()) || wallet.writes.Load() != 1 || wallet.checks.Load() != 1 {
		t.Errorf("stale writer must be rejected before claim: %d writes=%d", refused.Code, wallet.writes.Load())
	}
	if row := serve("GET", "/transfers/"+abandoned.ID, "", true); row.Code != 404 {
		t.Errorf("the superseded session created a journal entry: %d", row.Code)
	}
	call("GET", path, "", 200)
	if err := successor.Close(ctx, false); err != nil {
		t.Fatal(err)
	}
	call("DELETE", "/providers/desk", "", 200)
	h = api("fixture", false)
	call("POST", path+"/check", "", 403)
	for _, url := range []string{path, "/transfers?provider=desk"} {
		got := call("GET", url, "", 200)
		if !strings.Contains(got, `"venueId":"987654321123456789"`) || !strings.Contains(got, `"state":"succeeded"`) || !strings.Contains(got, `"journalVersion":"4"`) {
			t.Fatal("lost historical result")
		}
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM internal_transfers WHERE state='succeeded' AND terms->>'amount'='2.000000000000000001' AND NOT (terms ? 'proof')`).Scan(&count); err != nil || count != 1 {
		t.Fatal("journal mismatch", count, err)
	}
}

func TestTransferJournalFindsUnresolvedRequestsBeyondRecentHistory(t *testing.T) {
	ctx := t.Context()
	db := testpostgres.New(t)
	store := postgres.NewTransferStore(db)
	h := NewHandler(config.AppConfig{APIServer: config.APIServerConfig{AuthToken: "test-key"}}, Services{Transfers: spending.New(store, nil, nil)})
	var oldest string
	for i := range 106 {
		r := funds.Record{Terms: funds.Terms{ID: uuid.NewString(), Venue: "okx", Intent: funds.Intent{Provider: "retired", Asset: "BTC"}}, Owner: "isolated", Requested: int64(i + 1), Version: 1}
		if ok, err := store.ClaimWithWriter(ctx, r, context.Context.Err); err != nil || !ok {
			t.Fatal(err)
		}
		if i == 0 {
			oldest = r.ID
			continue
		}
		r.State = funds.Failed
		if ok, err := store.Update(ctx, r); err != nil || !ok {
			t.Fatal(err)
		}
	}
	get := func(filter string, count int, more bool) []funds.Record {
		t.Helper()
		res := serveJSONRequest(h, http.MethodGet, "/transfers"+filter, "", "test-key")
		var page struct {
			Transfers []funds.Record `json:"transfers"`
			More      bool           `json:"more"`
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &page) != nil || len(page.Transfers) != count || page.More != more {
			t.Fatal("wrong page", res.Code, len(page.Transfers), page.More)
		}
		return page.Transfers
	}
	get("", 25, true)
	if get("?state=unresolved&provider=retired&q=btc", 1, false)[0].ID != oldest || get("?limit=10&offset=100", 6, false)[5].ID != oldest {
		t.Fatal("lost older claim")
	}
	get("?state=succeeded", 0, false)
	for _, key := range []string{"state=bad", "limit=-1", "offset=-1"} {
		if res := serveJSONRequest(h, http.MethodGet, "/transfers?"+key, "", "test-key"); res.Code != 400 {
			t.Fatal(key, res.Code)
		}
	}
}
