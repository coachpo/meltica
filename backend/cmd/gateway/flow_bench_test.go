package main

import (
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/lab"
	"github.com/coachpo/meltica/internal/app/lambda/js"
	lr "github.com/coachpo/meltica/internal/app/lambda/runtime"
	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/app/spending"
	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/adapters/shared"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/infra/pool"
	httpserver "github.com/coachpo/meltica/internal/infra/server/http"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
	json "github.com/goccy/go-json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// This probe has no exchange client. Only slot zero submits, to a closed
// in-process venue. A marker after the measured window drains each VM.
const flowScript = `module.exports = {
 metadata: {name:"flow-clock",displayName:"Local flow clock",tag:"probe",events:["Trade"],
 config:[{name:"slot",type:"int"},{name:"stride",type:"int"},{name:"delay",type:"int"},{name:"count",type:"int"}]},
 create({runtime,config,helpers}) {
  return {onTrade(_,event,trade) {
   const n = event.seqProvider;
   if (n > config.count) {helpers.log("end", config.slot); return;}
   if (config.delay) helpers.sleep(config.delay);
   helpers.log("seen",config.slot,n);
   if (config.slot === 0 && (n-1) % config.stride === 0)
     runtime.submitOrder(event.provider,"buy","0.001",trade.price,event.symbol);
  }};
 }
}`

type flowCase struct {
	name                      string
	instances                 int
	steady, slow, halt, mixed bool
}

type flowRig struct {
	venue  *flowVenue
	bus    *flowBus
	probe  *flowProbe
	db     *pgxpool.Pool
	gate   *risk.Manager
	outbox *flowOutbox
	waits  int64
	load   []*flowLoad
}

// Use an isolated YAML to get the same risk defaults as the gateway without
// opening any user configuration, real adapter, or shared database.
func newFlowRig(b *testing.B, c flowCase, perSecond int, sample market.Slice) *flowRig {
	b.Helper()
	ctx := b.Context()
	db := testpostgres.New(b)
	b.Setenv("DATABASE_URL", db.Config().ConnString())
	b.Setenv("MELTICA_API_AUTH_TOKEN", uuid.NewString())
	file := filepath.Join(b.TempDir(), "probe.yaml")
	if err := os.WriteFile(file, []byte(`environment: ci
apiServer: {addr: "127.0.0.1:0"}
eventbus: {bufferSize: 8192, fanoutWorkers: 8}
pools:
  event: {size: 8192}
  orderRequest: {size: 4096}
strategies: {directory: registry}
telemetry: {serviceName: flow, enableMetrics: false}
`), 0600); err != nil {
		b.Fatal(err)
	}
	cfg, err := config.Load(ctx, file)
	if err != nil {
		b.Fatal(err)
	}
	conn := db.Config()
	conn.MaxConns, conn.MinConns = cfg.Database.MaxConns, cfg.Database.MinConns
	db.Close()
	db, err = pgxpool.NewWithConfig(ctx, conn)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(db.Close)

	limits, err := risk.ParseLimits(cfg.Risk)
	if err != nil {
		b.Fatal(err)
	}
	journal := &flowJournal{Journal: postgres.NewRiskJournal(db)}
	gate, err := risk.Open(ctx, limits, journal)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := gate.Close(context.Background(), true); err != nil {
			b.Error(err)
		}
	})
	snapshots := postgres.NewContextStore(db, gate.VerifyWriter)
	wallets := spending.New(postgres.NewTransferStore(db), gate.PendingIDs, gate.VerifyWriter)
	orders := postgres.NewOrderStore(db, gate.VerifyWriter)
	accounts := &ledger.Ledger{Risk: gate, Orders: orders}
	if err = accounts.Restore(ctx); err != nil {
		b.Fatal(err)
	}
	pools, err := buildPoolManager(cfg.Pools)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		drain, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := pools.Shutdown(drain); err != nil {
			b.Error(err)
		}
	})
	count := b.N * perSecond
	probe := newFlowProbe(count, c.instances)
	logger := log.New(probe, "", 0)
	outbox := &flowOutbox{Store: postgres.NewOutboxStore(db)}
	bus := &flowBus{Bus: newEventBus(cfg.Eventbus, pools, outbox, accounts, logger), probe: probe}
	b.Cleanup(bus.Close)
	venue := &flowVenue{events: make(chan *schema.Event, 2048), token: cfg.APIServer.AuthToken, journal: journal, halt: c.halt}
	venue.pub = shared.NewPublisher("isolated", venue.events, make(chan error, 4), pools, time.Now)
	registry := provider.NewRegistry()
	registry.Register("probe", func(run context.Context, _ *pool.PoolManager, _ map[string]any) (provider.Instance, error) {
		context.AfterFunc(run, venue.pub.Close)
		return venue, nil
	})
	table := dispatcher.NewTable()
	providers := provider.NewManager(ctx, registry, pools, bus, table, logger, provider.WithPersistence(snapshots), provider.WithAccountLoss(gate.Interrupt))
	b.Cleanup(providers.Wait)
	manager, err := lr.NewManager(ctx, cfg, bus, pools, providers, logger, dispatcher.NewRegistrar(table, providers), lr.WithStrategyStore(snapshots), lr.WithLedger(accounts, wallets))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(manager.Wait)
	_, err = providers.Create(ctx, config.ProviderSpec{Name: venue.Name(), Adapter: "probe", Config: map[string]any{}}, true)
	if err != nil {
		b.Fatal(err)
	}
	if _, err = manager.UpsertStrategy(ctx, []byte(flowScript), js.Upload{}); err != nil {
		b.Fatal(err)
	}
	if err = manager.RefreshJavaScriptStrategies(ctx); err != nil {
		b.Fatal(err)
	}

	jobs := archive.NewJobs(ctx)
	b.Cleanup(jobs.Close)
	data := archive.New(postgres.NewMarketStore(db), nil)
	simulator := lab.New(data, postgres.NewSimulationStore(db), manager.ResolveStrategySelector)
	handler := httpserver.NewHandler(cfg, httpserver.Services{Instances: manager, Providers: providers, Orders: orders, Snapshots: snapshots, Transfers: wallets, Markets: data, Jobs: jobs, Lab: simulator})
	venue.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/risk/halt" {
			journal.entered.Store(time.Now().UnixNano())
		}
		handler.ServeHTTP(w, r)
	}))
	b.Cleanup(venue.server.Close)
	venue.server.Client().Timeout = 30 * time.Second
	rig := &flowRig{venue: venue, bus: bus, probe: probe, db: db, gate: gate, outbox: outbox}
	if c.mixed {
		rig.prepareLoad(b, sample, data, simulator, jobs, manager)
	}
	for i := range c.instances {
		delay := 0
		if c.slow && i == c.instances-1 {
			delay = 4
		}
		settings := map[string]any{"slot": i, "delay": delay, "count": count, "stride": (perSecond + 2) / 3, "dry_run": i != 0}
		row, err := manager.Create(config.LambdaSpec{ID: "sample-" + strconv.Itoa(i), Strategy: config.LambdaStrategySpec{Identifier: "flow-clock", Config: settings}, ProviderSymbols: map[string]config.ProviderSymbols{venue.Name(): {Symbols: []string{flowSymbol}}}})
		if err != nil {
			b.Fatal(err)
		}
		if err = manager.Start(ctx, row.ID); err != nil {
			b.Fatal(err)
		}
	}
	if len(bus.queues) != c.instances {
		b.Fatalf("expected %d trade subscriptions, got %d", c.instances, len(bus.queues))
	}
	return rig
}

