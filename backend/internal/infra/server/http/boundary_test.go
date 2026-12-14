package httpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	json "github.com/goccy/go-json"

	"github.com/coachpo/meltica/internal/app/control"
	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/infra/config"
)

func TestWriteAuthorizationCoversAllDispatchedActions(t *testing.T) {
	handler := newControlPlaneRouteInventoryHandlerWithAuth(t, "control-token")
	for _, target := range []string{"/providers/running/stop%20", "/strategy/instances/running-alpha/%20stop", "/providers/binance/%20start"} {
		res := serveControlPlaneInventoryRequest(handler, http.MethodPost, target, "")
		assertAuthRequired(t, res)
	}
	detail := serveControlPlaneInventoryRequest(handler, http.MethodGet, "/strategy/instances/running-alpha", "")
	if !strings.Contains(detail.Body.String(), `"running":true`) {
		t.Fatal("unauthorized action changed state")
	}
}

func TestRestoreRejectsPartialOrAmbiguousDocumentsWithoutDeletion(t *testing.T) {
	handler := newControlPlaneRouteInventoryHandler(t)
	export := func() string {
		return serveControlPlaneInventoryRequest(handler, http.MethodGet, contextBackupPath, "").Body.String()
	}
	before := export()
	var backup map[string]json.RawMessage
	if err := json.Unmarshal([]byte(before), &backup); err != nil {
		t.Fatal(err)
	}
	for _, payload := range []string{
		"null", "{}", `{"providers":[],"lambdas":[]}`,
		fmt.Sprintf(`{"risk":%s}`, backup["risk"]),
		fmt.Sprintf(`{"providers":null,"lambdas":[],"risk":%s}`, backup["risk"]),
		fmt.Sprintf(`{"providers":[],"lambdas":null,"risk":%s}`, backup["risk"]),
		fmt.Sprintf(`{"providers":[],"lambdas":[],"risk":%s,"extra":true}`, backup["risk"]),
		strings.Replace(before, `"logging"`, `"logging:does-not-exist"`, 1),
		before + " {}", before + "trailing",
	} {
		res := serveControlPlaneInventoryRequest(handler, http.MethodPost, contextBackupPath, payload)
		if res.Code != http.StatusBadRequest {
			t.Errorf("expected 400 for incomplete or invalid snapshot, got %d (%s)", res.Code, res.Body.String())
		}
		if export() != before {
			t.Fatal("invalid restore mutated runtime")
		}
	}
}

func TestControlPlaneBodiesRequireOneBoundedDocument(t *testing.T) {
	handler := newControlPlaneRouteInventoryHandler(t)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", strategyRefreshPath, "{} {}", 400},
		{"POST", strategyRefreshPath, `{"hashes":[],"hashes":[]}`, 400},
		{"POST", strategyRefreshPath, `{"hashes":[],"\u0068ashes":[]}`, 400},
		{"POST", strategyRefreshPath, "{}]", 400},
		{"POST", strategyRefreshPath, "{}\u00a0", 400},
		{"POST", strategyRefreshPath, "{\"hashes\":[\"\xff\"]}", 400},
		{"POST", strategyRefreshPath, "{}" + strings.Repeat(" ", 1<<20), 413},
		{"POST", instancesPath, createInstancePayload("post", "binance") + "null", 400},
		{"PUT", riskLimitsPath, `{"maxPositionSize":"1","maxNotionalValue":"10","notionalCurrency":"USD","orderThrottle":5,"orderBurst":1}`, 400},
		{"POST", providersPath, `{"name":"typo","adapter":{"identifier":"unknown","config":{}},"enabled":false}`, 400},
		{"POST", instancesPath, createInstancePayload("unknown", "unknown"), 400},
	} {
		res := serveControlPlaneInventoryRequest(handler, tc.method, tc.path, tc.body)
		if res.Code != tc.status {
			t.Errorf("%s %s: got %d, want %d", tc.method, tc.path, res.Code, tc.status)
		}
	}
}

