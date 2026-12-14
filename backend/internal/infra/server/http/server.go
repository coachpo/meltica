// Package httpserver exposes HTTP handlers for managing lambda strategies and risk settings.
package httpserver

import (
	"net/http"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/coachpo/meltica/internal/app/spending"
	"github.com/coachpo/meltica/internal/app/transfer"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/app/catalog"
	"github.com/coachpo/meltica/internal/app/lab"
	"github.com/coachpo/meltica/internal/app/lambda/runtime"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/infra/config"
)

const (
	maxJSONBodyBytes int64 = 1 << 20 // 1 MiB

	strategiesPath       = "/strategies"
	strategyDetailPrefix = strategiesPath + "/catalog/"
	strategyModulesPath  = strategiesPath + "/modules"
	strategyModulePrefix = strategyModulesPath + "/"
	strategyRefreshPath  = strategiesPath + "/refresh"
	strategyRegistryPath = strategiesPath + "/registry"
	strategySourceSuffix = "/source"
	strategyUsageSuffix  = "/usage"

	providersPath        = "/providers"
	providerDetailPrefix = providersPath + "/"

	adaptersPath        = "/adapters"
	adapterDetailPrefix = adaptersPath + "/"

	instancesPath        = "/strategy/instances"
	instanceDetailPrefix = instancesPath + "/"

	riskLimitsPath    = "/risk/limits"
	contextBackupPath = "/context/backup"

	instanceOrdersSuffix     = "orders"
	instanceExecutionsSuffix = "executions"
	providerBalancesSuffix   = "balances"

	defaultOrdersLimit     = 50
	defaultExecutionsLimit = 100
	defaultBalancesLimit   = 100
	maxListLimit           = 500
)

type handlerFunc func(http.ResponseWriter, *http.Request)

type httpServer struct {
	accessToken    string
	revision       string
	control        sync.RWMutex
	manager        *runtime.Manager
	providers      *provider.Manager
	orderStore     orderstore.Reader
	contextStore   contextstore.Store
	baseProviders  map[string]struct{}
	manualGate     bool
	transferReview *transfer.Service
}

type providerPayload struct {
	Name             string                 `json:"name"`
	Adapter          providerAdapterPayload `json:"adapter"`
	ClearCredentials bool                   `json:"clearCredentials,omitempty"`
	Enabled          *bool                  `json:"enabled,omitempty"`
}

type providerAdapterPayload struct {
	Identifier string         `json:"identifier"`
	Config     map[string]any `json:"config"`
}

type strategyModulePayload struct {
	MoveLatest bool   `json:"moveLatest,omitempty"`
	MoveTag    bool   `json:"moveTag,omitempty"`
	Source     string `json:"source"`
}

type strategyTagPayload struct {
	RegistryRevision string `json:"registryRevision,omitempty"`
	Hash             string `json:"hash"`
	Refresh          *bool  `json:"refresh,omitempty"`
}

type strategyRefreshPayload struct {
	RegistryRevision string   `json:"registryRevision"`
	Hashes           []string `json:"hashes"`
	Strategies       []string `json:"strategies"`
}

type instanceLinks struct {
	Self  string `json:"self,omitempty"`
	Usage string `json:"usage,omitempty"`
}

type instanceSummaryResponse struct {
	runtime.InstanceSummary
	Baseline bool          `json:"baseline"`
	Links    instanceLinks `json:"links"`
}

type instanceSnapshotResponse struct {
	runtime.InstanceSnapshot
	Baseline bool          `json:"baseline"`
	Links    instanceLinks `json:"links"`
}

// Services is the composition boundary between HTTP, runtime state and
// independent public-market workers.
type Services struct {
	Sources   *catalog.Service
	Instances *runtime.Manager
	Providers *provider.Manager
	Orders    orderstore.Reader
	Snapshots contextstore.Store
	Transfers *spending.Accounts
	Markets   *archive.Archive
	Jobs      *archive.Jobs
	Lab       *lab.Service
}

