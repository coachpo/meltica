package httpserver

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/app/lab"
	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/simulation"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
	json "github.com/goccy/go-json"
	"github.com/google/uuid"
)

func TestMain(m *testing.M) { os.Exit(testpostgres.Run(m)) }

type publicFixture struct {
	archive.Source
	ticks        chan market.Point
	allowConnect chan struct{}
}

func (f *publicFixture) Discover(_ context.Context, s market.Scope) ([]market.Instrument, error) {
	return []market.Instrument{{Scope: s, Key: s.Identity("X-Y"), NativeID: "X-Y", Category: "spot", Base: "X", Quote: "Y", State: "live", Model: "spot", Feeds: []string{"trades", "1m"}, Tick: "0.1", Step: "0.1", Minimum: "0.1"}}, nil
}

func (f *publicFixture) History(_ context.Context, _ market.Instrument, w market.Window, emit func(market.Batch) error) error {
	return emit(market.Batch{Series: w.Series, Covered: []market.Span{w.Span}, Points: []market.Point{
		{Time: 1000, Sequence: 1, Origin: "fixture", Quantity: "2", Price: "100"}, {Time: 1100, Sequence: 2, Origin: "fixture", Quantity: "2", Price: "101"}, {Time: 1200, Sequence: 3, Origin: "fixture", Quantity: "1", Price: "105"},
	}})
}

func (f *publicFixture) Stream(ctx context.Context, _ market.Instrument, _ string, connected func(), emit func(market.Point) error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-f.allowConnect:
		connected()
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case p := <-f.ticks:
			if err := emit(p); err != nil {
				return err
			}
		}
	}
}

func checkReportFormats(t *testing.T, api http.Handler, report simulation.Report, saved bool) {
	t.Helper()
	for _, tc := range []struct {
		wants    string
		encoding string
		raw      bool
	}{
		{"application/gzip, application/json", "gzip, deflate", saved},
		{"application/json, APPLICATION/GZIP", "identity", saved},
		{"application/gzip;q=0, application/json", "identity", false},
		{"*/*", "identity", false},
		{`application/json, text/plain;note="a\", application/gzip, b"`, "identity", false},
		{`application/json, text/plain;note="a\", application/gzip, b", application/gzip`, "identity", saved},
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/simulations/"+report.Header.ID, nil)
		req.Header.Set("Accept", tc.wants)
		req.Header.Set("Accept-Encoding", tc.encoding)
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		mime := "application/json"
		if tc.raw {
			mime = "application/gzip"
		}
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != mime || rec.Header().Get("Content-Encoding") != "" {
			t.Fatalf("accept %s, encoding %s: %d %v", tc.wants, tc.encoding, rec.Code, rec.Header())
		}
		vary := rec.Header().Values("Vary")
		if !slices.Contains(vary, "Accept") || !slices.Contains(vary, "Accept-Encoding") || !slices.Contains(vary, "Origin") {
			t.Fatalf("incomplete Vary: %v", vary)
		}
		body := rec.Body.Bytes()
		if tc.raw {
			reader, err := gzip.NewReader(rec.Body)
			if err != nil {
				t.Fatal(err)
			}
			body, err = io.ReadAll(reader)
			if err != nil {
				t.Fatal(err)
			}
			if err := reader.Close(); err != nil {
				t.Fatal(err)
			}
		}
		var got simulation.Report
		if err := json.Unmarshal(body, &got); err != nil || !reflect.DeepEqual(got, report) {
			t.Fatalf("report differs: %v", err)
		}
	}
}