func TestEmptyBackupIncludesCollectionsAndCamelCaseRisk(t *testing.T) {
	s, providers, manager := newContextBackupRestoreServer(t)
	handler := NewHandler(config.AppConfig{}, Services{Instances: manager, Providers: providers})
	export := serveControlPlaneInventoryRequest(handler, "GET", contextBackupPath, "")
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(export.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if string(payload["providers"]) != "[]" || string(payload["lambdas"]) != "[]" || !strings.Contains(string(payload["risk"]), `"maxPositionSize"`) {
		t.Errorf("incomplete backup: %s", export.Body.String())
	}
	if err := s.contextService().Restore(t.Context(), s.contextService().Export()); err != nil {
		t.Fatal(err)
	}
}

func TestBackupPreflightChecksFullSelectorBeforeReplacing(t *testing.T) {
	s, providers, manager := newContextBackupRestoreServer(t)
	createContextBackupProvider(t, providers, "old")
	spec := controlPlaneRouteInventoryLambdaSpec("old", "old")
	if _, err := manager.Create(spec); err != nil {
		t.Fatal(err)
	}
	target := controlPlaneRouteInventoryLambdaSpec("next", "new")
	target.Strategy.Identifier = "logging:missing"
	err := s.contextService().Restore(t.Context(), control.Backup{Providers: []config.ProviderSpec{contextBackupProviderSpec("new")}, Lambdas: []config.LambdaSpec{target}, Risk: httpTestRiskConfig()})
	if err == nil {
		t.Fatal("missing tag accepted")
	}
	if _, ok := manager.Instance("old"); !ok || !providers.HasProvider("old") || providers.HasProvider("new") {
		t.Fatal("selector error partially applied replacement")
	}
}

func TestProviderStopQuiescesDependentInstances(t *testing.T) {
	handler := newControlPlaneRouteInventoryHandler(t)
	res := serveControlPlaneInventoryRequest(handler, "POST", "/providers/running/stop", "")
	if res.Code != 200 {
		t.Fatal(res.Body.String())
	}
	after := serveControlPlaneInventoryRequest(handler, "GET", "/strategy/instances/running-alpha", "")
	if after.Code != 200 || !strings.Contains(after.Body.String(), `"running":false`) {
		t.Fatal("dependent strategy is still marked running")
	}
}

func TestInvalidScopeAndConfigCannotReplaceInstance(t *testing.T) {
	h := newControlPlaneRouteInventoryHandler(t)
	for _, scope := range []string{
		`{"binance":{"symbols":["BTC-USDT"]}," binance":{"symbols":["ETH-USDT"]}}`,
		`{"binance":{"symbols":["BTC-USDT"]},"":{"symbols":["ETH-USDT"]}}`,
		`{"binance":{"symbols":["BTC-USDT"]},"running":{"symbols":[]}}`,
	} {
		body := fmt.Sprintf(`{"id":"temp","strategy":{"identifier":"logging","config":{}},"scope":%s}`, scope)
		res := serveControlPlaneInventoryRequest(h, "POST", instancesPath, body)
		if res.Code != 400 {
			t.Errorf("accepted invalid scope %s: %d", scope, res.Code)
		}
	}
	if res := serveControlPlaneInventoryRequest(h, "GET", "/strategy/instances/temp", ""); res.Code != 404 {
		t.Fatal("invalid instance registered")
	}
}

func TestFailedProviderActionsLeaveDependenciesRunning(t *testing.T) {
	h := newControlPlaneRouteInventoryHandler(t)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "/providers/Running/stop", "", 404},
		{"PUT", "/providers/Running", `{"name":"Running","adapter":{"identifier":"stub","config":{}}}`, 404},
		{"PUT", "/providers/running", `{"name":"running","adapter":{"identifier":"stub","config":{}}}`, 409},
	} {
		res := serveControlPlaneInventoryRequest(h, tc.method, tc.path, tc.body)
		if res.Code != tc.status {
			t.Errorf("%s %s => %d", tc.method, tc.path, res.Code)
		}
		after := serveControlPlaneInventoryRequest(h, "GET", "/strategy/instances/running-alpha", "")
		if !strings.Contains(after.Body.String(), `"running":true`) {
			t.Fatal("failed edit stopped an unrelated instance")
		}
	}
}

func TestNoArgumentCommandsRejectContradictoryBodies(t *testing.T) {
	const token = "test-control"
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/providers/binance/start"},
		{http.MethodPost, "/providers/running/stop"},
		{http.MethodDelete, "/providers/binance"},
		{http.MethodPost, "/strategy/instances/logging-alpha/start"},
		{http.MethodPost, "/strategy/instances/running-alpha/stop"},
		{http.MethodDelete, "/strategy/instances/logging-alpha"},
		{http.MethodDelete, "/strategies/modules/logging"},
		{http.MethodDelete, "/strategies/modules/logging/tags/v1.0.1"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			h := newControlPlaneRouteInventoryHandlerWithAuth(t, token)
			read := func(path string) string {
				t.Helper()
				out := serveControlPlaneInventoryRequestWithToken(h, "GET", path, "", token)
				if out.Code != 200 {
					t.Fatalf("%s: %d", path, out.Code)
				}
				return out.Body.String()
			}
			before := read("/control/revision")
			manifest := manifestRevision(t, h)
			bad := `{"confirm":false,"name":"other","preview":true}`
			assertAuthRequired(t, serveControlPlaneInventoryRequest(h, tc.method, tc.path, bad))
			for _, body := range []string{bad, `{"id":"other"}`, `null`, `{} {}`, `{`} {
				req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(body))
				// An incoming streaming request need not have a known Content-Length.
				req.ContentLength = -1
				captureReview(h, req)
				req.Header.Set("Authorization", "Bearer "+token)
				res := httptest.NewRecorder()
				h.ServeHTTP(res, req)
				if res.Code != 400 || !strings.Contains(res.Body.String(), "action does not accept body fields") {
					t.Errorf("unexpected command body %s: %d", body, res.Code)
				}
				if read("/control/revision") != before || manifestRevision(t, h) != manifest {
					t.Fatal("unexpected arguments changed the reviewed object")
				}
				if !strings.Contains(read("/strategy/instances/running-alpha"), `"running":true`) {
					t.Fatal("a refused action stopped a running instance")
				}
			}
		})
	}
}

