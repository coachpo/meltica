package telemetry

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"
	metrics "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"google.golang.org/protobuf/proto"
)

func TestMetricsExportUsesConfiguredPathAndApplicationBuckets(t *testing.T) {
	for _, key := range []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "OTEL_EXPORTER_OTLP_HEADERS", "OTEL_EXPORTER_OTLP_METRICS_HEADERS", "OTEL_EXPORTER_OTLP_COMPRESSION", "OTEL_EXPORTER_OTLP_METRICS_COMPRESSION"} {
		t.Setenv(key, "")
	}
	exported := make(chan *metrics.ExportMetricsServiceRequest, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/collector/v1/metrics" {
			t.Errorf("path = %s", r.URL.Path)
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		m := new(metrics.ExportMetricsServiceRequest)
		if err := proto.Unmarshal(raw, m); err != nil {
			t.Error(err)
		}
		exported <- m
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(200)
	}))
	defer server.Close()
	cfg := DefaultConfig()
	cfg.OTLPEndpoint = server.URL + "/collector"
	cfg.OTLPInsecure = true
	cfg.MetricInterval = time.Hour
	cfg.ServiceName = "telemetry-test"
	cfg.ServiceNamespace = "local"
	cfg.Environment = "ci"
	res, err := newResource(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	mp, err := newMeterProvider(t.Context(), res, cfg)
	if err != nil {
		t.Fatal(err)
	}
	meter := mp.Meter("test")
	want := map[string][]float64{
		"dispatcher.processing.duration": {0.1, 0.5, 1, 2, 5, 10, 25, 50, 100, 250, 500},
		"pool.borrow.duration":           {0.01, 0.05, 0.1, 0.5, 1, 2, 5, 10, 25, 50},
		"eventbus.fanout.size":           {1, 2, 5, 10, 20, 50, 100},
	}
	for name := range want {
		unit := "ms"
		if name == "eventbus.fanout.size" {
			unit = "{subscriber}"
		}
		hist, err := meter.Float64Histogram(name, metric.WithDescription("application metric"), metric.WithUnit(unit))
		if err != nil {
			t.Fatal(err)
		}
		hist.Record(t.Context(), 0.25)
	}
	if err := mp.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-exported:
		for _, resource := range data.ResourceMetrics {
			for _, scope := range resource.ScopeMetrics {
				for _, item := range scope.Metrics {
					if expected, ok := want[item.Name]; ok {
						points := item.GetHistogram().GetDataPoints()
						if len(points) != 1 || points[0].Count != 1 || !slices.Equal(points[0].ExplicitBounds, expected) {
							t.Errorf("wrong histogram %s", item.Name)
						}
						delete(want, item.Name)
					}
				}
			}
		}
		if len(want) != 0 {
			t.Errorf("missing exports %v", want)
		}
	default:
		t.Fatal("shutdown did not flush")
	}
}

func TestDisabledMetricsAndInvalidEndpoints(t *testing.T) {
	t.Setenv("OTEL_ENABLED", "false")
	cfg := DefaultConfig()
	cfg.Environment = "CI"
	p, err := NewProvider(t.Context(), cfg)
	if err != nil || p.meterProvider != nil || Environment() != "ci" {
		t.Fatalf("disabled provider: %v", err)
	}
	if err := p.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	cfg.Enabled = true
	cfg.OTLPInsecure = false
	for _, endpoint := range []string{"http://127.0.0.1:4040", "invalid://host", "https://user:test@localhost", "https://localhost?q=value"} {
		cfg.OTLPEndpoint = endpoint
		if _, err := NewProvider(t.Context(), cfg); err == nil {
			t.Fatalf("accepted conflicting or invalid endpoint")
		}
	}
}
