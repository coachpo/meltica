package httpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	json "github.com/goccy/go-json"
	"github.com/google/uuid"

	"github.com/coachpo/meltica/internal/app/control"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/app/spending"
	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/pool"
)

type faultJournal struct {
	funds.Store
	unavailable bool
	reads       int
}

func (j *faultJournal) Unresolved(ctx context.Context, names []string) ([]funds.Record, error) {
	j.reads++
	if j.unavailable {
		return nil, errors.New("private-storage-diagnostic")
	}
	return j.Store.Unresolved(ctx, names)
}

type reviewFixture struct {
	*progressGateway
	ledger *faultJournal
	wallet *journalAccount
	t      *testing.T
}

func newReviewFixture(t *testing.T, enabled bool) *reviewFixture {
	t.Helper()
	g := newProgressGateway(t)
	ledger := &faultJournal{Store: g.journal}
	w := new(journalAccount)
	g.providers.Registry().RegisterWallet("stub", []string{"api_key", "api_secret"}, func(map[string]string) funds.Client { return w })
	g.Handler = NewHandler(config.AppConfig{APIServer: config.APIServerConfig{AuthToken: "operator", ManualTransfers: enabled}}, Services{Providers: g.providers, Instances: g.instances, Snapshots: g.store, Transfers: spending.New(ledger, func() []string { return nil }, func(context.Context) error { return nil })})
	f := &reviewFixture{progressGateway: g, ledger: ledger, wallet: w, t: t}
	for _, name := range []string{"desk", "other"} {
		f.call("POST", providersPath, `{"name":"`+name+`","adapter":{"identifier":"stub","config":{"api_key":"test-key","api_secret":"test-secret"}},"enabled":false}`, "", "", 202)
	}
	return f
}

func (f *reviewFixture) call(method, path, body, revision, review string, want int) string {
	f.t.Helper()
	r := httptest.NewRequestWithContext(f.t.Context(), method, path, strings.NewReader(body))
	if revision != "" {
		r.Header.Set("X-Meltica-Revision", revision)
	}
	if review != "" {
		r.Header.Set("X-Meltica-Transfer-Review", review)
	}
	r.Header.Set("Authorization", "Bearer operator")
	w := httptest.NewRecorder()
	f.ServeHTTP(w, r)
	raw := w.Body.String()
	if w.Code != want || strings.Contains(raw, "private-") || strings.Contains(raw, "test-secret") || strings.Contains(raw, "test-key") {
		f.t.Fatalf("%s %s: got %d want %d (sensitive=%v)", method, path, w.Code, want, strings.Contains(raw, "private-"))
	}
	return raw
}

func (f *reviewFixture) revision() string {
	f.t.Helper()
	var reply struct{ Revision string }
	if err := json.Unmarshal([]byte(f.call("GET", "/control/revision", "", "", "", 200)), &reply); err != nil || reply.Revision == "" {
		f.t.Fatal("revision", err)
	}
	return reply.Revision
}
func (f *reviewFixture) hold(name string, i int) funds.Record {
	f.t.Helper()
	row := funds.Record{Terms: funds.Terms{
		Intent: funds.Intent{Provider: name, Route: funds.Route{From: "funding", To: "trading"}, Asset: fmt.Sprintf("ASSET%d", i), Amount: "1.01"},
		ID:     uuid.NewString(), Venue: "okx", Account: "masked", Checked: 1, Expires: 500, Mode: "spot", Dependents: []funds.Dependency{},
	}, Owner: "private-identity", Claim: "private-claim", Requested: 2, Updated: 2, Version: 1}
	if ok, err := f.ledger.ClaimWithWriter(f.t.Context(), row, context.Context.Err); !ok || err != nil {
		f.t.Fatal("claim", err)
	}
	return row
}
func (f *reviewFixture) advance(row funds.Record, state string) funds.Record {
	f.t.Helper()
	row.State, row.Code = state, ""
	if state == funds.Succeeded {
		row.VenueID = "evidence"
	}
	if ok, err := f.ledger.Update(f.t.Context(), row); err != nil || !ok {
		f.t.Fatal("advance", err)
	}
	row.Version++
	return row
}