func TestCanceledMutationIsNotApplied(t *testing.T) {
	h := newControlPlaneRouteInventoryHandler(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := httptest.NewRequestWithContext(ctx, "POST", "/providers/running/stop", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusRequestTimeout {
		t.Errorf("canceled mutation returned %d", w.Code)
	}
	after := serveControlPlaneInventoryRequest(h, "GET", "/strategy/instances/running-alpha", "")
	if !strings.Contains(after.Body.String(), `"running":true`) {
		t.Fatal("applied canceled stop")
	}
}

func TestUntrustedBrowserCannotMutateDevelopmentServer(t *testing.T) {
	h := newControlPlaneRouteInventoryHandler(t)
	for _, method := range []string{"OPTIONS", "POST", "GET"} {
		req := httptest.NewRequest(method, "/providers/running/stop", nil)
		req.Header.Set("Origin", "https://unrelated.example")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 403 || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: untrusted origin got %d", method, w.Code)
		}
	}
	res := serveControlPlaneInventoryRequest(h, "GET", "/providers/running", "")
	if !strings.Contains(res.Body.String(), `"running":true`) {
		t.Fatal("request had a side effect")
	}
}

func TestAllowedConsoleOriginRequiresBearerForWrites(t *testing.T) {
	const origin = "https://console.example"
	h := NewHandler(config.AppConfig{APIServer: config.APIServerConfig{AuthToken: "private-test", AllowedOrigins: []string{origin}}}, Services{})
	for method, want := range map[string]int{"OPTIONS": 204, "GET": 200, "POST": 401} {
		req := httptest.NewRequest(method, "/providers", nil)
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want || rec.Header().Get("Access-Control-Allow-Origin") != origin || rec.Header().Get("Vary") != "Origin" {
			t.Errorf("method %s unexpected CORS behavior: %d", method, rec.Code)
		}
	}
}

func TestDeleteConflictIdentifiesEveryPin(t *testing.T) {
	h := newControlPlaneRouteInventoryHandler(t)
	for _, selector := range []string{"logging", "logging:latest"} {
		res := serveControlPlaneInventoryRequest(h, "DELETE", strategyModulePrefix+selector, "")
		if res.Code != 409 {
			t.Fatalf("blocked deletion status %d: %s", res.Code, res.Body.String())
		}
		var payload struct {
			Error   string
			Details struct {
				Selector string
				Usage    struct {
					Hash      string
					Count     int
					Instances []string
				}
			}
		}
		if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		usage := payload.Details.Usage
		if payload.Error != "strategy_revision_in_use" || payload.Details.Selector != selector || usage.Count != 2 || !slices.Equal(usage.Instances, []string{"logging-alpha", "running-alpha"}) {
			t.Fatalf("incomplete conflict: %s", res.Body.String())
		}
		if selector == "logging:latest" && !strings.HasPrefix(usage.Hash, "sha256:") {
			t.Fatal("missing blocked digest")
		}
	}
}

func TestRejectAbsentSettingsBeforeNormalizing(t *testing.T) {
	h := newControlPlaneRouteInventoryHandler(t)
	for _, item := range []struct{ path, method, body string }{
		{"/providers", "POST", `{"name":"new","adapter":{"identifier":"stub"},"enabled":false}`},
		{"/strategy/instances/logging-alpha", "PUT", strings.Replace(createInstancePayload("logging-alpha", "binance"), `"config":{}`, `"config":null`, 1)},
		{"/strategy/instances", "POST", strings.Replace(createInstancePayload("accidental", "binance"), `,"config":{}`, "", 1)},
		{"/strategy/instances/logging-alpha/executions?orderId=invalid", "GET", ""},
	} {
		res := serveControlPlaneInventoryRequest(h, item.method, item.path, item.body)
		if res.Code != http.StatusBadRequest {
			t.Errorf("%s %s => %d, want 400", item.method, item.path, res.Code)
		}
	}
}

func TestRestoreRejectsMissingSettings(t *testing.T) {
	for _, target := range []string{"provider", "instance"} {
		h := newControlPlaneRouteInventoryHandler(t)
		snapshot := func() string {
			return serveControlPlaneInventoryRequest(h, "GET", contextBackupPath, "").Body.String()
		}
		before := snapshot()
		var doc control.Backup
		if err := json.Unmarshal([]byte(before), &doc); err != nil {
			t.Fatal(err)
		}
		if target == "provider" {
			doc.Providers[0].Config = nil
		} else {
			doc.Lambdas[0].Strategy.Config = nil
		}
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		res := serveControlPlaneInventoryRequest(h, "POST", contextBackupPath, string(data))
		if res.Code != 400 || snapshot() != before {
			t.Errorf("incomplete %s config accepted or applied: %d", target, res.Code)
		}
	}
}

func TestConfiguredProviderIdentityIsProtected(t *testing.T) {
	_, providers, instances := newContextBackupRestoreServer(t)
	createContextBackupProvider(t, providers, "desk")
	cfg := config.AppConfig{Providers: map[config.Provider]map[string]any{"desk": {"adapter": map[string]any{"identifier": "stub"}}}}
	h := NewHandler(cfg, Services{Instances: instances, Providers: providers})
	for _, path := range []string{"/providers", "/providers/desk"} {
		res := serveControlPlaneInventoryRequest(h, "GET", path, "")
		if res.Code != 200 || !strings.Contains(res.Body.String(), `"baseline":true`) {
			t.Errorf("origin absent: %s", res.Body)
		}
	}
	const change = `{"name":"desk","adapter":{"identifier":"stub","config":{}},"enabled":false}`
	revision := func() string {
		return serveControlPlaneInventoryRequest(h, "GET", "/control/revision", "").Body.String()
	}
	before := revision()
	for _, data := range []string{change, `{"confirm":false}`} {
		res := serveJSONRequest(h, "DELETE", "/providers/desk", data, "")
		if res.Code != 400 || !providers.HasProvider("desk") || revision() != before {
			t.Errorf("unexpected delete fields on configured connection: %d, revision preserved: %v", res.Code, revision() == before)
		}
	}
	for _, tc := range []struct{ method, body string }{{"PUT", change}, {"DELETE", ""}, {"DELETE", "{}"}} {
		res := serveJSONRequest(h, tc.method, "/providers/desk", tc.body, "")
		if res.Code != 409 || !providers.HasProvider("desk") {
			t.Errorf("%s changed a configured connection: %d", tc.method, res.Code)
		}
	}
}

func TestModulePreviewDoesNotStageAndGuardsTheReviewedChange(t *testing.T) {
	h := newControlPlaneRouteInventoryHandlerWithAuth(t, "review-test")
	const name = "review-test"
	source := `module.exports={metadata:{name:"review-test",displayName:"Review",tag:"v1",events:["Trade"]},create:function(){return {}}};`
	body, err := json.Marshal(map[string]string{"source": source})
	if err != nil {
		t.Fatal(err)
	}
	send := func(path, data string, status int) string {
		t.Helper()
		w := serveJSONRequest(h, "POST", path, data, "review-test")
		if w.Code != status {
			t.Fatalf("expected %d, got %d: %s", status, w.Code, w.Body)
		}
		return w.Body.String()
	}
	preview := strategyModulesPath + "?preview=true"
	res := serveControlPlaneInventoryRequest(h, "POST", preview, string(body))
	assertAuthRequired(t, res)
	send(preview, `{"source":"!"}`, 422)
	data := send(preview, string(body), 200)
	var doc struct {
		Status string
		Module struct{ Name, Hash string }
		Review struct{ Key, LatestHash, TagHash string }
	}
	if err := json.Unmarshal([]byte(data), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Status != "validated" || doc.Module.Name != name || doc.Review.Key == "" || doc.Review.LatestHash != "" {
		t.Fatalf("incomplete preview: %s", data)
	}
	if got := serveControlPlaneInventoryRequest(h, "GET", strategyRegistryPath, ""); strings.Contains(got.Body.String(), name) {
		t.Fatal("preview modified registry")
	}
	staged := strategyModulesPath + "?review=" + doc.Review.Key
	send(staged, string(body), 201)
	send(staged, string(body), 409)
	next := send(preview, string(body), 200)
	if err := json.Unmarshal([]byte(next), &doc); err != nil || doc.Review.LatestHash != doc.Module.Hash || doc.Review.TagHash != doc.Module.Hash {
		t.Fatalf("missing previous target: %s", next)
	}
	send(strategyModulesPath+"?preview=typo", string(body), 400)
	send(strategyModulesPath+"?review=", string(body), 400)
	if res := serveControlPlaneInventoryRequest(h, "GET", strategyModulePrefix+name, ""); res.Code != 404 {
		t.Fatal("staged source became active without refresh")
	}
	reply := send(strategyRefreshPath, `{"registryRevision":"`+manifestRevision(t, h)+`","strategies":["review-test"]}`, 200)
	if !strings.Contains(reply, `"reason":"unmatched"`) {
		t.Fatalf("did not distinguish a valid unused strategy from a retired one: %s", reply)
	}
	other := send(strategyRefreshPath, `{"registryRevision":"`+manifestRevision(t, h)+`","strategies":["sha256:stable","SHA256:stable"],"hashes":["`+strings.Repeat("0", 64)+`"]}`, 200)
	var receipt struct {
		Status  string
		Results []map[string]any
	}
	if err := json.Unmarshal([]byte(other), &receipt); err != nil || receipt.Status != "partial_refresh" || len(receipt.Results) != 2 {
		t.Fatal("wrong refresh scope", other, err)
	}
	want := map[string]bool{"sha256:stable": true, "sha256:" + strings.Repeat("0", 64): true}
	for _, row := range receipt.Results {
		key, _ := row["selector"].(string)
		if !want[key] || row["reason"] != "unmatched" || len(row) != 2 {
			t.Fatalf("unmatched selector claimed a pin: %v", row)
		}
		delete(want, key)
	}
	if res := serveControlPlaneInventoryRequest(h, "GET", strategyModulePrefix+name, ""); res.Code != 200 {
		t.Fatal("revision was not loaded")
	}
}

func TestStaleDryRunApprovalCannotActivateReplacementOrChangedCredentials(t *testing.T) {
	h := newControlPlaneRouteInventoryHandler(t)
	instance := "/strategy/instances/running-alpha"
	stopped := serveControlPlaneInventoryRequest(h, "POST", instance+"/stop", "")
	if stopped.Code != 200 {
		t.Fatal(stopped.Code, stopped.Body.String())
	}
	submit := func(req *http.Request, status int) {
		t.Helper()
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != status {
			t.Fatal("unexpected response", out.Code, out.Body.String())
		}
	}
	submit(httptest.NewRequest("POST", instance+"/start", nil), 428)
	start := httptest.NewRequest("POST", instance+"/start", nil)
	captureReview(h, start)
	current := serveControlPlaneInventoryRequest(h, "GET", instance, "")
	var cfg struct {
		ID       string         `json:"id"`
		Strategy map[string]any `json:"strategy"`
		Scope    map[string]any `json:"scope"`
	}
	if err := json.Unmarshal(current.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Strategy["config"] = map[string]any{"dry_run": false}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if updated := serveControlPlaneInventoryRequest(h, "PUT", instance, string(raw)); updated.Code != 200 {
		t.Fatal(updated.Body.String())
	}
	submit(start, 412)
	if got := serveControlPlaneInventoryRequest(h, "GET", instance, ""); !strings.Contains(got.Body.String(), `"running":false`) {
		t.Fatal("started live configuration without review")
	}
	edit := func() *http.Request {
		return httptest.NewRequest("PUT", "/providers/running", strings.NewReader(`{"adapter":{"identifier":"stub","config":{}},"enabled":false}`))
	}
	a, b := edit(), edit()
	captureReview(h, a)
	captureReview(h, b)
	submit(a, 200)
	submit(b, 412)
}

func TestRestoreUsesSameUnicodeNamesAsStartupBeforeMutation(t *testing.T) {
	for _, section := range []string{"providers", "lambdas"} {
		t.Run(section, func(t *testing.T) {
			h := newControlPlaneRouteInventoryHandler(t)
			get := func() string {
				return serveControlPlaneInventoryRequest(h, http.MethodGet, contextBackupPath, "").Body.String()
			}
			original := get()
			var backup control.Backup
			if err := json.Unmarshal([]byte(original), &backup); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"Σ", "ς"} {
				if section == "providers" {
					backup.Providers = append(backup.Providers, config.ProviderSpec{Name: name, Adapter: "stub", Config: map[string]any{}})
				} else {
					backup.Lambdas = append(backup.Lambdas, controlPlaneRouteInventoryLambdaSpec(name, "binance"))
				}
			}
			raw, err := json.Marshal(backup)
			if err != nil {
				t.Fatal(err)
			}
			res := serveControlPlaneInventoryRequest(h, http.MethodPost, contextBackupPath, string(raw))
			if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "duplicate") || get() != original {
				t.Fatal("restore accepted conflicting names", res.Code, res.Body.String())
			}
			live := serveControlPlaneInventoryRequest(h, http.MethodGet, instanceDetailPrefix+"running-alpha", "")
			if !strings.Contains(live.Body.String(), `"running":true`) {
				t.Fatal("validation stopped the previous instance")
			}
		})
	}
}

func TestTypedControlKeysAreExactButOperatorMapsRemainCaseSensitive(t *testing.T) {
	const good = `{"id":"desk","strategy":{"identifier":"logging","config":{"X":1,"x":2}},"scope":{"p":{"symbols":["X-Y"]}}}`
	h := newControlPlaneRouteInventoryHandler(t)
	for _, raw := range []string{strings.Replace(good, `"symbols"`, `"SYMBOLS"`, 1), strings.Replace(good, `"identifier"`, `"Identifier"`, 1), strings.Replace(good, `"id":`, `"id":"other","ID":`, 1)} {
		var spec config.LambdaSpec
		if err := decodeBody(httptest.NewRequest(http.MethodPut, instancesPath, strings.NewReader(raw)), &spec, false); err == nil {
			t.Error("wrong-case typed key accepted", raw)
		}
	}
	res := serveControlPlaneInventoryRequest(h, http.MethodPost, instancesPath, strings.Replace(good, `"p"`, `"binance"`, 1))
	if res.Code != http.StatusCreated || !strings.Contains(res.Body.String(), `"X":1`) || !strings.Contains(res.Body.String(), `"x":2`) {
		t.Fatal("lost distinct keys", res.Code, res.Body.String())
	}
}

func TestUnauditedInstanceCreationCannotUseReplacedConnection(t *testing.T) {
	h := newControlPlaneRouteInventoryHandlerWithAuth(t, "local-control")
	makeRequest := func() *http.Request {
		r := httptest.NewRequest(http.MethodPost, instancesPath, strings.NewReader(createInstancePayload("review-only", "binance")))
		r.Header.Set("Authorization", "Bearer local-control")
		return r
	}
	unreviewed := httptest.NewRecorder()
	h.ServeHTTP(unreviewed, makeRequest())
	if unreviewed.Code != 428 {
		t.Fatalf("creation without reviewed provider got %d: %s", unreviewed.Code, unreviewed.Body)
	}
	r := makeRequest()
	captureReview(h, r)
	update := serveJSONRequest(h, http.MethodPut, providersPath+"/binance", `{"name":"binance","adapter":{"identifier":"stub","config":{"mode":"reviewed"}},"enabled":false}`, "local-control")
	if update.Code != 200 {
		t.Fatal(update.Code, update.Body)
	}
	rejected := httptest.NewRecorder()
	h.ServeHTTP(rejected, r)
	if rejected.Code != 412 {
		t.Fatalf("changed approval got %d", rejected.Code)
	}
	if item := serveJSONRequest(h, http.MethodGet, instancesPath+"/review-only", "", ""); item.Code != 404 {
		t.Fatal("stale request created an instance")
	}
}

func TestRefreshMustBindManifestAsWellAsGatewayVersion(t *testing.T) {
	h := newControlPlaneRouteInventoryHandlerWithAuth(t, "local-control")
	if res := serveJSONRequest(h, http.MethodPost, strategyRefreshPath, "{}", "local-control"); res.Code != 428 {
		t.Fatalf("unreviewed manifest loaded: %d", res.Code)
	}
	if res := serveJSONRequest(h, http.MethodPost, strategyRefreshPath, `{"registryRevision":"wrong"}`, "local-control"); res.Code != 412 {
		t.Fatalf("wrong manifest version: %d (%s)", res.Code, res.Body)
	}
}

func TestMappingKeysCannotDisappearFromBackup(t *testing.T) {
	h := newControlPlaneRouteInventoryHandler(t)
	for _, item := range []struct{ path, body string }{
		{providersPath, `{"name":"__proto__","adapter":{"identifier":"stub","config":{}}}`},
		{instancesPath, strings.Replace(createInstancePayload("bad-map", "binance"), `"config":{}`, `"config":{"\u005f_proto__":"data"}`, 1)},
	} {
		res := serveJSONRequest(h, http.MethodPost, item.path, item.body, "")
		if res.Code != 400 {
			t.Fatalf("unsafe mapping key: %d (%s)", res.Code, res.Body)
		}
	}
}

func TestCommittedTagConflictInvalidatesOtherReviews(t *testing.T) {
	s := &httpServer{revision: "review-before-tag"}
	reviewed := s.controlRevision()
	handler := s.serializeMutations(http.HandlerFunc(s.protectedChange(func(w http.ResponseWriter, _ *http.Request) {
		s.writeStrategyModuleError(w, fmt.Errorf("refresh after tag move: %w", js.ErrRegistryChanged))
	})))
	post := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPut, "/strategies/modules/demo/tags/latest", nil)
		r.Header.Set(revisionHeader, reviewed)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if result := post(); result.Code != 409 || !strings.Contains(result.Body.String(), "tag was assigned") {
		t.Fatalf("partial success reported as harmless %d: %s", result.Code, result.Body)
	}
	if result := post(); result.Code != 412 {
		t.Fatalf("approval before the tag change still accepted: %d", result.Code)
	}
}