// One iteration is one second of offers, not one event. Preserve time ties,
// price and quantity. These are normalized inputs, not a WebSocket test.
func BenchmarkGatewayFlow(b *testing.B) {
	for _, c := range []flowCase{
		{name: "steady", instances: 8, steady: true},
		{name: "solo", instances: 1},
		{name: "multi", instances: 8},
		{name: "slow", instances: 8, slow: true},
		{name: "slowHalt", instances: 8, slow: true, halt: true},
		{name: "halt", instances: 8, halt: true},
		{name: "steadyHalt", instances: 8, steady: true, halt: true},
		{name: "mixed", instances: 8, steady: true, mixed: true},
		{name: "mixedBurst", instances: 8, mixed: true},
		{name: "mixedHalt", instances: 8, steady: true, mixed: true, halt: true},
	} {
		b.Run(c.name, func(b *testing.B) {
			window := flowSample(b)
			points := flowSecond(window.Items, c.steady)
			b.Logf("source=%s second=%d n=%d", window.Key, points[0].Time, len(points))
			rig := newFlowRig(b, c, len(points), window)
			runtime.GC()
			b.ReportAllocs()
			b.ResetTimer()
			rig.measure(b, points)
		})
	}
}

func flowSample(b *testing.B) market.Slice {
	b.Helper()
	var sample market.Slice
	if file := os.Getenv("MELTICA_ARCHIVE_SAMPLE"); file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			b.Fatal(err)
		}
		if err = json.Unmarshal(data, &sample); err != nil {
			b.Fatal(err)
		}
		if (sample.Feed != market.Trades && sample.Feed != market.Aggregates) || len(sample.Items) == 0 || sample.Next != nil || len(sample.Gaps) > 0 || sample.Validate() != nil {
			b.Fatal("expected a complete trades or aggTrades export")
		}
		return sample
	}
	sample.Key, sample.Feed = "synthetic", market.Trades
	sample.From, sample.To = 1000, 51000
	for n := int64(0); n < 50000; n++ {
		ms := sample.From + n
		sample.Items = append(sample.Items, market.Point{Time: ms, Received: ms, Sequence: n + 1, Price: "47400", Quantity: "0.001", Side: "buy", Origin: "fixture"})
	}
	return sample
}