func TestPublicArchiveAndBothSimulationModesNeverUsePrivateState(t *testing.T) {
	ctx := t.Context()
	db := testpostgres.New(t)
	l, err := js.NewLoader(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	module, err := l.Store(ctx, []byte(`module.exports={metadata:{name:"buyonce",tag:"v1",displayName:"Buy once",events:["Trade"]},create({runtime}){
  let sent=false;return {onTrade(_,event){if(!sent){sent=true;runtime.submitMarketOrder(event.provider,"buy","1",event.symbol)}}}
 }}`), js.Upload{})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	source := &publicFixture{ticks: make(chan market.Point, 8), allowConnect: make(chan struct{})}
	data := archive.New(postgres.NewMarketStore(db), source)
	jobs := archive.NewJobs(ctx)
	t.Cleanup(jobs.Close)
	// The private provider, order and strategy managers are deliberately absent.
	newAPI := func() http.Handler {
		return NewHandler(config.AppConfig{APIServer: config.APIServerConfig{AuthToken: "fixture"}}, Services{
			Markets: data, Jobs: jobs, Lab: lab.New(data, postgres.NewSimulationStore(db), l.ResolveReference),
		})
	}
	api := newAPI()
	call := func(method, path, payload string, want int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(payload))
		if want != 401 {
			req.Header.Set("Authorization", "Bearer fixture")
		}
		res := httptest.NewRecorder()
		api.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s => %d (want %d): %s", method, path, res.Code, want, res.Body.String())
		}
		return res.Body.String()
	}
	launch := func(path, payload string, want int, launchIDs ...string) archive.Job {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer fixture")
		for _, launchID := range launchIDs {
			req.Header.Add(launchHeader, launchID)
		}
		out := httptest.NewRecorder()
		api.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("%s: expected %d; got %d: %s", path, want, out.Code, out.Body)
		}
		var row archive.Job
		if want == 202 {
			if err := json.Unmarshal(out.Body.Bytes(), &row); err != nil || row.LaunchID != launchIDs[0] || row.ID == "" || row.ID == row.LaunchID {
				t.Fatal("invalid correlation receipt", row, err)
			}
			if !strings.Contains(out.Body.String(), `"gaps":null`) {
				t.Fatal("queued task already claims coverage", out.Body)
			}
			if !strings.Contains(call("GET", "/markets/jobs", "", 200), row.LaunchID) {
				t.Fatal("missing launch in recent tasks")
			}
		}
		return row
	}
	requestJob := func(path, payload string) string {
		t.Helper()
		var j archive.Job
		if err := json.Unmarshal([]byte(call("POST", path, payload, 202)), &j); err != nil || j.ID == "" {
			t.Fatal(j, err)
		}
		return j.ID
	}
	wait := func(id string, finished bool) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			for _, j := range jobs.List() {
				if j.ID != id {
					continue
				}
				if j.State == "failed" {
					t.Fatal(j.Message)
				}
				if finished && j.Finished > 0 || !finished && j.State == "connecting" {
					return
				}
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("job not ready", jobs.List())
	}
	call("POST", "/markets/discover", `{"venue":"okx","segment":"SPOT"}`, 200)
	for _, path := range []string{"/markets/instruments?q=X", "/markets/instrument?key=okx:SPOT:X-Y", "/markets/inventory"} {
		call("GET", path, "", 200)
	}
	call("GET", "/markets/instruments?limit=-1", "", 400)
	call("GET", "/markets/instrument?key=missing", "", 404)
	call("GET", "/simulations/missing", "", 400)
	call("GET", "/simulations/"+uuid.NewString(), "", 404)
	call("GET", "/simulations", "", 200)
	hist := `{"key":"okx:SPOT:X-Y","feed":"trades","from":1000,"to":1300}`
	for _, route := range []string{"/markets/record", "/markets/history", "/simulations/paper", "/simulations/backtest"} {
		launch(route, hist, 400, "")
		launch(route, hist, 400, "not-an-id")
		launch(route, hist, 400, uuid.NewString(), uuid.NewString())
	}
	if len(jobs.List()) != 0 {
		t.Fatal("invalid request started a job")
	}
	launched := uuid.NewString()
	wait(launch("/markets/history", hist, 202, launched).ID, true)
	if done := call("GET", "/markets/jobs", "", 200); !strings.Contains(done, `"gaps":[]`) {
		t.Fatal("completed coverage not verified", done)
	}
	launch("/markets/history", hist, 409, launched)
	if len(jobs.List()) != 1 {
		t.Fatal("duplicate started more than once")
	}
	query := "?key=okx:SPOT:X-Y&feed=trades&from=1000&to=1301"
	if page := call("GET", "/markets/events"+query+"&limit=1", "", 200); !strings.Contains(page, `"next":`) || !strings.Contains(page, `"gaps":[{"from":1300,"to":1301}]`) {
		t.Fatal(page)
	}
	if stream := call("GET", "/markets/replay"+query, "", 200); strings.Count(stream, `"point":`) != 3 || !strings.Contains(stream, `"gap":{"from":1300`) || !strings.HasSuffix(stream, "{\"complete\":true}\n") {
		t.Fatal(stream)
	}
	call("GET", "/markets/events"+query+"&cursorTime=950&cursorId=1", "", 400)
	call("GET", "/markets/replay"+query+"&speed=-1", "", 400)

	const start = "/simulations/backtest"
	payload := `{"selector":"buyonce","config":{},"parameters":{"cash":"1000","base":"0","makerBps":"0","takerBps":"0","halfSpreadBps":"0","slippageBps":"0","participationPct":"100","maxAgeMs":10000,"leverage":1,"maintenanceBps":"40","settlementBps":"0","dataLatencyMs":0,"orderLatencyMs":0},"seed":17,"window":` + hist + "}"
	call("POST", start, payload, 401)
	call("POST", start, payload, 400)
	call("POST", start, `{"observedAt":1,`+payload[1:], 409)
	item, err := data.Store.Instrument(ctx, "okx:SPOT:X-Y")
	if err != nil {
		t.Fatal(err)
	}
	payload = fmt.Sprintf(`{"observedAt":%d,`, item.Observed) + payload[1:]
	call("POST", start, `{"selector":`, 400)
	call("POST", start, strings.Replace(payload, "{}", `{"api_key":"x"}`, 1), 422)
	call("POST", start, strings.Replace(payload, "X-Y", "unknown", 1), 404)
	call("POST", "/simulations/paper", payload, 422)
	call("POST", start, `{"contract":0,`+payload[1:], 400)
	call("POST", start, `{"contract":1,`+payload[1:], 409)
	if len(jobs.List()) != 1 {
		t.Fatal("mismatched script API started a simulation")
	}
	payload = `{"contract":2,` + payload[1:]
	for _, bad := range []string{
		strings.Replace(payload, `"maxAgeMs":10000`, `"maxAgeMs":9007199254740993`, 1),
		strings.Replace(payload, `"config":{}`, `"config":{"values":[0.1234567890123456789]}`, 1),
	} {
		call("POST", start, bad, 400)
		if len(jobs.List()) != 1 {
			t.Fatal("lossy input started a simulation")
		}
	}
	startKey := uuid.NewString()
	back := launch(start, payload, 202, startKey).ID
	wait(back, true)
	launch(start, payload, 409, startKey)
	read := func(id string) simulation.Report {
		t.Helper()
		var r simulation.Report
		if err := json.Unmarshal([]byte(call("GET", "/simulations/"+id, "", 200)), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	// No process-local cache may be required to inspect a completed run.
	api = newAPI()
	result := read(back)
	checkReportFormats(t, api, result, true)
	for _, accept := range []string{"br, gzip, deflate", "gzip;q=0"} {
		req := httptest.NewRequestWithContext(ctx, "GET", "/simulations/"+back, nil)
		req.Header.Set("Accept-Encoding", accept)
		res := httptest.NewRecorder()
		api.ServeHTTP(res, req)
		if accept == "gzip;q=0" {
			if res.Header().Get("Content-Encoding") != "" {
				t.Fatal("client declined gzip")
			}
			continue
		}
		if res.Code != 200 || res.Header().Get("Content-Encoding") != "gzip" {
			t.Fatal(res.Code, res.Header())
		}
		reader, err := gzip.NewReader(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		var compressed simulation.Report
		if err := json.NewDecoder(reader).Decode(&compressed); err != nil || !reflect.DeepEqual(compressed, result) {
			t.Fatal("compressed trace changed", err)
		}
		if err := reader.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if result.Request.Contract != 2 || result.Header.Hash != module.Module.Hash || result.Header.Fills != 1 || result.Header.PNL != "4" || result.Result.Balance.Position != "1" || result.Result.Balance.Free != "899" || result.Result.Fills[0].Sequence != "2" {
		t.Fatalf("bad replay %+v", result)
	}
	call("POST", "/simulations/"+back+"/orders", `{"side":"BUY","type":"LIMIT","quantity":"1","price":"80"}`, 404)
	paper := strings.Replace(payload, hist, `{"key":"okx:SPOT:X-Y","feed":"trades","from":0,"to":0}`, 1)
	id := requestJob("/simulations/paper", paper)
	wait(id, false)
	checkTask := func(wantState, wantSource string) {
		t.Helper()
		var result struct {
			Jobs []struct{ ID, State, FeedState string }
		}
		if err := json.Unmarshal([]byte(call("GET", "/markets/jobs", "", 200)), &result); err != nil {
			t.Fatal(err)
		}
		header := read(id).Header
		if header.FeedState != wantSource || header.State != wantState {
			t.Errorf("report disagrees with public channel: %q %q want %q %q", header.State, header.FeedState, wantState, wantSource)
		}
		for _, j := range result.Jobs {
			if j.ID == id {
				if j.State != wantState || j.FeedState != wantSource {
					t.Errorf("wrong simulation/transport states: %q %q want %q %q", j.State, j.FeedState, wantState, wantSource)
				}
				return
			}
		}
		t.Fatal("session missing from the task list")
	}
	checkTask("waiting", "connecting")
	checkReportFormats(t, api, read(id), false)
	call("POST", "/simulations/paper", paper, 409)
	orders := "/simulations/" + id + "/orders"
	buy := `{"type":"LIMIT","side":"BUY","quantity":"2","price":"80"}`
	call("POST", orders, buy, 409)
	close(source.allowConnect)
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		if strings.Contains(call("GET", "/markets/jobs", "", 200), `"feedState":"listening"`) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	checkTask("waiting", "listening")
	if snapshot := read(id); snapshot.Header.Observations != 0 || snapshot.Header.Orders != 0 || snapshot.Header.Fills != 0 || snapshot.Header.Last != 0 {
		t.Fatal("connection without a print activated trading", snapshot.Header)
	}
	call("POST", orders, buy, 409)
	emit := func(n int, price string) simulation.Report {
		t.Helper()
		source.ticks <- market.Point{Sequence: int64(10 + n), Time: time.Now().UnixMilli(), Price: price, Quantity: "5", Origin: "fixture"}
		for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
			r := read(id)
			if r.Header.Observations == n {
				return r
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("no public tick received", jobs.List())
		return simulation.Report{}
	}
	emit(1, "100")
	checkTask("running", "streaming")
	var open struct {
		Runs          []simulation.Header
		Total, Active int64
	}
	if err := json.Unmarshal([]byte(call("GET", "/simulations?mode=paper&state=active&limit=1", "", 200)), &open); err != nil || open.Total != 1 || open.Active != 1 || len(open.Runs) != 1 || open.Runs[0].ID != id || open.Runs[0].Finished != 0 || open.Runs[0].FeedState != "streaming" {
		t.Fatal("missing or duplicate live run", open, err)
	}
	call("POST", orders, buy, 401)
	call("POST", orders, "{}", 400)
	var queued struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(call("POST", orders, buy, 202)), &queued); err != nil || queued.ID == "" {
		t.Fatal(err)
	}
	if r := emit(2, "101"); r.Result.Balance.Frozen != "160" || r.Header.Fills != 1 {
		t.Fatal(r)
	}
	cancel := orders + "/" + queued.ID + "/cancel"
	call("POST", cancel, "", 401)
	call("POST", cancel, `{"confirm":false}`, 400)
	call("POST", cancel, "", 202)
	call("POST", cancel, "", 409)
	if r := emit(3, "70"); r.Result.Balance.Frozen != "0" || r.Result.Orders[1].Reason != "requested" || r.Header.PNL != "-31" {
		t.Fatal(r)
	}
	call("DELETE", "/markets/jobs/"+id, `{"preview":true}`, 400)
	checkTask("running", "streaming")
	call("DELETE", "/markets/jobs/"+id, "", 202)
	wait(id, true)
	checkTask("stopped", "")
	api = newAPI()
	if r := read(id); r.Header.State != "stopped" || r.Result.Orders[1].State != "CANCELLED" || r.Header.Fills != 1 {
		t.Fatal(r)
	}
	if list := call("GET", "/simulations", "", 200); !strings.Contains(list, id) || !strings.Contains(list, back) {
		t.Fatal(list)
	}
	call("GET", "/markets/jobs", "", 200)
	call("DELETE", "/markets/jobs/"+id, "", 404)
	var count int
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM orders)+(SELECT count(*) FROM executions)+(SELECT count(*) FROM balances)+(SELECT count(*) FROM events_outbox)+(SELECT count(*) FROM providers)`).Scan(&count); err != nil || count != 0 {
		t.Fatal("simulation wrote private trading state", count, err)
	}
}

func TestSimulationIndexFiltersBeforePagingAndKeepsStableTies(t *testing.T) {
	ctx := t.Context()
	store := postgres.NewSimulationStore(testpostgres.New(t))
	id := func(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }
	for n := range 133 {
		h := simulation.Header{ID: id(n), Key: "okx:SWAP:BTCXUSD", Strategy: "probe", Tag: "v1", Mode: "backtest", State: "complete", Started: 100 + int64(n/3), Finished: 400, Fills: n}
		if n == 0 {
			h.Key, h.Hash, h.Tag, h.State, h.Mode = "okx:SWAP:BTC_USD", "sha256:bead", "v0", "stopped", "paper"
		}
		if n == 2 {
			h.Strategy = "MovingAverage"
		}
		if err := store.Save(ctx, simulation.Report{Header: h}); err != nil {
			t.Fatal(err)
		}
	}
	jobs := archive.NewJobs(ctx)
	t.Cleanup(jobs.Close)
	h := NewHandler(config.AppConfig{}, Services{Jobs: jobs, Lab: lab.New(nil, store, nil)})
	type response struct {
		Runs          []simulation.Header
		Total, Active int64
	}
	get := func(query string) response {
		t.Helper()
		w := serveControlPlaneInventoryRequest(h, "GET", "/simulations?"+query, "")
		var result response
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result.Runs == nil || result.Active != 0 {
			t.Fatal(w.Code, result, err)
		}
		return result
	}
	for query, want := range map[string]int{"q=btc_usd": 0, "q=BEAD": 0, "q=" + id(0): 0, "q=v0": 0, "q=movingaverage": 2, "mode=paper&state=stopped": 0} {
		page := get(query + "&limit=1")
		if page.Total != 1 || len(page.Runs) != 1 || page.Runs[0].ID != id(want) {
			t.Errorf("%s matched %d with %d rows", query, page.Total, len(page.Runs))
		}
	}
	if page := get("q=%25"); page.Total != 0 || len(page.Runs) != 0 {
		t.Fatal("percent is not a wildcard", page.Total)
	}
	if page := get("offset=150"); page.Total != 133 || len(page.Runs) != 0 {
		t.Fatal("wrong out-of-range count", page.Total, len(page.Runs))
	}
	for _, q := range []string{"limit=0", "limit=101", "offset=-1", "state=bogus", "mode=live", "sort=volume", "direction=sideways"} {
		if w := serveControlPlaneInventoryRequest(h, "GET", "/simulations?"+q, ""); w.Code != 400 {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
	for _, sort := range []string{"started", "fills"} {
		seen := 0
		for offset := 0; offset < 133; offset += 25 {
			page := get(fmt.Sprintf("limit=25&offset=%d&sort=%s&direction=asc", offset, sort))
			if page.Total != 133 || len(page.Runs) != min(25, 133-offset) {
				t.Fatalf("offset %d: got %d/%d", offset, len(page.Runs), page.Total)
			}
			for _, r := range page.Runs {
				if r.ID != id(seen) {
					t.Fatalf("unstable %s pagination: %d: %s", sort, seen, r.ID)
				}
				seen++
			}
		}
		if seen != 133 {
			t.Fatal("incomplete traversal", seen)
		}
	}
}

func TestStopSavingSimulationConflictsBeforeAcknowledgement(t *testing.T) {
	ctx := t.Context()
	jobs := archive.NewJobs(ctx)
	defer jobs.Close()
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	job, err := jobs.Start("backtest", market.Window{}, "", archive.Background(func(ctx context.Context, progress archive.Progress) (archive.Report, error) {
		progress(archive.Report{State: "saving"})
		close(started)
		select {
		case <-release:
			return archive.Report{}, nil
		case <-ctx.Done():
			return archive.Report{}, ctx.Err()
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	<-started
	req := httptest.NewRequestWithContext(ctx, "DELETE", "/markets/jobs/"+job.ID, nil)
	rec := httptest.NewRecorder()
	marketAPI{jobs: jobs, data: nil, lab: nil}.routes().ServeHTTP(rec, req)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "saving") {
		t.Fatalf("save cancellation: %d %s", rec.Code, rec.Body)
	}
}
