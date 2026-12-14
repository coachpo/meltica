// Package config manages application configuration loading and validation.
package config

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
)

// EventbusConfig sets in-memory event bus sizing characteristics.
type EventbusConfig struct {
	BufferSize               int                 `yaml:"bufferSize"`
	FanoutWorkers            FanoutWorkerSetting `yaml:"fanoutWorkers"`
	ExtensionPayloadCapBytes int                 `yaml:"extensionPayloadCapBytes"`
}

type fanoutWorkerKind int

const (
	fanoutWorkerUnset fanoutWorkerKind = iota
	fanoutWorkerExplicit
	fanoutWorkerAuto
	fanoutWorkerDefault
)

// FanoutWorkerSetting encapsulates the fanout worker configuration allowing both numeric and symbolic values.
type FanoutWorkerSetting struct {
	kind  fanoutWorkerKind
	value int
}

// UnmarshalYAML supports integer, "auto", and "default" values for fanout workers.
func (s *FanoutWorkerSetting) UnmarshalYAML(node *yaml.Node) error {
	if node == nil {
		*s = FanoutWorkerSetting{kind: fanoutWorkerUnset, value: 0}
		return nil
	}

	text := strings.TrimSpace(node.Value)
	if text == "" {
		s.kind = fanoutWorkerUnset
		s.value = 0
		return nil
	}

	lower := strings.ToLower(text)
	switch lower {
	case "auto":
		s.kind = fanoutWorkerAuto
		s.value = 0
		return nil
	case "default":
		s.kind = fanoutWorkerDefault
		s.value = 0
		return nil
	}

	// Attempt numeric parse for both explicit integers and scalar yaml ints.
	val, err := strconv.Atoi(text)
	if err != nil {
		return fmt.Errorf("fanoutWorkers: invalid value %q", node.Value)
	}
	if val <= 0 {
		return fmt.Errorf("fanoutWorkers: numeric value must be > 0")
	}
	s.kind = fanoutWorkerExplicit
	s.value = val
	return nil
}

// resolve returns the effective worker count derived from the setting.
func (s FanoutWorkerSetting) resolve() int {
	switch s.kind {
	case fanoutWorkerExplicit:
		return s.value
	case fanoutWorkerAuto:
		if cores := runtime.NumCPU(); cores > 0 {
			return cores
		}
		return 4
	case fanoutWorkerDefault, fanoutWorkerUnset:
		return 4
	default:
		return 4
	}
}

// FanoutWorkerCount returns the resolved worker count for use by runtime components.
func (c EventbusConfig) FanoutWorkerCount() int {
	return c.FanoutWorkers.resolve()
}

// ObjectPoolConfig describes sizing for a single named pool.
type ObjectPoolConfig struct {
	Size          int `yaml:"size"`
	WaitQueueSize int `yaml:"waitQueueSize"`
}

// PoolConfig controls pooled object capacities.
type PoolConfig struct {
	Event        ObjectPoolConfig `yaml:"event"`
	OrderRequest ObjectPoolConfig `yaml:"orderRequest"`
}

// QueueSize returns the effective pending borrower queue size, defaulting to Size.
func (c ObjectPoolConfig) QueueSize() int {
	if c.WaitQueueSize <= 0 {
		return c.Size
	}
	return c.WaitQueueSize
}

// APIServerConfig configures the gateway's HTTP control surface.
type APIServerConfig struct {
	ManualTransfers bool     `yaml:"manualTransfers"`
	Addr            string   `yaml:"addr"`
	AuthToken       string   `yaml:"authToken"`
	AllowedOrigins  []string `yaml:"allowedOrigins"`
}

// TelemetryConfig configures OTLP exporters (metrics only).
type TelemetryConfig struct {
	OTLPEndpoint  string `yaml:"otlpEndpoint"`
	ServiceName   string `yaml:"serviceName"`
	OTLPInsecure  bool   `yaml:"otlpInsecure"`
	EnableMetrics bool   `yaml:"enableMetrics"`
}

// StrategiesConfig separates the gateway registry from Git's optional
// dedicated client configuration. Both paths are relative to the YAML file.
type StrategiesConfig struct {
	MarketplaceGitConfig string `yaml:"marketplaceGitConfig"`
	Directory            string `yaml:"directory"`
}

// DatabaseConfig controls PostgreSQL connectivity and migration behaviour.
type DatabaseConfig struct {
	DSN               string        `yaml:"dsn"`
	MaxConns          int32         `yaml:"maxConns"`
	MinConns          int32         `yaml:"minConns"`
	MaxConnLifetime   time.Duration `yaml:"maxConnLifetime"`
	MaxConnIdleTime   time.Duration `yaml:"maxConnIdleTime"`
	HealthCheckPeriod time.Duration `yaml:"healthCheckPeriod"`
	RunMigrations     bool          `yaml:"runMigrations"`
}

