package httpserver

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/contextstore"

	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/infra/config"
	json "github.com/goccy/go-json"
)

func TestExplicitHaltRequiresAuthAndDoesNotRideInAContextDocument(t *testing.T) {
	_, p, m := newContextBackupRestoreServer(t)
	cfg := config.AppConfig{}
	services := Services{Providers: p, Instances: m}
	h := NewHandler(cfg, services)
	const stop = `{"confirm":true}`
	if got := serveJSONRequest(h, "POST", "/risk/halt", stop, ""); got.Code != 403 {
		t.Fatal("unprotected stop", got.Code)
	}
	if got := serveJSONRequest(h, "POST", "/risk/reconcile", stop, ""); got.Code != 403 {
		t.Fatal(got.Code)
	}
	cfg.APIServer.AuthToken = "control-test"
	h = NewHandler(cfg, services)
	call := func(method, path, data string, status int) string {
		t.Helper()
		token := "control-test"
		if status == 401 {
			token = ""
		}
		got := serveJSONRequest(h, method, path, data, token)
		if got.Code != status {
			t.Fatalf("%s: %d %s", path, got.Code, got.Body)
		}
		return got.Body.String()
	}
	for _, route := range []string{"/risk/halt", "/risk/resume", "/risk/reconcile"} {
		call("POST", route, stop, 401)
		call("POST", route, `{"confirm":false}`, 400)
		call("POST", route, `{"confirm":false,"CONFIRM":true}`, 400)
	}
	call("POST", "/risk/reconcile", `{"confirm":true,"provider":"missing","revision":"reviewed"}`, 404)
	initial := call("GET", "/context/backup", "", 200)
	var gate risk.State
	if err := json.Unmarshal([]byte(call("POST", "/risk/halt", stop, 200)), &gate); err != nil || !gate.Halted || gate.Cause != "manual" {
		t.Fatal(gate, err)
	}
	call("POST", "/context/backup", initial, 200)
	_, restored := m.RiskSnapshot()
	if restored != gate {
		t.Fatalf("restore cleared or changed the halt: %+v", restored)
	}
	call("POST", "/risk/resume", `{"confirm":true,"revision":"stale"}`, 409)
	call("POST", "/risk/resume", fmt.Sprintf(`{"confirm":true,"revision":%q}`, gate.Revision), 200)
	if _, s := m.RiskSnapshot(); s.Halted || s.Revision == gate.Revision || s.Cause != "active" {
		t.Fatal(s)
	}
}

type stalledRestore struct {
	entered chan struct{}
	release chan struct{}
}