// NewHandler gives every maintained workspace the same origin and auth policy.
func NewHandler(appCfg config.AppConfig, services Services) http.Handler {
	baseProviders := make(map[string]struct{}, len(appCfg.Providers))
	for name := range appCfg.Providers {
		normalized := config.ResourceKey(string(name))
		if normalized != "" {
			baseProviders[normalized] = struct{}{}
		}
	}
	server := &httpServer{
		accessToken:    strings.TrimSpace(appCfg.APIServer.AuthToken),
		revision:       uuid.NewString(),
		control:        sync.RWMutex{},
		manager:        services.Instances,
		providers:      services.Providers,
		orderStore:     services.Orders,
		contextStore:   services.Snapshots,
		baseProviders:  baseProviders,
		manualGate:     strings.TrimSpace(appCfg.APIServer.AuthToken) != "",
		transferReview: nil,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /control/revision", server.getRevision)

	mux.Handle(strategiesPath, server.methodHandlers(map[string]handlerFunc{
		http.MethodGet: server.getStrategies,
	}))
	mux.Handle(strategyDetailPrefix, server.methodHandlers(map[string]handlerFunc{
		http.MethodGet: server.getStrategy,
	}))
	mux.Handle(strategyModulesPath, server.methodHandlers(map[string]handlerFunc{
		http.MethodGet:  server.listStrategyModules,
		http.MethodPost: server.createStrategyModule,
	}))
	mux.Handle(strategyModulePrefix, http.HandlerFunc(server.handleStrategyModule))
	mux.Handle(strategyRefreshPath, server.methodHandlers(map[string]handlerFunc{
		http.MethodPost: server.protectedChange(server.refreshStrategies),
	}))
	mux.Handle(strategyRegistryPath, server.methodHandlers(map[string]handlerFunc{
		http.MethodGet: server.exportStrategyRegistry,
	}))

	mux.Handle(providersPath, server.methodHandlers(map[string]handlerFunc{
		http.MethodGet:  server.listProviders,
		http.MethodPost: server.createProvider,
	}))
	mux.Handle(providerDetailPrefix, server.reviewed(http.HandlerFunc(server.handleProvider)))

	mux.Handle(adaptersPath, server.methodHandlers(map[string]handlerFunc{
		http.MethodGet: server.listAdapters,
	}))
	mux.Handle(adapterDetailPrefix, server.methodHandlers(map[string]handlerFunc{
		http.MethodGet: server.getAdapter,
	}))

	mux.Handle(instancesPath, server.methodHandlers(map[string]handlerFunc{
		http.MethodGet:  server.listInstances,
		http.MethodPost: server.protectedChange(server.createInstance),
	}))
	mux.Handle(instanceDetailPrefix, server.reviewed(http.HandlerFunc(server.handleInstance)))

	mux.Handle(riskLimitsPath, server.methodHandlers(map[string]handlerFunc{
		http.MethodGet: server.getRiskLimits,
		http.MethodPut: server.protectedChange(server.updateRiskLimits),
	}))

	mux.Handle(contextBackupPath, server.methodHandlers(map[string]handlerFunc{
		http.MethodGet:  server.handleContextBackupExport,
		http.MethodPost: server.protectedChange(server.handleContextBackupRestore),
	}))

	// Resuming can authorize running strategies. Check both versions
	// under the same lock as changes to their scopes and credentials.
	mux.HandleFunc("POST /risk/resume", server.resume)
	root := http.NewServeMux()
	root.Handle("/", server.serializeMutations(mux))
	// An operator stop must not queue behind a slow provider startup or
	// registry compilation. The shared order gate serializes its own writes.
	root.HandleFunc("POST /risk/halt", server.halt)
	root.HandleFunc("POST /risk/reconcile", server.reconcileOrders)
	server.mountOrders(root, appCfg.APIServer.AuthToken)
	if services.Sources != nil {
		server.mountStrategySources(root, services.Sources)
	}
	if services.Markets != nil && services.Jobs != nil {
		markets := marketAPI{data: services.Markets, jobs: services.Jobs, lab: services.Lab}
		root.Handle("/markets/", markets.routes())
	}
	if services.Lab != nil && services.Jobs != nil {
		experiments := simulationAPI{lab: services.Lab, jobs: services.Jobs}
		routes := experiments.routes()
		root.Handle("/simulations", routes)
		root.Handle("/simulations/", routes)
	}
	server.mountTransfers(root, appCfg.APIServer, services.Transfers)
	return withCORS(withMutableRouteAuth(root, appCfg.APIServer.AuthToken), appCfg.APIServer.AllowedOrigins)
}