func (c *DatabaseConfig) applyDefaults() {
	c.DSN = strings.TrimSpace(c.DSN)
	if c.MaxConns <= 0 {
		c.MaxConns = 16
	}
	if c.MinConns <= 0 {
		c.MinConns = 1
	}
	if c.MinConns > c.MaxConns {
		c.MinConns = c.MaxConns
	}
	if c.MaxConnLifetime <= 0 {
		c.MaxConnLifetime = 30 * time.Minute
	}
	if c.MaxConnIdleTime <= 0 {
		c.MaxConnIdleTime = 5 * time.Minute
	}
	if c.HealthCheckPeriod <= 0 {
		c.HealthCheckPeriod = 30 * time.Second
	}
}

func (c DatabaseConfig) validate() error {
	if strings.TrimSpace(c.DSN) == "" {
		return fmt.Errorf("set DATABASE_URL or database.dsn")
	}
	if c.MaxConns <= 0 {
		return fmt.Errorf("maxConns must be >0")
	}
	if c.MinConns < 0 {
		return fmt.Errorf("minConns must be >=0")
	}
	if c.MinConns > c.MaxConns {
		return fmt.Errorf("minConns must be <= maxConns")
	}
	if c.MaxConnLifetime <= 0 {
		return fmt.Errorf("maxConnLifetime must be >0")
	}
	if c.MaxConnIdleTime <= 0 {
		return fmt.Errorf("maxConnIdleTime must be >0")
	}
	if c.HealthCheckPeriod <= 0 {
		return fmt.Errorf("healthCheckPeriod must be >0")
	}
	return nil
}

// AppConfig is the unified Meltica application configuration sourced from YAML.
type AppConfig struct {
	Environment Environment                 `yaml:"environment"`
	Providers   map[Provider]map[string]any `yaml:"providers"`
	Eventbus    EventbusConfig              `yaml:"eventbus"`
	Pools       PoolConfig                  `yaml:"pools"`
	Risk        schema.RiskConfig           `yaml:"risk"`
	APIServer   APIServerConfig             `yaml:"apiServer"`
	Telemetry   TelemetryConfig             `yaml:"telemetry"`
	Strategies  StrategiesConfig            `yaml:"strategies"`
	Database    DatabaseConfig              `yaml:"database"`
}

func defaultRiskConfig() schema.RiskConfig {
	return schema.RiskConfig{
		PreTrade:            schema.PreTradeConfig{Orders: []schema.OrderLimitConfig{}, MaxSignalAge: "", MaxBalanceAge: "", MaxThrottleWait: "", MaxPriceAge: ""},
		MaxPositionSize:     "250",
		MaxNotionalValue:    "50000",
		NotionalCurrency:    "USDT",
		OrderThrottle:       5,
		OrderBurst:          3,
		MaxConcurrentOrders: 6,
		PriceBandPercent:    1.0,
		AllowedOrderTypes:   []string{"Limit", "Market"},
		KillSwitchEnabled:   true,
		MaxRiskBreaches:     3,
		CircuitBreaker: schema.CircuitBreakerConfig{
			Enabled:   true,
			Threshold: 4,
			Cooldown:  "90s",
		},
	}
}

func (c *AppConfig) applyRiskDefaults(riskProvided bool) {
	if riskProvided {
		return
	}
	c.Risk = defaultRiskConfig()
}

// Load reads and validates an AppConfig from the provided YAML file.
func Load(ctx context.Context, configPath string) (AppConfig, error) {
	if err := ctx.Err(); err != nil {
		return AppConfig{}, fmt.Errorf("read config: %w", err)
	}

	reader, closer, err := openConfigFile(configPath)
	if err != nil {
		return AppConfig{}, err
	}
	defer closer()

	data, err := io.ReadAll(reader)
	if err != nil {
		return AppConfig{}, fmt.Errorf("read config: %w", err)
	}

	var cfg AppConfig
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return AppConfig{}, fmt.Errorf("unmarshal config: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return AppConfig{}, fmt.Errorf("expected exactly one YAML configuration document")
	}

	var fields struct {
		Risk map[string]yaml.Node `yaml:"risk"`
	}
	if err := yaml.Unmarshal(data, &fields); err != nil {
		return AppConfig{}, fmt.Errorf("decode risk fields: %w", err)
	}
	if err := validateRiskNumbers(cfg.Risk, fields.Risk); err != nil {
		return AppConfig{}, err
	}
	cfg.applyRiskDefaults(len(fields.Risk) > 0)
	if dsn := strings.TrimSpace(os.Getenv("DATABASE_URL")); dsn != "" {
		if configured := strings.TrimSpace(cfg.Database.DSN); configured != "" && configured != dsn {
			return AppConfig{}, fmt.Errorf("conflicting DATABASE_URL and database.dsn; specify one database")
		}
		cfg.Database.DSN = dsn
	}
	if token := strings.TrimSpace(os.Getenv("MELTICA_API_AUTH_TOKEN")); token != "" {
		cfg.APIServer.AuthToken = token
	}

	if err := cfg.normalise(); err != nil {
		return AppConfig{}, err
	}

	for _, path := range []*string{&cfg.Strategies.Directory, &cfg.Strategies.MarketplaceGitConfig} {
		if *path == "" || filepath.IsAbs(*path) {
			continue
		}
		dir, err := filepath.Abs(filepath.Dir(strings.TrimSpace(configPath)))
		if err != nil {
			return AppConfig{}, fmt.Errorf("resolve config directory: %w", err)
		}
		*path = filepath.Join(dir, *path)
	}
	if err := cfg.Validate(); err != nil {
		return AppConfig{}, err
	}

	return cfg, nil
}

