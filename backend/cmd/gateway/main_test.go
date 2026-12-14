package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	httpserver "github.com/coachpo/meltica/internal/infra/server/http"

	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/sourcegraph/conc"
)

func TestResolveConfigPathPrefersFlag(t *testing.T) {
	t.Setenv(configPathEnvVar, "config/app.ci.yaml")
	got := resolveConfigPath("custom/config.yaml")
	want := filepath.Clean("custom/config.yaml")
	if got != want {
		t.Fatalf("expected %s, got %s", want, got)
	}
}

func TestResolveConfigPathFallsBackToEnv(t *testing.T) {
	t.Setenv(configPathEnvVar, "config/app.ci.yaml")
	got := resolveConfigPath("")
	want := filepath.Clean("config/app.ci.yaml")
	if got != want {
		t.Fatalf("expected %s, got %s", want, got)
	}
}

func TestResolveConfigPathDefaults(t *testing.T) {
	t.Setenv(configPathEnvVar, "")
	got := resolveConfigPath("")
	want := filepath.Clean(defaultConfigPath)
	if got != want {
		t.Fatalf("expected %s, got %s", want, got)
	}
}

func TestGatewayBootstrapReturnsStartupFailure(t *testing.T) {
	var logs strings.Builder
	err := runGateway(t.Context(), log.New(&logs, "", 0), filepath.Join(t.TempDir(), "missing.yaml"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected startup error, got %v", err)
	}
	if strings.Contains(logs.String(), "listening") || strings.Contains(logs.String(), "shutdown:") {
		t.Fatalf("started the gateway before validating configuration: %s", logs.String())
	}
}

func TestGatewayBootstrapStartAPIServerIgnoresErrServerClosed(t *testing.T) {
	for _, closed := range []bool{false, true} {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		server := &http.Server{Addr: listener.Addr().String(), ReadHeaderTimeout: controlReadHeaderTimeout}
		if closed {
			if err := server.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
		} else if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
		lifecycle := &conc.WaitGroup{}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		err = serveGateway(ctx, discardGatewayLogger(), gatewayComposition{
			listener: listener, apiServer: server, lifecycle: lifecycle,
			shutdown: gracefulShutdownConfig{server: server, lifecycle: lifecycle},
		})
		if ctx.Err() != nil {
			cancel()
			t.Fatal("server error left gateway waiting for signal")
		}
		cancel()
		if closed && err != nil || !closed && !errors.Is(err, net.ErrClosed) {
			t.Fatalf("closed=%v unexpected Serve result %v", closed, err)
		}
	}
}

func TestGatewayBootstrapBuildsAPIServerFromConfig(t *testing.T) {
	server := buildAPIServer(config.AppConfig{
		APIServer: config.APIServerConfig{Addr: "127.0.0.1:9999"},
	}, httpserver.Services{})

	if server.Addr != "127.0.0.1:9999" {
		t.Fatalf("expected configured address, got %q", server.Addr)
	}
	if server.Handler == nil {
		t.Fatal("expected API server handler to be configured")
	}
	if server.ReadHeaderTimeout != controlReadHeaderTimeout {
		t.Fatalf("expected read header timeout %v, got %v", controlReadHeaderTimeout, server.ReadHeaderTimeout)
	}
}

func TestPerformGracefulShutdownPreservesOrder(t *testing.T) {
	recorder := newCallRecorder()

	performGracefulShutdown(context.Background(), discardGatewayLogger(), gracefulShutdownConfig{
		server:     recordingGracefulServer{recorder: recorder, name: "server"},
		mainCancel: func() { recorder.record("cancel") },
		lifecycle:  recordingLifecycle{recorder: recorder, name: "lifecycle"},
		dataBus:    recordingDataBus{recorder: recorder, name: "bus"},
		poolMgr:    recordingPoolManager{recorder: recorder, name: "pool"},
		telemetry:  recordingTelemetry{recorder: recorder, name: "telemetry"},
		dbPool:     recordingDatabase{recorder: recorder, name: "db"},
	})

	recorder.requireOrder(t, []string{"server", "cancel", "lifecycle", "bus", "pool", "telemetry", "db"})
}

func discardGatewayLogger() *log.Logger {
	return log.New(io.Discard, "", 0)
}

type callRecorder struct {
	mu    sync.Mutex
	calls []string
}

func newCallRecorder() *callRecorder {
	return &callRecorder{}
}

func (r *callRecorder) record(call string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
}

func (r *callRecorder) entries() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func (r *callRecorder) requireOrder(t *testing.T, want []string) {
	t.Helper()
	got := r.entries()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expected order %v, got %v", want, got)
	}
}