func (f *reviewFixture) review(name string, count int) string {
	f.t.Helper()
	raw := f.call("GET", "/transfers/impact?provider="+name, "", "", "", 200)
	var data struct {
		Providers []string
		Transfers []struct{ ID, Provider, Asset, Amount, State, ReviewKey string }
	}
	if err := json.Unmarshal([]byte(raw), &data); err != nil || len(data.Transfers) != count || !slices.Equal(data.Providers, []string{name}) || data.Transfers == nil {
		f.t.Fatalf("wrong impact: providers=%v count=%d err=%v", data.Providers, len(data.Transfers), err)
	}
	var keys []string
	for _, row := range data.Transfers {
		if row.Provider != name || row.Amount != "1.01" || row.ID == "" || row.Asset == "" || len(row.ReviewKey) != 64 || row.State != funds.Pending && row.State != funds.Unknown {
			f.t.Fatal("incomplete or misdirected impact")
		}
		keys = append(keys, row.ReviewKey)
	}
	if len(keys) == 0 {
		return "none"
	}
	return strings.Join(keys, ",")
}

const replaceAccount = `{"enabled":false,"adapter":{"identifier":"stub","config":{"api_key":"next","api_secret":"new"}}}`
const keepAccount = `{"enabled":false,"adapter":{"identifier":"stub","config":{"depth":42}}}`

func TestTransferImpactRejectsOnlyNewHoldsOnAffectedAlias(t *testing.T) {
	f := newReviewFixture(t, true)
	rev := f.revision()
	var oldest funds.Record
	for i := range 201 {
		item := f.hold("desk", i)
		if i == 0 {
			oldest = item
		}
	}
	seen := f.review("desk", 201)
	f.advance(oldest, funds.Succeeded)
	fresh := f.hold("desk", 202)
	f.call("DELETE", "/providers/desk", "", rev, seen, 412)
	f.call("PUT", "/providers/desk", replaceAccount, rev, seen, 412)
	f.call("PUT", "/providers/desk", `{"clearCredentials":true,"enabled":false,"adapter":{"identifier":"stub","config":{}}}`, rev, seen, 412)
	f.call("DELETE", "/providers/desk", "", rev, fresh.ID, 412)
	if rev != f.revision() || !f.providers.HasProvider("desk") || f.wallet.writes.Load() != 0 || f.wallet.checks.Load() != 0 {
		t.Fatal("stale review mutated runtime or used the venue")
	}
	// Same count and amount. Re-review, then let one row advance and an
	// unrelated alias of the same key acquire a hold.
	seen = f.review("desk", 201)
	f.advance(fresh, funds.Pending)
	f.hold("other", 0)
	f.call("DELETE", "/providers/desk", "", rev, seen, 200)
	if _, err := f.ledger.Get(t.Context(), fresh.ID); err != nil {
		t.Fatal("removed journal entry", err)
	}
}

func TestTransferImpactUnavailableDoesNotFreezeOtherControls(t *testing.T) {
	f := newReviewFixture(t, false)
	rev := f.revision()
	f.hold("desk", 1)
	seen := f.review("desk", 1)
	status := f.call("GET", "/transfers/status", "", "", "", 200)
	if !strings.Contains(status, `"enabled":false`) || !strings.Contains(status, `"history":true`) {
		t.Fatal(status)
	}
	f.ledger.unavailable = true
	for _, req := range []struct{ method, path, body string }{
		{"GET", "/transfers/impact?provider=desk", ""},
		{"DELETE", "/providers/desk", ""},
		{"PUT", "/providers/desk", replaceAccount},
	} {
		message := f.call(req.method, req.path, req.body, rev, seen, 503)
		if !strings.Contains(message, `"error":"transfer_review_unavailable"`) {
			t.Fatal("unreadable journal misreported")
		}
	}
	if rev != f.revision() {
		t.Fatal("a rejected review invalidated unrelated approvals")
	}
	reads := f.ledger.reads
	f.call("PUT", "/providers/other", keepAccount, rev, "", 200)
	f.call("PUT", "/providers/desk", keepAccount, f.revision(), "", 200)
	if reads != f.ledger.reads {
		t.Fatal("settings-only operation read the transfer journal")
	}
	f.ledger.unavailable = false
	// Acknowledgments from before the independent edits cannot carry over.
	f.call("DELETE", "/providers/desk", "", f.revision(), seen, 412)
	seen = f.review("desk", 1)
	f.call("PUT", "/providers/desk", replaceAccount, f.revision(), seen, 200)
}