func (c *AppConfig) normalise() error {
	normalised := make(map[Provider]map[string]any, len(c.Providers))
	names := make(map[string]bool, len(c.Providers))
	for key, value := range c.Providers {
		normalizedKey := Provider(normalizeProviderName(string(key)))
		keyName := ResourceKey(string(normalizedKey))
		if names[keyName] {
			return fmt.Errorf("duplicate provider name %q", normalizedKey)
		}
		names[keyName] = true
		normalised[normalizedKey] = value
	}
	c.Providers = normalised

	c.Environment = Environment(strings.ToLower(strings.TrimSpace(string(c.Environment))))
	c.APIServer.Addr = strings.TrimSpace(c.APIServer.Addr)
	c.APIServer.AuthToken = strings.TrimSpace(c.APIServer.AuthToken)
	c.Telemetry.OTLPEndpoint = strings.TrimSpace(c.Telemetry.OTLPEndpoint)
	c.Telemetry.ServiceName = strings.TrimSpace(c.Telemetry.ServiceName)

	if c.Eventbus.ExtensionPayloadCapBytes == 0 {
		c.Eventbus.ExtensionPayloadCapBytes = eventbus.DefaultExtensionPayloadCapBytes
	}

	c.Strategies.MarketplaceGitConfig = strings.TrimSpace(c.Strategies.MarketplaceGitConfig)
	strategyDir := strings.TrimSpace(c.Strategies.Directory)
	if strategyDir == "" {
		strategyDir = "../data/strategies"
	}
	c.Strategies.Directory = filepath.Clean(strategyDir)

	c.Database.applyDefaults()

	return nil
}

// Validate performs semantic validation on the configuration.
func (c AppConfig) Validate() error {
	switch c.Environment {
	case EnvDev, EnvStaging, EnvProd, EnvCI:
	default:
		return fmt.Errorf("environment must be one of dev, staging, prod, ci")
	}

	if c.Eventbus.BufferSize <= 0 {
		return fmt.Errorf("eventbus bufferSize must be >0")
	}
	if c.Eventbus.FanoutWorkerCount() <= 0 {
		return fmt.Errorf("eventbus fanoutWorkers must be >0")
	}
	if c.Eventbus.ExtensionPayloadCapBytes <= 0 {
		return fmt.Errorf("eventbus extensionPayloadCapBytes must be >0")
	}

	if c.Pools.Event.Size <= 0 {
		return fmt.Errorf("pools.event.size must be >0")
	}
	if c.Pools.Event.WaitQueueSize < 0 {
		return fmt.Errorf("pools.event.waitQueueSize must be >=0")
	}
	if c.Pools.OrderRequest.Size <= 0 {
		return fmt.Errorf("pools.orderRequest.size must be >0")
	}
	if c.Pools.OrderRequest.WaitQueueSize < 0 {
		return fmt.Errorf("pools.orderRequest.waitQueueSize must be >=0")
	}

	if strings.TrimSpace(c.APIServer.Addr) == "" {
		return fmt.Errorf("apiServer addr required")
	}
	for _, origin := range c.APIServer.AllowedOrigins {
		u, err := url.Parse(origin)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" || origin != u.Scheme+"://"+u.Host || strings.Contains(u.Host, "*") {
			return fmt.Errorf("apiServer.allowedOrigins must contain exact http(s) origins without paths")
		}
	}
	if c.APIServer.ManualTransfers && strings.TrimSpace(c.APIServer.AuthToken) == "" {
		return fmt.Errorf("manual transfers require an API bearer token")
	}
	if requiresAPIServerAuthToken(c.Environment) && strings.TrimSpace(c.APIServer.AuthToken) == "" {
		return fmt.Errorf("apiServer authToken required for %s environment", c.Environment)
	}

	if _, err := risk.ParseLimits(c.Risk); err != nil {
		return fmt.Errorf("risk %w", err)
	}

	if strings.TrimSpace(c.Telemetry.ServiceName) == "" {
		return fmt.Errorf("telemetry serviceName required")
	}
	if strings.TrimSpace(c.Strategies.Directory) == "" {
		return fmt.Errorf("strategies directory required")
	}

	if err := c.Database.validate(); err != nil {
		return fmt.Errorf("database: %w", err)
	}

	return nil
}

func requiresAPIServerAuthToken(env Environment) bool {
	switch env {
	case EnvDev:
		return false
	case EnvStaging, EnvProd, EnvCI:
		return true
	default:
		return false
	}
}

func openConfigFile(path string) (io.Reader, func(), error) {
	candidate := strings.TrimSpace(path)
	candidate = filepath.Clean(candidate)

	file, err := os.Open(candidate) // #nosec G304 -- path is operator controlled.
	if err != nil {
		return nil, nil, fmt.Errorf("open app config: %w", err)
	}
	return file, func() { _ = file.Close() }, nil
}