type recordingGracefulServer struct {
	recorder *callRecorder
	name     string
}

func (s recordingGracefulServer) Shutdown(context.Context) error {
	s.recorder.record(s.name)
	return nil
}

type recordingLifecycle struct {
	recorder *callRecorder
	name     string
}

func (l recordingLifecycle) Wait() {
	l.recorder.record(l.name)
}

type recordingDataBus struct {
	recorder *callRecorder
	name     string
}

func (b recordingDataBus) Close() {
	b.recorder.record(b.name)
}

type recordingPoolManager struct {
	recorder *callRecorder
	name     string
}

func (m recordingPoolManager) Shutdown(context.Context) error {
	m.recorder.record(m.name)
	return nil
}

type recordingTelemetry struct {
	recorder *callRecorder
	name     string
}

func (p recordingTelemetry) Shutdown(context.Context) error {
	p.recorder.record(p.name)
	return nil
}

type recordingDatabase struct {
	recorder *callRecorder
	name     string
}

func (d recordingDatabase) Close() {
	d.recorder.record(d.name)
}

func TestGatewayRejectsInvalidRiskConfig(t *testing.T) {
	tests := []struct {
		name             string
		maxPositionSize  string
		orderBurst       int
		maxRiskBreaches  int
		breakerThreshold int
		wantErr          string
	}{
		{name: "invalid decimal", maxPositionSize: "not-a-decimal", orderBurst: 1, wantErr: "maxPositionSize"},
		{name: "non-positive order burst", maxPositionSize: "10", orderBurst: 0, wantErr: "risk orderBurst"},
		{name: "negative risk breaches", maxPositionSize: "10", orderBurst: 1, maxRiskBreaches: -1, wantErr: "risk maxRiskBreaches"},
		{name: "negative breaker threshold", maxPositionSize: "10", orderBurst: 1, breakerThreshold: -1, wantErr: "risk circuitBreaker.threshold"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			strategyDir := filepath.Join(dir, "strategies")
			if err := os.Mkdir(strategyDir, 0o755); err != nil {
				t.Fatalf("create strategy dir: %v", err)
			}
			cfgPath := filepath.Join(dir, "app.yaml")
			contents := fmt.Sprintf(`environment: dev
eventbus:
  bufferSize: 1
  fanoutWorkers: 1
pools:
  event:
    size: 1
    waitQueueSize: 1
  orderRequest:
    size: 1
    waitQueueSize: 1
risk:
  maxPositionSize: %q
  maxNotionalValue: "1000"
  notionalCurrency: USD
  orderThrottle: 5
  orderBurst: %d
  maxConcurrentOrders: 0
  priceBandPercent: 1
  maxRiskBreaches: %d
  circuitBreaker:
    enabled: false
    threshold: %d
apiServer:
  addr: "127.0.0.1:0"
telemetry:
  serviceName: test-gateway
strategies:
  directory: %q
database:
  runMigrations: false
`, tt.maxPositionSize, tt.orderBurst, tt.maxRiskBreaches, tt.breakerThreshold, strategyDir)
			if err := os.WriteFile(cfgPath, []byte(contents), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}

			_, err := composeGateway(context.Background(), discardGatewayLogger(), cfgPath, func() {})
			if err == nil {
				t.Fatal("expected gateway composition to reject invalid risk config")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tt.wantErr, err)
			}
		})
	}
}