func flowSecond(items []market.Point, steady bool) []market.Point {
	// The continuous case has a fixed input rate even when the peak is a burst.
	if steady {
		points := make([]market.Point, 100)
		for i := range points {
			points[i] = items[i%len(items)]
			points[i].Time = items[0].Time + 10*int64(i)
		}
		return points
	}
	var best []market.Point
	start := 0
	for i, p := range items {
		for p.Time-items[start].Time >= 1000 {
			start++
		}
		if i-start+1 > len(best) {
			best = items[start : i+1]
		}
	}
	return slices.Clone(best)
}

func (r *flowRig) measure(b *testing.B, points []market.Point) {
	stats := r.probe
	ctx, cancel := context.WithTimeout(b.Context(), time.Duration(b.N)*time.Second+2*time.Minute)
	defer cancel()
	r.waits = r.db.Stat().EmptyAcquireCount()
	start := time.Now()
	resources := r.observe(start)
	wait := r.startLoad(ctx, start, b.N)
	defer func() { cancel(); wait() }()
	defer func() {
		if resources != nil {
			resources()
		}
	}()
	for s := range b.N {
		for i, p := range points {
			id := s*len(points) + i
			t := start.Add(time.Duration(s)*time.Second + time.Duration(p.Time-points[0].Time)*time.Millisecond)
			if wait := time.Until(t); wait > 0 {
				time.Sleep(wait)
			}
			side := schema.TradeSideBuy
			if p.Side == "sell" {
				side = schema.TradeSideSell
			}
			stats.released[id] = time.Now()
			stats.offered[id] = stats.released[id].Sub(t)
			r.venue.pub.PublishTrade(ctx, flowSymbol, schema.TradePayload{TradeID: strconv.FormatInt(p.Sequence, 10), Price: p.Price, Quantity: p.Quantity, Side: side, Timestamp: t})
			stats.peak = max(stats.peak, len(r.venue.events))
			if ctx.Err() != nil {
				b.Fatal(ctx.Err())
			}
		}
	}
	finish := start.Add(time.Duration(b.N) * time.Second)
	if wait := time.Until(finish); wait > 0 {
		time.Sleep(wait)
	}
	// First let the dispatcher drain. A marker enters only after every queue
	// has space, so it cannot evict the last measured event.
	for r.bus.done.Load() < int64(len(stats.released)) || r.bus.backlog() > 0 {
		if ctx.Err() != nil {
			b.Fatal("drain", r.bus.done.Load(), r.bus.backlog())
		}
		time.Sleep(time.Millisecond)
	}
	r.venue.pub.PublishTrade(ctx, flowSymbol, schema.TradePayload{TradeID: "end", Price: points[len(points)-1].Price, Quantity: "0.001", Side: schema.TradeSideBuy, Timestamp: time.Now()})
	for range r.bus.queues {
		select {
		case <-ctx.Done():
			b.Fatal("VM drain", ctx.Err())
		case <-stats.complete:
		}
	}
	for r.bus.done.Load() == int64(len(stats.released)) || r.bus.reports.Load() < int64(len(r.venue.sent)) {
		if ctx.Err() != nil {
			b.Fatal("receipts", ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	elapsed := time.Since(start)
	wait()
	b.StopTimer()
	mem := resources()
	resources = nil
	stats.report(b, r, elapsed, mem)
}