func TestRestoreVerifiesAffectedTransfersBeforeStoppingAnything(t *testing.T) {
	f := newReviewFixture(t, true)
	ctx := t.Context()
	if _, err := f.providers.StartProvider(ctx, "desk"); err != nil {
		t.Fatal(err)
	}
	f.call("POST", instancesPath, createInstancePayload("worker", "desk"), f.revision(), "", 201)
	if err := f.instances.Start(ctx, "worker"); err != nil {
		t.Fatal(err)
	}
	rev := f.revision()
	before, _ := f.instances.Instance("worker")
	prior, _ := f.providers.ProviderMetadataFor("desk")
	empty, err := json.Marshal(control.Backup{Providers: []config.ProviderSpec{contextBackupProviderSpec("other")}, Lambdas: []config.LambdaSpec{}, Risk: f.instances.RiskLimits().Config()})
	if err != nil {
		t.Fatal(err)
	}
	approval := f.review("desk", 0)
	f.hold("desk", 1)
	f.store.failures = map[string]error{}
	f.store.providerWrites = nil
	f.call("POST", contextBackupPath, string(empty), rev, approval, 412)
	f.ledger.unavailable = true
	f.call("POST", contextBackupPath, string(empty), rev, approval, 503)
	after, _ := f.instances.Instance("worker")
	live, _ := f.providers.ProviderMetadataFor("desk")
	if rev != f.revision() || len(f.store.providerWrites)+len(f.store.instanceStops) != 0 || !after.Running || before.OriginID != after.OriginID || !live.Running || prior.Revision != live.Revision {
		t.Fatal("restore began before local transfer review")
	}
	f.ledger.unavailable = false
	approval = f.review("desk", 1)
	f.hold("other", 2)
	f.call("POST", contextBackupPath, string(empty), rev, approval, 200)
	if f.providers.HasProvider("desk") || f.wallet.writes.Load() != 0 || f.wallet.checks.Load() != 0 {
		t.Fatal("incorrect restore or signed call")
	}
}

func TestTransferImpactScopeAndRecovery(t *testing.T) {
	f := newReviewFixture(t, true)
	if r := serveControlPlaneInventoryRequest(f, "GET", "/transfers/impact?provider=desk", ""); r.Code != 401 {
		t.Fatal("unprotected transfer impact", r.Code)
	}
	for _, path := range []string{"/transfers/impact", "/transfers/impact?provider=", "/transfers/impact?provider=desk&provider=desk", "/transfers/impact?provider=desk&state=pending"} {
		f.call("GET", path, "", "", "", 400)
	}
	initial := f.revision()
	row := f.hold("desk", 1)
	f.call("DELETE", "/providers/desk", "", initial, "", 428)
	f.call("GET", "/transfers/impact?provider=desk&provider=other", "", "", "", 200)
	// A public edit, an unchanged credential group and a same-account
	// restore do not consume the credentials of the reviewed account.
	f.ledger.unavailable = true
	before := f.ledger.reads
	f.call("PUT", "/providers/desk", `{"enabled":false,"adapter":{"identifier":"stub","config":{"api_key":"test-key","api_secret":"test-secret"}}}`, initial, "", 200)
	copy := f.call("GET", contextBackupPath, "", "", "", 200)
	f.call("POST", contextBackupPath, copy, f.revision(), "", 200)
	if f.ledger.reads != before {
		t.Fatal("unchanged credentials read a broken journal")
	}
	// Explicit stop and local reconciliation remain available.
	f.call("POST", "/providers/desk/start", "", f.revision(), "", 202)
	waitForProviderRunning(t, f.providers, "desk")
	f.call("POST", "/providers/desk/stop", "", f.revision(), "", 200)
	checked := f.call("POST", "/transfers/"+row.ID+"/check", `{"scope":"local"}`, "", "", 200)
	if !strings.Contains(checked, `"code":"not_sent"`) || f.wallet.writes.Load()+f.wallet.checks.Load() != 0 {
		t.Fatal("local recovery was blocked or issued an account request")
	}
	f.ledger.unavailable = false
	f.call("DELETE", "/providers/desk", "", f.revision(), "none", 200)
}