func TestInvalidPreviewCannotFallThroughToDirectStaging(t *testing.T) {
	h := newControlPlaneRouteInventoryHandler(t)
	const body = `{"source":"module.exports={metadata:{name:'unreviewed',displayName:'Test',tag:'1',events:['Trade']},create(){return {}}}"}`
	before := manifestRevision(t, h)
	for _, query := range []string{"preview=true;", "Preview=true", "pre%zzview=true", "preview=true&review=abc", "preview=true&preview=true", "x=preview", "review=abc%"} {
		res := serveControlPlaneInventoryRequest(h, "POST", strategyModulesPath+"?"+query, body)
		if res.Code != http.StatusBadRequest || manifestRevision(t, h) != before {
			t.Fatalf("%s reached staging: %d %s", query, res.Code, res.Body)
		}
	}
}

func TestExplicitNullDoesNotDefaultToStartOrGlobalReload(t *testing.T) {
	h := newControlPlaneRouteInventoryHandler(t)
	get := func(path string) string {
		t.Helper()
		return serveControlPlaneInventoryRequest(h, "GET", path, "").Body.String()
	}
	var catalog struct {
		Registry js.RegistrySnapshot `json:"registry"`
	}
	if err := json.Unmarshal([]byte(get(strategyRegistryPath)), &catalog); err != nil {
		t.Fatal(err)
	}
	before := manifestRevision(t, h)
	hash := catalog.Registry["logging"].Tags["latest"]
	if hash == "" {
		t.Fatal("missing logging fixture")
	}
	for _, tc := range []struct{ method, path, body string }{
		{"POST", providersPath, `{"name":"unrequested","enabled":null,"adapter":{"identifier":"stub","config":{}}}`},
		{"POST", providersPath + "?enabled=false", `{"name":"unrequested","adapter":{"identifier":"stub","config":{}}}`},
		{"POST", strategyRefreshPath, `{"registryRevision":"` + before + `","strategies":null}`},
		{"POST", strategyRefreshPath, `{"registryRevision":"` + before + `","hashes":null}`},
		{"PUT", strategyModulePrefix + "logging/tags/new", `{"hash":"` + hash + `","refresh":null}`},
		{"PUT", strategyModulePrefix + "logging/tags/new?refresh=false", `{"hash":"` + hash + `"}`},
		{"DELETE", strategyModulePrefix + "logging/tags/latest?allowOrphan=true&allowOrphan=false", ""},
	} {
		res := serveControlPlaneInventoryRequest(h, tc.method, tc.path, tc.body)
		if res.Code != 400 {
			t.Errorf("unsafe default for %s %s: %d %s", tc.path, tc.body, res.Code, res.Body)
		}
	}
	if strings.Contains(get(providersPath), "unrequested") || manifestRevision(t, h) != before {
		t.Fatal("mutated provider or alias")
	}
}

