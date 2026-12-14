// Package telemetry provides OpenTelemetry initialization and instrumentation.
package telemetry

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.32.0"
)

var globalEnvironment atomic.Value

// Config defines OpenTelemetry configuration parameters.
type Config struct {
	Enabled          bool
	OTLPEndpoint     string
	OTLPInsecure     bool
	MetricInterval   time.Duration
	ServiceName      string
	ServiceVersion   string
	ServiceNamespace string
	Environment      string
}

// DefaultConfig returns the default telemetry configuration based on environment variables.
func DefaultConfig() Config {
	version := ""
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "(devel)" {
		version = info.Main.Version
	}
	return Config{
		Enabled:      os.Getenv("OTEL_ENABLED") != "false" && os.Getenv("OTEL_METRICS_ENABLED") != "false",
		OTLPEndpoint: "", OTLPInsecure: false, MetricInterval: 30 * time.Second,
		ServiceName: "meltica", ServiceNamespace: os.Getenv("OTEL_SERVICE_NAMESPACE"),
		ServiceVersion: version, Environment: "development",
	}
}

// Provider manages OpenTelemetry meter provider (metrics only).
type Provider struct {
	meterProvider *sdkmetric.MeterProvider
}

// NewProvider initializes a new telemetry provider with the given configuration.
func NewProvider(ctx context.Context, cfg Config) (*Provider, error) {
	// Set global environment for metric labels
	globalEnvironment.Store(strings.ToLower(cfg.Environment))
	if !cfg.Enabled {
		return new(Provider), nil
	}
	res, err := newResource(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create resource: %w", err)
	}
	mp, err := newMeterProvider(ctx, res, cfg)
	if err != nil {
		return nil, fmt.Errorf("create meter provider: %w", err)
	}
	otel.SetMeterProvider(mp)
	return &Provider{meterProvider: mp}, nil
}

// Shutdown gracefully shuts down the telemetry provider.
func (p *Provider) Shutdown(ctx context.Context) error {
	if p.meterProvider == nil {
		return nil
	}
	if mErr := p.meterProvider.Shutdown(ctx); mErr != nil {
		return fmt.Errorf("shutdown meter: %w", mErr)
	}
	return nil
}

func newResource(ctx context.Context, cfg Config) (*resource.Resource, error) {
	attrs := []resource.Option{
		resource.WithAttributes(
			semconv.ServiceNameKey.String(cfg.ServiceName),
		),
	}
	if cfg.ServiceVersion != "" {
		attrs = append(attrs, resource.WithAttributes(semconv.ServiceVersionKey.String(cfg.ServiceVersion)))
	}
	if cfg.ServiceNamespace != "" {
		attrs = append(attrs, resource.WithAttributes(
			semconv.ServiceNamespaceKey.String(cfg.ServiceNamespace),
		))
	}
	if cfg.Environment != "" {
		attrs = append(attrs, resource.WithAttributes(
			attribute.String("environment", strings.ToLower(cfg.Environment)),
		))
	}
	attrs = append(attrs, resource.WithProcessRuntimeName())
	attrs = append(attrs, resource.WithProcessRuntimeVersion())
	attrs = append(attrs, resource.WithHost())
	res, err := resource.New(ctx, attrs...)
	if err != nil {
		return nil, fmt.Errorf("create telemetry resource: %w", err)
	}
	return res, nil
}

func newMeterProvider(ctx context.Context, res *resource.Resource, cfg Config) (*sdkmetric.MeterProvider, error) {
	// When no YAML override is set the SDK owns OTEL_EXPORTER_OTLP_*,
	// including the distinction between base and per-signal URLs.
	var opts []otlpmetrichttp.Option
	if cfg.OTLPEndpoint != "" {
		raw := cfg.OTLPEndpoint
		if !strings.Contains(raw, "://") {
			scheme := "https://"
			if cfg.OTLPInsecure {
				scheme = "http://"
			}
			raw = scheme + raw
		}
		endpoint, err := url.Parse(raw)
		if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" ||
			(endpoint.Scheme != "https" && endpoint.Scheme != "http") || cfg.OTLPInsecure != (endpoint.Scheme == "http") {
			return nil, fmt.Errorf("invalid OTLP base URL or conflicting otlpInsecure setting")
		}
		opts = append(opts, otlpmetrichttp.WithEndpointURL(endpoint.JoinPath("v1/metrics").String()))
	}
	exporter, err := otlpmetrichttp.New(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("create metric exporter: %w", err)
	}

	// Configure Views for histogram bucket customization
	views := createHistogramViews()

	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exporter,
			sdkmetric.WithInterval(cfg.MetricInterval),
		)),
		sdkmetric.WithView(views...),
	)
	return mp, nil
}

// Match on metric name and kind. SDK view criteria compare every populated
// field, so descriptive text and display units must not select the buckets.
func createHistogramViews() []sdkmetric.View {
	histogram := func(name string, bounds ...float64) sdkmetric.View {
		var instrument sdkmetric.Instrument
		instrument.Name = name
		instrument.Kind = sdkmetric.InstrumentKindHistogram
		var stream sdkmetric.Stream
		stream.Aggregation = sdkmetric.AggregationExplicitBucketHistogram{Boundaries: bounds, NoMinMax: false}
		return sdkmetric.NewView(instrument, stream)
	}
	return []sdkmetric.View{
		histogram("dispatcher.processing.duration", 0.1, 0.5, 1, 2, 5, 10, 25, 50, 100, 250, 500),
		histogram("pool.borrow.duration", 0.01, 0.05, 0.1, 0.5, 1, 2, 5, 10, 25, 50),
		histogram("eventbus.fanout.size", 1, 2, 5, 10, 20, 50, 100),
	}
}

// Environment returns the configured environment name for metric labels.
func Environment() string {
	env, _ := globalEnvironment.Load().(string)
	if env == "" {
		return "development"
	}
	return env
}