func TestTransferImpactTracksAdapterChangesAndOriginalNames(t *testing.T) {
	f := newReviewFixture(t, true)
	f.providers.Registry().Register("alternate", func(context.Context, *pool.PoolManager, map[string]any) (provider.Instance, error) {
		return nil, errors.New("must remain stopped")
	})
	first := f.hold("desk", 1)
	other := f.hold("other", 1)
	rev := f.revision()
	deskKeys := f.review("desk", 1)
	otherKeys := f.review("other", 1)
	f.call("PUT", "/providers/desk", `{"enabled":false,"adapter":{"identifier":"alternate","config":{}}}`, rev, otherKeys, 412)
	f.call("PUT", "/providers/desk", `{"enabled":false,"adapter":{"identifier":"stub","config":{"api_secret":"changed"}}}`, rev, otherKeys, 412)
	payload, err := json.Marshal(control.Backup{Providers: []config.ProviderSpec{{Name: "desk", Adapter: "alternate", Config: map[string]any{}}}, Lambdas: []config.LambdaSpec{}, Risk: f.instances.RiskLimits().Config()})
	if err != nil {
		t.Fatal(err)
	}
	f.call("POST", contextBackupPath, string(payload), rev, deskKeys, 412)
	f.call("POST", contextBackupPath, string(payload), rev, otherKeys, 412)
	f.advance(first, funds.Succeeded)
	f.advance(other, funds.Pending)
	f.call("POST", contextBackupPath, string(payload), rev, deskKeys+","+otherKeys, 200)
	detail, ok := f.providers.ProviderMetadataFor("desk")
	if !ok || detail.Identifier != "alternate" || detail.Running || detail.CredentialsConfigured || f.providers.HasProvider("other") {
		t.Fatal("incorrect account replacement")
	}
}

func TestTransferHistoryUnavailableIsNotAnEmptyJournal(t *testing.T) {
	f := newReviewFixture(t, false)
	noJournal := NewHandler(config.AppConfig{}, Services{Providers: f.providers, Instances: f.instances})
	status := serveControlPlaneInventoryRequest(noJournal, "GET", "/transfers/status", "")
	if status.Code != 200 || !strings.Contains(status.Body.String(), `"enabled":false`) || !strings.Contains(status.Body.String(), `"history":false`) {
		t.Fatal("not configured", status.Code, status.Body)
	}
	if removed := serveControlPlaneInventoryRequest(noJournal, "DELETE", "/providers/other", ""); removed.Code != 200 {
		t.Fatal("unconfigured history blocked removal", removed.Code)
	}
	f.ledger.unavailable = true
	rev := f.revision()
	f.call("DELETE", "/providers/desk", "", rev, "none", 503)
	if !f.providers.HasProvider("desk") || f.revision() != rev {
		t.Fatal("failed review changed the configuration")
	}
	f.ledger.unavailable = false
	f.call("DELETE", "/providers/desk", "", rev, "none", 200)
}