func TestOpaqueSettingsAcceptNullButNotInvalidJSON(t *testing.T) {
	const prefix = `{"name":"x","enabled":false,"adapter":{"identifier":"stub","config":`
	for _, config := range []string{`{"nested":{"setting":null},"empty":[null]}`, `{"invalid":"\uD800"}`, `{"invalid":"\uZZ61"}`, `{"name":"bad","n\u0061me":"other"}`} {
		r := httptest.NewRequest(http.MethodPost, providersPath, strings.NewReader(prefix+config+"}}"))
		payload, err := decodeProviderPayload(r)
		if config == `{"nested":{"setting":null},"empty":[null]}` {
			if err != nil || len(payload.Adapter.Config) != 2 {
				t.Fatal(err, payload)
			}
		} else if err == nil {
			t.Error("accepted invalid settings", config)
		}
	}
}

func TestTagPathCannotRewriteTheReviewedSelector(t *testing.T) {
	h := newControlPlaneRouteInventoryHandler(t)
	var cat struct {
		Registry js.RegistrySnapshot `json:"registry"`
	}
	if err := json.Unmarshal(serveControlPlaneInventoryRequest(h, "GET", strategyRegistryPath, "").Body.Bytes(), &cat); err != nil {
		t.Fatal(err)
	}
	body := `{"hash":"` + cat.Registry["logging"].Tags["latest"] + `","refresh":false}`
	path := strategyModulePrefix + "logging/tags/"
	if res := serveControlPlaneInventoryRequest(h, "PUT", path+url.PathEscape("稳定"), body); res.Code != 200 {
		t.Fatal(res.Code, res.Body)
	}
	before := manifestRevision(t, h)
	for _, tc := range []struct{ method, path string }{
		{"PUT", path + "latest%C2%85"},
		{"DELETE", path + url.PathEscape("稳定\u0085")},
		{"PUT", path + "%FF"},
		{"PUT", path + "%EF%BB%BFlatest"},
		{"PUT", path + "%2Flatest"},
		{"PUT", strategyModulePrefix + "logging%2Ftags%2Fother"},
		{"POST", instanceDetailPrefix + "running-alpha/stop%20"},
	} {
		res := serveControlPlaneInventoryRequest(h, tc.method, tc.path, body)
		if res.Code != 400 {
			t.Errorf("%s %s affected a different target: %d", tc.method, tc.path, res.Code)
		}
	}
	if manifestRevision(t, h) != before || !strings.Contains(serveControlPlaneInventoryRequest(h, "GET", instanceDetailPrefix+"running-alpha", "").Body.String(), `"running":true`) {
		t.Fatal("invalid path affected registry or runtime")
	}
	if res := serveControlPlaneInventoryRequest(h, "DELETE", path+url.PathEscape("稳定")+"?allowOrphan=false", ""); res.Code != 200 {
		t.Fatal(res.Code, res.Body)
	}
}