func (s stalledRestore) Replace(ctx context.Context, _ contextstore.Replacement) error {
	close(s.entered)
	select {
	case <-s.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestHaltBypassesBlockedControlWrite(t *testing.T) {
	_, p, m := newContextBackupRestoreServer(t)
	var cfg config.AppConfig
	cfg.APIServer.AuthToken = "control-test"
	barrier := stalledRestore{entered: make(chan struct{}), release: make(chan struct{})}
	h := NewHandler(cfg, Services{Providers: p, Instances: m, Snapshots: barrier})
	snapshot := serveJSONRequest(h, "GET", "/context/backup", "", "").Body.String()
	restored := make(chan int, 1)
	go func() { restored <- serveJSONRequest(h, "POST", "/context/backup", snapshot, "control-test").Code }()
	select {
	case <-barrier.entered:
	case got := <-restored:
		t.Fatal("restore did not reach transaction", got)
	case <-time.After(2 * time.Second):
		close(barrier.release)
		t.Fatal("restore blocked before persistence")
	}
	// Deliberately skip captureReview: the emergency path cannot require
	// even the initial control-version read held up by this restore.
	stopped := make(chan int, 1)
	go func() {
		req := httptest.NewRequest("POST", "/risk/halt", strings.NewReader(`{"confirm":true}`))
		req.Header.Set("Authorization", "Bearer control-test")
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		stopped <- res.Code
	}()
	select {
	case got := <-stopped:
		if got != 200 {
			t.Error("could not stop", got)
		}
	case <-time.After(2 * time.Second):
		t.Error("emergency halt waited for the configuration lock")
	}
	close(barrier.release)
	if got := <-restored; got != 200 {
		t.Fatal(got)
	}
	if _, s := m.RiskSnapshot(); !s.Halted || s.Cause != "manual" {
		t.Fatal(s)
	}
}

func TestResumeRequiresReviewedConfigurationAndHalt(t *testing.T) {
	_, p, m := newContextBackupRestoreServer(t)
	var cfg config.AppConfig
	cfg.APIServer.AuthToken = "control-test"
	h := NewHandler(cfg, Services{Providers: p, Instances: m})
	stop := serveJSONRequest(h, "POST", "/risk/halt", `{"confirm":true}`, "control-test")
	if stop.Code != 200 {
		t.Fatal(stop.Body)
	}
	_, gate := m.RiskSnapshot()
	body := fmt.Sprintf(`{"confirm":true,"revision":%q}`, gate.Revision)
	stale := httptest.NewRequest("POST", "/risk/resume", strings.NewReader(body))
	stale.Header.Set("Authorization", "Bearer control-test")
	captureReview(h, stale)
	snapshot := serveJSONRequest(h, "GET", "/context/backup", "", "").Body.String()
	if response := serveJSONRequest(h, "POST", "/context/backup", snapshot, "control-test"); response.Code != 200 {
		t.Fatal(response.Body)
	}
	for _, expected := range []int{428, 412} {
		req := httptest.NewRequest("POST", "/risk/resume", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer control-test")
		if expected == 412 {
			req = stale
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != expected {
			t.Fatalf("resume got %d expected %d: %s", res.Code, expected, res.Body)
		}
		if _, s := m.RiskSnapshot(); s != gate {
			t.Fatal("stale resume changed order gate", s)
		}
	}
	if response := serveJSONRequest(h, "POST", "/risk/resume", body, "control-test"); response.Code != 200 {
		t.Fatal(response.Body)
	}
}

func TestLimitsAndRestoreRejectLossyRiskNumbersBeforePublication(t *testing.T) {
	for _, tc := range []struct{ field, raw string }{
		{"priceBandPercent", "1e-400"},
		{"priceBandPercent", "1.00000000000000001"},
		{"orderThrottle", "12.345678901234567891"},
		{"orderThrottle", "1e16"},
		{"priceBandPercent", "1e16"},
		{"maxRiskBreaches", "0.1"},
		{"maxConcurrentOrders", "1.00000000000000001"},
		{"maxConcurrentOrders", "9007199254740993"},
		{"threshold", "9007199254740993"},
	} {
		t.Run(tc.field+"="+tc.raw, func(t *testing.T) {
			for _, path := range []string{riskLimitsPath, contextBackupPath} {
				handler := newControlPlaneRouteInventoryHandler(t)
				read := func(p string) string {
					res := serveControlPlaneInventoryRequest(handler, "GET", p, "")
					if res.Code != 200 {
						t.Fatal(p, res.Code)
					}
					return res.Body.String()
				}
				old := read(contextBackupPath)
				state := read(riskLimitsPath)
				var snapshot, limits map[string]json.RawMessage
				if err := json.Unmarshal([]byte(old), &snapshot); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(snapshot["risk"], &limits); err != nil {
					t.Fatal(err)
				}
				if tc.field == "threshold" {
					var breaker map[string]json.RawMessage
					if err := json.Unmarshal(limits["circuitBreaker"], &breaker); err != nil {
						t.Fatal(err)
					}
					breaker[tc.field] = json.RawMessage(tc.raw)
					data, err := json.Marshal(breaker)
					if err != nil {
						t.Fatal(err)
					}
					limits["circuitBreaker"] = data
				} else {
					limits[tc.field] = json.RawMessage(tc.raw)
				}
				payload, err := json.Marshal(limits)
				if err != nil {
					t.Fatal(err)
				}
				method := "PUT"
				if path == contextBackupPath {
					method = "POST"
					// If this gets past preflight it will replace dynamic objects.
					payload = []byte(fmt.Sprintf(`{"providers":[],"lambdas":[],"risk":%s}`, payload))
				}
				got := serveControlPlaneInventoryRequest(handler, method, path, string(payload))
				if got.Code != 400 || state != read(riskLimitsPath) || old != read(contextBackupPath) {
					t.Errorf("%s %s: %d; accepted a lossy number or mutated the running configuration", method, path, got.Code)
				}
			}
		})
	}
}

func TestLimitsAcceptExplicitZeroAndEquivalentNumericNotation(t *testing.T) {
	h := newControlPlaneRouteInventoryHandler(t)
	var snapshot map[string]json.RawMessage
	res := serveControlPlaneInventoryRequest(h, "GET", riskLimitsPath, "")
	if err := json.Unmarshal(res.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"0", "0.000e-9", "0.01", "12.5000e-1", "1e-19", "9007199254740991", "5e-324"} {
		var body map[string]json.RawMessage
		if err := json.Unmarshal(snapshot["limits"], &body); err != nil {
			t.Fatal(err)
		}
		body["priceBandPercent"] = json.RawMessage(value)
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		if got := serveControlPlaneInventoryRequest(h, "PUT", riskLimitsPath, string(data)); got.Code != 200 {
			t.Errorf("%s: %d %s", value, got.Code, got.Body)
		}
	}
}