func TestRegisteredCodeDownloadsAsDataAndKeepsItsBytes(t *testing.T) {
	h := newControlPlaneRouteInventoryHandler(t)
	source := "\ufeff// <> & <tag> 版本\r\nmodule.exports={metadata:{name:'source-test',displayName:'Data',tag:'1',events:['Trade']},create(){return {}}}\r\n"
	data, err := json.Marshal(map[string]string{"source": source})
	if err != nil {
		t.Fatal(err)
	}
	if create := serveControlPlaneInventoryRequest(h, "POST", strategyModulesPath, string(data)); create.Code != 201 {
		t.Fatal(create.Code, create.Body)
	}
	if refresh := serveControlPlaneInventoryRequest(h, "POST", strategyRefreshPath, `{"registryRevision":"`+manifestRevision(t, h)+`","strategies":["source-test"]}`); refresh.Code != 200 {
		t.Fatal(refresh.Code, refresh.Body)
	}
	result := serveControlPlaneInventoryRequest(h, "GET", strategyModulePrefix+"source-test/source", "")
	if result.Code != 200 || result.Body.String() != source || result.Header().Get("Content-Type") != "text/plain; charset=utf-8" ||
		result.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(result.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal("expected an inert, byte-identical download", result.Code, result.Header())
	}
	if result.Result().ContentLength != int64(len(source)) {
		t.Error("download size is not the registered byte count")
	}
	r := httptest.NewRequest(http.MethodGet, strategyModulePrefix+"source-test/source", nil)
	r.Header.Set("Range", "bytes=0-2")
	partial := httptest.NewRecorder()
	h.ServeHTTP(partial, r)
	if partial.Code != http.StatusPartialContent || partial.Body.String() != "\ufeff" || partial.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatal("incorrect source byte range", partial.Code, partial.Header())
	}
}

// The requested alias belongs to a different strategy than the newly
// staged script. A refresh still loads both of them.
func TestTagTriggeredCatalogPublicationRequiresItsReviewedManifest(t *testing.T) {
	h := newControlPlaneRouteInventoryHandler(t)
	observed := manifestRevision(t, h)
	var cat struct {
		Registry js.RegistrySnapshot `json:"registry"`
	}
	if err := json.Unmarshal(serveControlPlaneInventoryRequest(h, "GET", strategyRegistryPath, "").Body.Bytes(), &cat); err != nil {
		t.Fatal(err)
	}
	hash := cat.Registry["logging"].Tags["latest"]
	const name = "new-series-probe"
	source := `module.exports={metadata:{name:"new-series-probe",tag:"watch",displayName:"Sequence trace",events:["Trade"]},create:({helpers})=>({onTrade:(_,e)=>helpers.log(e.symbol)})}`
	body, err := json.Marshal(map[string]string{"source": source})
	if err != nil {
		t.Fatal(err)
	}
	if r := serveControlPlaneInventoryRequest(h, "POST", strategyModulesPath, string(body)); r.Code != 201 {
		t.Fatal(r.Code, r.Body)
	}
	waiting := manifestRevision(t, h)
	if waiting == observed {
		t.Fatal("manifest is unchanged")
	}
	put := func(tag, opts string, want int) {
		t.Helper()
		request := `{"hash":"` + hash + `"` + opts + `}`
		r := serveControlPlaneInventoryRequest(h, "PUT", strategyModulePrefix+"logging/tags/"+tag, request)
		if r.Code != want {
			t.Errorf("%s: expected %d, got %d: %s", tag, want, r.Code, r.Body)
		}
	}
	check := func(want string) {
		t.Helper()
		if got := manifestRevision(t, h); got != want {
			t.Errorf("unapproved tag persisted: %q, want %q", got, want)
		}
		if r := serveControlPlaneInventoryRequest(h, "GET", strategyModulePrefix+name, ""); r.Code != 404 {
			t.Errorf("unreviewed code loaded: %d", r.Code)
		}
	}
	put("implicit", "", 428)
	check(waiting)
	put("stale", `,"refresh":true,"registryRevision":"`+observed+`"`, 412)
	check(waiting)
	put("only", `,"refresh":false`, 200)
	after := manifestRevision(t, h)
	if after == waiting {
		t.Fatal("alias-only request had no effect")
	}
	check(after)
	put("valid", `,"registryRevision":"`+after+`"`, 200)
	if r := serveControlPlaneInventoryRequest(h, "GET", strategyModulePrefix+name, ""); r.Code != 200 {
		t.Fatal("approved code not loaded", r.Code)
	}
}

func TestPostCommitCleanupConflictIdentifiesOnlyUnconfirmedFiles(t *testing.T) {
	s := &httpServer{revision: "before-removal"}
	reviewed := s.controlRevision()
	hash := "sha256:" + strings.Repeat("c", 64)
	selector := "watch@" + hash
	attempts := 0
	handler := s.serializeMutations(http.HandlerFunc(s.protectedChange(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		pending := &js.RevisionCleanupError{Selector: selector, RemainingHashes: []string{hash}, Cause: fmt.Errorf("private local path")}
		s.writeStrategyModuleError(w, fmt.Errorf("strategy remove: %w", pending))
	})))
	remove := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodDelete, strategyModulePrefix+selector, nil)
		r.Header.Set(revisionHeader, reviewed)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	result := remove()
	var got struct {
		Status, Error, Message string
		Details                struct {
			Selector        string
			RemainingHashes []string
		}
	}
	if err := json.Unmarshal(result.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if result.Code != 409 || got.Status != "error" || got.Error != "revision_cleanup_incomplete" || got.Details.Selector != selector || !slices.Equal(got.Details.RemainingHashes, []string{hash}) || !strings.Contains(got.Message, "Do not repeat") || strings.Contains(result.Body.String(), "private local path") {
		t.Fatalf("cleanup receipt: %d %s", result.Code, result.Body)
	}
	if second := remove(); second.Code != 412 || attempts != 1 {
		t.Fatalf("old approval accepted again: %d, attempts %d", second.Code, attempts)
	}
}

func TestRestorePreservesDecimalTextAndRejectsLossyParameters(t *testing.T) {
	for _, tc := range []struct {
		input string
		code  int
	}{
		{`{"sample":1.00000000000000001}`, 400},
		{`{"sample":{"levels":[1e-400]}}`, 400},
		{`{"sample":9007199254740993}`, 400},
		{`{"sample":"1.00000000000000001","id":"9007199254740993"}`, 200},
	} {
		h := newControlPlaneRouteInventoryHandler(t)
		get := func() string { return serveControlPlaneInventoryRequest(h, "GET", contextBackupPath, "").Body.String() }
		before := get()
		var backup control.Backup
		if err := json.Unmarshal([]byte(before), &backup); err != nil {
			t.Fatal(err)
		}
		if len(backup.Lambdas) == 0 {
			t.Fatal("need a strategy with a mutable configuration")
		}
		backup.Lambdas[0].Strategy.Config = map[string]any{"calibration": true}
		encoded, err := json.Marshal(backup)
		if err != nil {
			t.Fatal(err)
		}
		body := strings.Replace(string(encoded), `{"calibration":true}`, tc.input, 1)
		if body == string(encoded) {
			t.Fatal("missing field in replacement")
		}
		res := serveControlPlaneInventoryRequest(h, "POST", contextBackupPath, body)
		if res.Code != tc.code {
			t.Errorf("%s returned %d, want %d", tc.input, res.Code, tc.code)
		}
		after := get()
		if tc.code == 400 && after != before {
			t.Error("a lossy strategy value changed the context")
		}
		if tc.code == 200 && (!strings.Contains(after, `"sample":"1.00000000000000001"`) || !strings.Contains(after, `"id":"9007199254740993"`)) {
			t.Error("exact string value lost")
		}
	}
}
