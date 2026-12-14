package lab

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/simulation"
)

// These scripts run through the project loader/Goja VM. There is deliberately
// no provider, credential, HTTP client or order writer in this fixture.
const probe = `
 const atLoad=Date.now();
 module.exports = {
  metadata:{name:"clock-probe",displayName:"Clock probe",tag:"v1",events:["Trade","ExecReport","KlineSummary"]},
  create({config,runtime,helpers}){
   if(config.dry_run!==false || !runtime.isSimulation() || runtime.isDryRun())throw Error("wrong venue");
   let seen=0;
   return {
    onTrade(ctx,evt,trade,price){
     if(ctx!==null || trade.symbol || price!==runtime.getLastPrice())throw Error("bad context");
     helpers.log(atLoad,Date.now(),price,Math.random(),Object.keys(config).join("|"));
     if(seen++===0) {
      helpers.sleep("2ms");
      runtime.submitMarketOrder(evt.provider,"buy","1",evt.symbol);
     }
    },
    onOrderAcknowledged(ctx,evt,p){helpers.log("ack",p.filledQuantity)},
    onOrderFilled(ctx,evt,p){helpers.log("filled",p.filledQuantity);runtime.submitOrder(evt.provider,"sell","1","120",evt.symbol)},
    onKlineSummary(ctx,evt,k){helpers.log("bar",Date.now(),k.closePrice)}
   };
  }
 };
`

type localStore struct {
	market.Store
	i    market.Instrument
	data map[string][]market.Point
	gap  bool
}

func (s *localStore) Instrument(context.Context, string) (market.Instrument, error) { return s.i, nil }
func (s *localStore) Read(_ context.Context, w market.Window, _ market.Cursor, _ int32) (market.Slice, error) {
	page := market.Slice{Window: w}
	for _, p := range s.data[w.Feed] {
		if w.Contains(p.Time) {
			page.Items = append(page.Items, p)
		}
	}
	if s.gap {
		page.Gaps = []market.Span{w.Span}
	}
	return page, nil
}

type memoryReports map[string]simulation.Report

func (m memoryReports) Gzip(context.Context, string) ([]byte, error) {
	return nil, simulation.ErrNotFound
}

func (m memoryReports) Save(_ context.Context, r simulation.Report) error {
	m[r.Header.ID] = r
	return nil
}
func (m memoryReports) Load(_ context.Context, id string) (simulation.Report, error) {
	return m[id], nil
}
func (m memoryReports) List(_ context.Context, _ simulation.Search, live []simulation.Header) (simulation.Index, error) {
	items := slices.Clone(live)
	for id, r := range m {
		if !slices.ContainsFunc(live, func(h simulation.Header) bool { return h.ID == id }) {
			items = append(items, r.Header)
		}
	}
	return simulation.Index{Runs: items, Active: int64(len(live)), Total: int64(len(items))}, nil
}

func loadProbe(t *testing.T, code string) (*js.Loader, *js.Module) {
	t.Helper()
	l, err := js.NewLoader(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.Store(t.Context(), []byte(code), js.Upload{})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	return l, res.Module
}

func setup(t *testing.T, code string) (*Service, *localStore, simulation.Request, *js.Module) {
	t.Helper()
	l, module := loadProbe(t, code)
	s := &localStore{i: market.Instrument{
		Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y",
		Base: "X", Quote: "Y", Minimum: "0.1", Step: "0.1", Tick: "0.1", Model: "spot", Category: "spot", State: "live", Listed: true, Feeds: []string{market.Trades, market.Bars},
	}, data: make(map[string][]market.Point)}
	req := simulation.Request{Window: interval(s.i.Key, "trades", 1000000, 2000000), Selector: module.Name, Config: map[string]any{"z": true, "a": "abc"}, Seed: 4, Parameters: simulation.Parameters{
		Cash: "1000", Base: "0", MakerBPS: "0", TakerBPS: "0", HalfSpreadBPS: "0", SlippageBPS: "0", Participation: "100", MaxAge: 5000, Leverage: 1,
		MaintenanceBPS: "40", SettlementBPS: "0", DataLatency: 3, OrderLatency: 10,
	}}
	service := New(archive.New(s, nil), memoryReports{}, l.ResolveReference)
	return service, s, req, module
}

func exec(t *testing.T, s *Service, id string, req simulation.Request) simulation.Report {
	t.Helper()
	work, err := s.Prepare(t.Context(), "backtest", req, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := work.register(id)(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	report, err := s.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return report
}
func trade(at int64, value string) market.Point {
	return market.Point{Time: at, Sequence: at, Origin: "fixture", Quantity: "2", Price: value, Side: "buy"}
}

func TestCausalReplayIsDeterministicAndUsesThePinnedVM(t *testing.T) {
	s, store, req, module := setup(t, probe)
	store.data["trades"] = []market.Point{trade(1000010, "100"), trade(1000015, "110"), trade(1000030, "102"), trade(1000050, "121")}
	a := exec(t, s, "a", req)
	req.Selector = module.Name + "@" + module.Hash
	b := exec(t, s, "b", req)
	if a.InputHash != b.InputHash || !reflect.DeepEqual(a.Result, b.Result) || !reflect.DeepEqual(a.Logs, b.Logs) {
		t.Fatal("fixed run was not repeatable")
	}
	if a.Header.Fills != 2 || a.Header.Hash != module.Hash || a.Header.PNL != "18" || a.Result.Orders[0].Due != 1000025 || a.Result.Fills[0].Time != 1000030 {
		t.Fatalf("clock or matching error: %+v", a)
	}
	if !strings.HasPrefix(a.Logs[0], "1000000 1000013 100 ") || !strings.HasSuffix(a.Logs[0], "a|dry_run|z") || !slices.Contains(a.Logs, "ack 0") || !slices.Contains(a.Logs, "filled 1") {
		t.Fatal(a.Logs)
	}
	store.data["trades"][3].Price = "95"
	c := exec(t, s, "c", req)
	if a.InputHash == c.InputHash || a.Header.PNL == c.Header.PNL || !reflect.DeepEqual(a.Result.Curve[:3], c.Result.Curve[:3]) || a.Logs[0] != c.Logs[0] ||
		!reflect.DeepEqual(a.Result.Orders[0], c.Result.Orders[0]) || a.Result.Orders[1].Sent != c.Result.Orders[1].Sent {
		t.Fatal("future observation affected the prefix")
	}
	if _, ok := req.Config["dry_run"]; ok {
		t.Fatal("caller config mutated")
	}
	if _, err := s.PaperAction(t.Context(), "a", "", simulation.Intent{}); !errors.Is(err, simulation.ErrNotFound) {
		t.Fatal("backtest accepted a manual order")
	}
}

func TestBacktestKeepsCatalogEvidenceAwayFromTheStrategy(t *testing.T) {
	s, store, req, _ := setup(t, `
		module.exports = {
		 metadata:{name:"listing-audit",displayName:"Catalog audit",tag:"1",events:["Trade"]},
		 create({runtime,helpers}){
		  return {onTrade(){
		   const i=runtime.getInstrument();
		   if (i.observedAt || i.retainedTermsAt || i.listed || i.state) throw Error("future catalog signal");
		   helpers.log(i.key,i.tick);
		  }};
		 }
		};
	`)
	store.data[market.Trades] = []market.Point{trade(1000010, "100")}
	store.i.Listed, store.i.Observed, store.i.RetainedTermsAt = false, 4000000, 3000000
	if _, err := s.Prepare(t.Context(), "backtest", req, store.i.RetainedTermsAt); !errors.Is(err, ErrListingChanged) {
		t.Fatalf("accepted obsolete catalog review: %v", err)
	}
	work, err := s.Prepare(t.Context(), "backtest", req, store.i.Observed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := work.register("terms")(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	report, err := s.Get(t.Context(), "terms")
	if err != nil || !reflect.DeepEqual(report.Instrument, store.i) || !slices.Equal(report.Logs, []string{"okx:SPOT:X-Y 0.1"}) {
		t.Fatalf("report lost catalog evidence or VM missed terms: %+v %v", report, err)
	}
}

func TestClosedBarIsVisibleOnlyAtCloseAndMissingDataCannotTrade(t *testing.T) {
	s, store, req, _ := setup(t, probe)
	req.Window = interval(store.i.Key, market.Bars, 60000, 240000)
	for k, raw := range []string{"100", "101", "102"} {
		p := trade(int64(k+1)*60000, raw)
		p.Open, p.High, p.Low = raw, "1000", "0.1"
		if k == 1 {
			p.Quantity = "0"
		}
		store.data[market.Bars] = append(store.data[market.Bars], p)
	}
	a := exec(t, s, "bars", req)
	if a.Logs[0] != "bar 120003 100" || a.Result.Orders[0].Sent != 120005 || a.Result.Orders[0].State != "CANCELLED" || len(a.Result.Fills) != 0 {
		t.Fatalf("early bar, future high or zero liquidity used: %+v", a)
	}
	store.gap = true
	work, err := s.Prepare(t.Context(), "backtest", req, 0)
	if err != nil {
		t.Fatal(err)
	}
	result, err := work.register("bad")(t.Context(), nil)
	report, _ := s.Get(t.Context(), "bad")
	if err == nil || len(result.Gaps) != 1 || report.Header.State != "failed" || report.Header.Orders != 0 {
		t.Fatalf("traded across a gap: %+v", report)
	}
}

func TestPaperBookSuspendsOnGapsAndStaleTicks(t *testing.T) {
	service, store, req, module := setup(t, probe)
	r := &run{meta: simulation.Report{Instrument: store.i, Request: req, Header: simulation.Header{Mode: "paper", State: "running", Feed: "trades"}}, inputs: sha256.New()}
	newBook, err := simulation.Prepare(store.i, req.Parameters)
	if err != nil {
		t.Fatal(err)
	}
	r.engine = newBook()
	now := int64(1000000)
	r.now = func() time.Time { return time.UnixMilli(now) }
	r.vm, err = js.NewSandbox(t.Context(), module, req.Config, store.i, r.engine, now, 1, log.New(&r.logger, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	defer r.vm.Close()
	service.active["paper"] = r
	check := func(want string) {
		t.Helper()
		if report, err := service.Get(t.Context(), "paper"); err != nil || report.Header.State != want {
			t.Fatalf("active status %s wanted %s: %v", report.Header.State, want, err)
		}
	}
	check("waiting")
	sink := forward{run: r}
	if err := sink.Observe(t.Context(), trade(now, "100")); err != nil {
		t.Fatal(err)
	}
	if len(r.engine.OpenOrders()) != 1 {
		t.Fatal("strategy did not route locally")
	}
	check("running")
	now += 10000
	check("stale")
	if err := sink.Observe(t.Context(), trade(now-9999, "80")); err != nil {
		t.Fatal(err)
	}
	if r.engine.Active() || r.meta.Header.State != "suspended" || len(r.engine.OpenOrders()) != 0 || len(r.engine.Snapshot().Fills) != 0 {
		t.Fatal("stale observation caused a fill")
	}
	check("suspended")
	if _, err := service.PaperAction(t.Context(), "paper", "", simulation.Intent{}); err == nil {
		t.Fatal("manual order using stale data")
	}
	now += 50
	if err := sink.Observe(t.Context(), trade(now, "100")); err != nil {
		t.Fatal(err)
	}
	id, err := service.PaperAction(t.Context(), "paper", "", simulation.Intent{Side: "BUY", Type: "LIMIT", Quantity: "1", Price: "100"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PaperAction(t.Context(), "paper", id, simulation.Intent{}); err != nil {
		t.Fatal(err)
	}
	now += 50
	if err := sink.Observe(t.Context(), trade(now, "100")); err != nil {
		t.Fatal(err)
	}
	report, _ := service.Get(t.Context(), "paper")
	if report.Result.Orders[1].Reason != "requested" || len(report.Result.Fills) != 0 {
		t.Fatalf("cancel failed: %+v", report.Result)
	}
	if _, err := service.PaperAction(t.Context(), "paper", "", simulation.Intent{Side: "BUY", Type: "MARKET", Quantity: "1"}); err != nil {
		t.Fatal(err)
	}
	if err := sink.Gap(market.Span{From: now, To: now + 50}); err != nil {
		t.Fatal(err)
	}
	now += 60
	if err := sink.Observe(t.Context(), trade(now, "90")); err != nil {
		t.Fatal(err)
	}
	page, err := service.List(t.Context(), simulation.Search{Limit: 10})
	if err != nil || page.Active != 1 || page.Total != 1 || len(page.Runs) != 1 || page.Runs[0].Fills != 0 || len(r.meta.Gaps) != 2 {
		t.Fatal("crossed a disconnect")
	}
}

func TestFuturesUseHistoricalMarksAndSettledFunding(t *testing.T) {
	s, store, req, _ := setup(t, probe)
	i := &store.i
	i.Category, i.Model, i.Face, i.Multiplier, i.Rule, i.ContractType, i.Settle = "perpetual", "future", "1", "1", "normal", "linear", "Y"
	req.Window = interval(i.Key, "trades", 120000, 240000)
	store.data["trades"] = []market.Point{trade(120001, "100"), trade(120100, "100"), trade(180001, "110")}
	store.data["mark1m"] = []market.Point{trade(60000, "99"), trade(120000, "110"), trade(180000, "999")}
	store.data["funding"] = []market.Point{trade(180000, "0.01")}
	a := exec(t, s, "future", req)
	if a.Result.Balance.Funding != "-1.1" || a.Header.PNL != "8.9" || a.Result.Curve[0].Mark != "99" || a.Result.Curve[1].Mark != "99" || a.Result.Curve[2].Kind != "funding" || a.Result.Curve[3].Mark != "110" {
		t.Fatalf("wrong valuation: %+v", a.Result)
	}
}

func TestSimulationRejectsPrivateFieldsAndLeaksNoRuntime(t *testing.T) {
	s, _, req, _ := setup(t, probe)
	for n, input := range []map[string]any{nil, {"dry_run": false}, {"nested": map[string]any{"api_key": "test"}}} {
		req.Config = input
		if _, err := s.Prepare(t.Context(), "backtest", req, 0); err == nil {
			t.Fatal("invalid simulation accepted", strconv.Itoa(n))
		}
	}
}

func TestQuietMarketStillMarksPositionsAndFundingHaltIsNotFailure(t *testing.T) {
	for _, funding := range []bool{false, true} {
		s, store, req, _ := setup(t, probe)
		i := &store.i
		i.Category, i.Model, i.Face, i.Multiplier, i.Rule, i.ContractType, i.Settle = "perpetual", "future", "0.1", "1", "normal", "linear", "Y"
		req.Parameters.Cash, req.Parameters.Leverage = "1.1", 10
		req.Window = interval(i.Key, "trades", 120000, 300000)
		store.data["trades"] = []market.Point{trade(120001, "100"), trade(120100, "100"), trade(240001, "100")}
		low := "80"
		if funding {
			low = "100"
			store.data["funding"] = []market.Point{trade(180000, "0.11")}
		}
		store.data["mark1m"] = []market.Point{trade(60000, "100"), trade(120000, low), trade(180000, "100"), trade(240000, "100")}
		a := exec(t, s, "quiet", req)
		if a.Header.State != "halted" || a.Result.Halted != "maintenance_breach" || a.Header.Observations != 2 || a.Result.Curve[2].Time != 180000 || len(a.Result.Curve) != 3 {
			t.Fatalf("traded across a margin breach: %+v", a)
		}
		if a.Result.Curve[2].Price != "" || a.Result.Curve[2].Volume != "" {
			t.Fatal("synthetic trade on mark")
		}
	}
}

func TestQuietTailAndPreparedWorkKeepIndependentInputs(t *testing.T) {
	s, store, req, _ := setup(t, `module.exports={metadata:{name:"timer",tag:"v1",displayName:"Timer",events:["Trade"]},create({runtime,config}){
 return {onTrade(){runtime.placeOrder({side:"buy",quantity:"1",price:config.price,type:"limit",expireAt:1010000})}}
 }}`)
	store.data["trades"] = []market.Point{trade(1000010, "100")}
	req.Config = map[string]any{"price": "80"}
	work, err := s.Prepare(t.Context(), "backtest", req, 0)
	if err != nil {
		t.Fatal(err)
	}
	req.Config["price"] = "120"
	for _, id := range []string{"a", "b"} {
		if _, err := work.register(id)(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		r, _ := s.Get(t.Context(), id)
		if len(r.Result.Orders) != 1 || r.Result.Orders[0].Price != "80" || r.Result.Orders[0].State != "EXPIRED" || r.Result.Orders[0].Completed != 1010000 || r.Result.Balance.Frozen != "0" || r.Request.Config["price"] != "80" {
			t.Fatalf("bad prepared window: %+v", r.Result)
		}
	}
}

func TestVirtualCallbacksSeeTheirOwnAccountAndCanCancel(t *testing.T) {
	s, store, req, _ := setup(t, `module.exports={metadata:{name:"account",tag:"v1",displayName:"Account",events:["Trade","ExecReport","BalanceUpdate"]},
 create({runtime,helpers}){
 let n=0,id
 return {
 onTrade(){if(++n===1)runtime.placeOrder({side:"buy",quantity:"1",type:"market"})},
 onOrderAcknowledged(_,e,p){
  helpers.log("ack",p.filledQuantity,runtime.getOpenOrders().length,runtime.getAccount().position)
 },
 onOrderFilled(){
  helpers.log("filled",runtime.getOpenOrders().length,runtime.getAccount().position)
  id=runtime.submitOrder("","sell","1","120")
  runtime.cancelOrder(id)
 },
 onOrderCancelled(_,e,p){helpers.log("cancel",p.clientOrderId===id)},
 onBalanceUpdate(_,e,b){helpers.log(e.symbol,b.currency,b.total,b.available)}
 }
 }}`)
	store.data["trades"] = []market.Point{trade(1000010, "100"), trade(1000030, "100"), trade(1000060, "125")}
	a := exec(t, s, "account", req)
	if !slices.Equal(a.Logs, []string{"ack 0 1 0", "filled 0 1", "X X 1 1", "Y Y 900 900", "ack 0 1 1", "cancel true"}) {
		t.Fatal(a.Logs)
	}
	if a.Header.Fills != 1 || a.Result.Orders[1].Reason != "requested" || a.Result.Balance.HeldUnits != "0" {
		t.Fatalf("VM cancellation not applied: %+v", a.Result)
	}
}

func TestBoundPublicMarketFillsOnlyAfterObservedCallback(t *testing.T) {
	s, store, req, module := setup(t, `module.exports={
  metadata:{name:"second-observation",displayName:"Second observation",tag:"test",events:["Trade"]},
  create({runtime}){
   let seen=0
   return {onTrade(_,event){
    if(event.symbol!=="X-Y")throw Error("unexpected symbol")
    if(++seen===2)runtime.submitMarketOrder(event.provider,"buy","1",event.symbol)
   }}
  }
 }`)
	store.data["trades"] = []market.Point{trade(1000100, "100"), trade(1001100, "102"), trade(1002100, "105"), trade(1003100, "105")}
	a := exec(t, s, "bound", req)
	if a.Header.Strategy != module.Name || a.Header.Hash != module.Hash || a.Header.Fills != 1 || a.Result.Orders[0].Sent != 1001103 || a.Result.Fills[0].Price != "105" || a.Result.Balance.Position != "1" {
		t.Fatal(a)
	}
}

type referenceSource struct {
	archive.Source
	cancel context.CancelFunc
}

func (s *referenceSource) FundingSchedule(context.Context, market.Instrument) (market.FundingSchedule, error) {
	return market.FundingSchedule{Previous: 240000, Next: 360000}, nil
}
func (s *referenceSource) History(_ context.Context, _ market.Instrument, w market.Window, emit func(market.Batch) error) error {
	if s.cancel != nil {
		s.cancel()
	}
	var points []market.Point
	if w.Feed == market.Marks {
		for stamp := w.From; stamp < w.To; stamp += market.Minute {
			points = append(points, trade(stamp, "100"))
		}
	} else if w.Feed == market.Funding {
		points = []market.Point{trade(240000, "0.01"), trade(180000, "0.02")}
	}
	return emit(market.Batch{Series: w.Series, Points: points, Covered: []market.Span{w.Span}})
}
func (s *localStore) Append(_ context.Context, b market.Batch) (int64, error) {
	s.data[b.Feed] = append(s.data[b.Feed], b.Points...)
	return int64(len(b.Points)), nil
}

func TestPaperCrossesFundingPeriodsButNeverMatchesAfterADroppedSocket(t *testing.T) {
	service, store, req, module := setup(t, probe)
	i := store.i
	i.Category, i.Model, i.Face, i.Multiplier, i.Rule, i.ContractType, i.Settle = "perpetual", "future", "1", "1", "normal", "linear", "Y"
	newBook, err := simulation.Prepare(i, req.Parameters)
	if err != nil {
		t.Fatal(err)
	}
	now := int64(120001)
	src := new(referenceSource)
	r := &run{meta: simulation.Report{Instrument: i, Request: req, Header: simulation.Header{Mode: "paper", State: "running", Feed: "trades"}}, engine: newBook(), inputs: sha256.New(), now: func() time.Time { return time.UnixMilli(now) }, data: archive.New(store, src)}
	r.vm, err = js.NewSandbox(t.Context(), module, req.Config, i, r.engine, now, 1, log.New(&r.logger, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	defer r.vm.Close()
	r.refs.due = 180000
	service.active["paper"] = r
	f := forward{run: r}
	live, stop := context.WithCancel(t.Context())
	defer stop()
	for _, at := range []int64{120001, 120101, 240001} {
		now = at
		if err := f.Observe(live, trade(now, "100")); err != nil {
			t.Fatal(err)
		}
	}
	if r.engine.Balance().Funding != "-3" || r.refs.due != 360000 || len(store.data["mark1m"]) != 3 || len(r.meta.References) != 2 {
		t.Fatal("skipped sparse marks or realized funding", r.engine.Balance(), r.meta.References)
	}
	_, err = service.PaperAction(t.Context(), "paper", "", simulation.Intent{Side: "SELL", Type: "MARKET", Quantity: "1"})
	if err != nil {
		t.Fatal(err)
	}
	// Disconnect during the blocking reference lookup. Last quote remains
	// usable by age, so only the connection fence can prevent this fill.
	now = 300001
	r.meta.Request.Parameters.MaxAge = 120000
	src.cancel = stop
	if err := f.Observe(live, trade(now, "120")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := service.PaperAction(t.Context(), "paper", "", simulation.Intent{Side: "SELL", Type: "MARKET", Quantity: "1"}); err == nil {
		t.Fatal("submitted after stop")
	}
	if _, fills := r.engine.Counts(); fills != 1 {
		t.Fatal("fill after stop", fills)
	}
}

func TestAcknowledgementCanCancelBeforeTheNextPriceAndTailReportsArrive(t *testing.T) {
	s, store, req, _ := setup(t, `module.exports={metadata:{name:"cancel-ack",tag:"v1",displayName:"Cancel after ack",events:["Trade","ExecReport"]},
 create({runtime,helpers}){
 let n=0
 return {
 onTrade(){n++;runtime.placeOrder({side:"buy",quantity:"1",price:"90",type:"limit",expireAt:1005000})},
 onOrderAcknowledged(_,e,p){
  helpers.log("ack",Date.now(),runtime.getLastPrice(),p.clientOrderId)
  if(n===1)runtime.cancelOrder(p.clientOrderId)
 },
 onOrderExpired(){helpers.log("expired",Date.now())},
 onOrderCancelled(){helpers.log("cancelled",Date.now())}
 }
 }}`)
	store.data["trades"] = []market.Point{trade(1000001, "100"), trade(1001001, "89")}
	store.data["trades"][1].Side = "sell"
	a := exec(t, s, "ack", req)
	if a.Header.Fills != 0 || a.Result.Orders[0].Completed != 1000027 || a.Result.Orders[1].State != "EXPIRED" || !slices.Equal(a.Logs, []string{
		"ack 1000017 100 sim-00000001", "cancelled 1000030", "ack 1001017 89 sim-00000002", "expired 1005003",
	}) {
		t.Fatal(a.Logs, a.Result)
	}
}

func TestUntradedPaperTailProcessesMarksWithoutLiquidity(t *testing.T) {
	for _, end := range []bool{false, true} {
		_, store, req, _ := setup(t, probe)
		i := store.i
		i.Category, i.Model, i.Face, i.Multiplier, i.Rule, i.ContractType, i.Settle = "perpetual", "future", "1", "1", "normal", "linear", "Y"
		newBook, err := simulation.Prepare(i, req.Parameters)
		if err != nil {
			t.Fatal(err)
		}
		now := int64(250002)
		r := &run{meta: simulation.Report{Instrument: i, Request: req, Header: simulation.Header{Mode: "paper", State: "running", Feed: "trades", Last: 120100, Observations: 2}}, engine: newBook(), inputs: sha256.New(), now: func() time.Time { return time.UnixMilli(now) }, data: archive.New(store, new(referenceSource))}
		r.refs.lastMark, r.refs.due = trade(60000, "100"), 180000
		if err := r.engine.Step(market.Trades, trade(120001, "100"), "100"); err != nil {
			t.Fatal(err)
		}
		if _, err := r.engine.Submit(120002, simulation.Intent{Side: "BUY", Quantity: "1", Type: "MARKET"}); err != nil {
			t.Fatal(err)
		}
		if err := r.engine.Step(market.Trades, trade(120100, "100"), "100"); err != nil {
			t.Fatal(err)
		}
		f := forward{run: r}
		if end {
			err = f.finalizeQuiet(t.Context(), now)
		} else {
			err = f.Pulse(t.Context())
		}
		if err != nil || r.engine.Balance().Funding != "-3" || r.engine.Balance().Position != "1" || len(r.meta.References) != 2 {
			t.Fatal("unobserved tail", err, r.engine.Balance())
		}
		if !end && r.engine.Active() {
			t.Fatal("stale book still active")
		}
	}
}

func TestLateTradeCannotSubmitPastExpiryOrInterruptSettlement(t *testing.T) {
	s, store, req, _ := setup(t, `module.exports={metadata:{name:"late",tag:"v1",displayName:"Late",events:["Trade"]},
 create({runtime}){return {onTrade(){if(runtime.isTradingActive())runtime.submitMarketOrder("","buy","1")}}}}`)
	i := &store.i
	i.Category, i.Model, i.Face, i.Multiplier, i.Rule, i.ContractType, i.Settle = "future", "future", "1", "1", "normal", "linear", "Y"
	i.Expires = 240000
	i.Feeds = append(i.Feeds, market.Delivery)
	req.Window = interval(i.Key, "trades", 120000, 240000)
	req.Parameters.DataLatency = 20
	store.data["trades"] = []market.Point{trade(120001, "100"), trade(239990, "101")}
	store.data["mark1m"] = []market.Point{trade(60000, "100"), trade(120000, "110")}
	store.data["delivery"] = []market.Point{trade(240000, "120")}
	a := exec(t, s, "end", req)
	if a.Header.Fills != 1 || a.Header.Orders != 1 || a.Result.Halted != "settled" || a.Result.Balance.Position != "0" || a.Header.PNL != "19" {
		t.Fatal(a)
	}
}

func TestRegisteredStrategyDurationsUseEventTimeAndPreserveOlderPins(t *testing.T) {
	s, store, req, _ := setup(t, probe)
	// Count arrivals instead of using a price signal. Only the gateway's
	// clock and declared duration control the second submission.
	const clock = `module.exports={
  metadata:{name:"elapsed",displayName:"Elapsed",tag:"current",events:["Trade"],config:[{name:"cooldown",type:"duration",required:true}]},
  create({runtime,config,helpers}){
   const interval=helpers.durationMs(config.cooldown)
   let index=0,first
   return {onTrade(_,event){
    if(++index===2){first=Date.now();runtime.submitMarketOrder(event.provider,"buy","1",event.symbol)}
    else if(first!==undefined&&Date.now()-first>=interval){
     first=undefined
     runtime.submitMarketOrder(event.provider,"sell","1",event.symbol)
    }
   }}
  }
 }`
	loader, active := loadProbe(t, clock)
	previous, err := loader.Store(t.Context(), []byte(strings.Replace(clock, "current", "prior", 1)), js.Upload{})
	if err != nil {
		t.Fatal(err)
	}
	pause, err := loader.Store(t.Context(), []byte(`module.exports={
  metadata:{name:"clock-pair",displayName:"Paired callbacks",tag:"both",events:["Trade","Ticker"],
   config:[{name:"trade_wait",type:"duration"},{name:"quote_wait",type:"duration"}]},
  create({config,helpers}){return {
   onTrade(){helpers.sleep(helpers.durationMs(config.trade_wait))},
   onTicker(){helpers.sleep(helpers.durationMs(config.quote_wait))}
  }}
 }`), js.Upload{})
	if err != nil {
		t.Fatal(err)
	}
	if err := loader.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.resolve = loader.ResolveReference
	req.Selector = active.Name
	req.Config = map[string]any{"cooldown": "1m30s"}
	store.data["trades"] = []market.Point{trade(1000010, "100"), trade(1000020, "102"), trade(1000040, "105"), trade(1010020, "100"), trade(1090019, "98"), trade(1090020, "95"), trade(1090050, "93")}
	a := exec(t, s, "compound", req)
	if a.Header.Hash != active.Hash || a.Header.Fills != 2 || a.Result.Orders[1].Sent != 1090023 {
		t.Fatal(a.Result.Orders)
	}
	req.Config["cooldown"] = "90s"
	b := exec(t, s, "seconds", req)
	if !reflect.DeepEqual(a.Result, b.Result) {
		t.Fatal("compound duration differs from 90s")
	}
	req.Config["cooldown"] = "n/a"
	if _, err := s.Prepare(t.Context(), "backtest", req, 0); err == nil || !strings.Contains(err.Error(), "cooldown") {
		t.Fatal("silent invalid simulation duration", err)
	}
	req.Selector = previous.Name + ":" + previous.Tag
	req.Config["cooldown"] = "5s"
	old := exec(t, s, "pinned", req)
	if old.Header.Hash != previous.Hash || old.Header.Hash == a.Header.Hash || old.Result.Orders[1].Sent != 1010023 {
		t.Fatal("old pin overwritten", old.Header)
	}
	req.Selector = pause.Name
	req.Config = map[string]any{"trade_wait": "1m30s", "quote_wait": "90s"}
	selected, err := loader.ResolveReference(req.Selector)
	if err != nil {
		t.Fatal(err)
	}
	factory, err := simulation.Prepare(store.i, req.Parameters)
	if err != nil {
		t.Fatal(err)
	}
	vm, err := js.NewSandbox(t.Context(), selected.Module, req.Config, store.i, factory(), 1000000, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	if err := vm.Observe(trade(1001000, "100"), "trades", 1001003); err != nil {
		t.Fatal(err)
	}
	// Both Trade and Ticker callbacks run for this registered bundle.
	if vm.Time() != 1181003 {
		t.Fatal("compound delay was not applied", vm.Time())
	}
}

type controlledSave struct {
	memoryReports
	entered    chan struct{}
	release    chan struct{}
	fail       bool
	unverified bool
}

func (s *controlledSave) Save(ctx context.Context, r simulation.Report) error {
	close(s.entered)
	select {
	case <-s.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	if s.unverified {
		return fmt.Errorf("%w: private database details", simulation.ErrSaveUnverified)
	}
	if s.fail {
		return errors.New("unavailable")
	}
	return s.memoryReports.Save(ctx, r)
}

func TestStartAndSaveCannotPublishAnUncommittedFinalResult(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(strconv.FormatBool(fail), func(t *testing.T) {
			s, store, req, _ := setup(t, probe)
			store.data["trades"] = []market.Point{trade(1000010, "100")}
			repo := &controlledSave{memoryReports: memoryReports{}, entered: make(chan struct{}), release: make(chan struct{}), fail: fail}
			s.repository = repo
			jobs := archive.NewJobs(t.Context())
			t.Cleanup(jobs.Close)
			scenario, err := s.Prepare(t.Context(), "backtest", req, 0)
			if err != nil {
				t.Fatal(err)
			}
			job, err := scenario.Start(jobs, "")
			if err != nil {
				t.Fatal(err)
			}
			first, err := s.Get(t.Context(), job.ID)
			if err != nil || first.Header.ID != job.ID || first.Header.Finished != 0 {
				t.Fatal("missing or premature snapshot", first.Header, err)
			}
			<-repo.entered
			visible, err := s.Get(t.Context(), job.ID)
			if err != nil || visible.Header.Finished != 0 || visible.Header.State != "saving" {
				t.Fatal("premature success", visible.Header, err)
			}
			page, err := s.List(t.Context(), simulation.Search{Limit: 10})
			if err != nil || page.Total != 1 || page.Active != 1 || page.Runs[0].State != "saving" {
				t.Fatal("uncommitted simulation in history", page, err)
			}
			saving := jobs.List()[0]
			listed := s.Tasks(jobs)[0]
			if listed.State != "saving" || listed.FeedState != "" {
				t.Errorf("save still implies trading: %+v", listed)
			}
			if saving.State != "saving" || saving.Finished != 0 {
				t.Errorf("worker does not report saving: %+v", saving)
			}
			if !errors.Is(jobs.Stop(job.ID), archive.ErrSaving) {
				t.Errorf("accepted cancellation of a save that cannot be interrupted")
			}
			close(repo.release)
			jobs.Close()
			final := jobs.List()[0]
			saved := repo.memoryReports[job.ID]
			if fail {
				if final.State != "failed" || saved.Header.ID != "" || !strings.Contains(final.Message, "could not save") {
					t.Fatal(final)
				}
			} else if final.State != "complete" || saved.Header.Finished == 0 || saved.Header.State != "complete" {
				t.Fatal(final, saved.Header)
			}
		})
	}
}

// Hold the worker immediately before registration. A request may have
// lost its 202 response and look up its job while Start is still pending.
func TestLaunchHiddenUntilFirstSimulationSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		jobs := archive.NewJobs(t.Context())
		register := make(chan struct{})
		pending := make(chan struct{})
		launch := "056682cf-78de-4e16-8850-6c7901e91837"
		scenario := Scenario{mode: "backtest", window: market.Window{}, register: func(string) archive.Work {
			close(pending)
			<-register
			return func(context.Context, archive.Progress) (archive.Report, error) { return archive.Report{}, nil }
		}}
		done := make(chan error, 1)
		go func() {
			_, err := scenario.Start(jobs, launch)
			done <- err
		}()
		<-pending
		if early := jobs.List(); len(early) > 0 {
			t.Errorf("launch visible before the run can be read: %s", early[0].ID)
		}
		if _, err := jobs.Start("paper", market.Window{}, launch, archive.Background(func(context.Context, archive.Progress) (archive.Report, error) { return archive.Report{}, nil })); err == nil {
			t.Error("unpublished launch duplicated")
		}
		close(register)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		jobs.Close()
		if got := jobs.List(); len(got) != 1 || got[0].LaunchID != launch {
			t.Fatal(got)
		}
	})
}

func TestEarlierCallbackCancellationSurvivesOlderAcknowledgementSnapshot(t *testing.T) {
	s, store, req, _ := setup(t, `module.exports={metadata:{name:"cancel-known",tag:"v1",displayName:"Cancel pending",events:["Trade","ExecReport"]},
	create({runtime,helpers}){
	let first,second
	return {
	onTrade(){if(!first){
		first=runtime.submitOrder("","buy","1","90")
		second=runtime.submitOrder("","buy","1","90")
	}},
	onOrderAcknowledged(_,e,p){
		if(p.clientOrderId===first)runtime.cancelOrder(second)
		else{
			const order=runtime.getOpenOrders().find(o=>o.id===second)
			helpers.log("due",order.cancelAt)
			if(!order.cancelAt)runtime.cancelOrder(second)
		}
	},
	}
	}}`)
	req.Parameters.Cash = "200"
	store.data[market.Trades] = []market.Point{trade(1000010, "100"), trade(1000100, "100")}
	r := exec(t, s, "cancel-known", req)
	if !slices.Equal(r.Logs, []string{"due 1000036"}) || r.Result.Orders[1].Completed != 1000036 || r.Result.Orders[1].Reason != "requested" {
		t.Fatal("cancellation lost when the second acknowledgement arrived", r.Logs, r.Result.Orders)
	}
}

func TestNoValuationWhenOnlyBarClosesAtExpiry(t *testing.T) {
	s, store, req, _ := setup(t, probe)
	i := &store.i
	i.Category, i.Model, i.Face, i.Multiplier, i.Rule, i.ContractType, i.Settle = "future", "future", "1", "1", "normal", "linear", "Y"
	i.Expires = 240000
	i.Feeds = append(i.Feeds, market.Delivery, market.Marks)
	req.Window = interval(i.Key, "1m", 180000, 240000)
	store.data["1m"] = []market.Point{trade(180000, "100")}
	store.data["mark1m"] = []market.Point{trade(180000, "101")}
	store.data["delivery"] = []market.Point{trade(240000, "105")}
	work, err := s.Prepare(t.Context(), "backtest", req, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = work.register("expiry")(t.Context(), nil)
	report, _ := s.Get(t.Context(), "expiry")
	if err == nil || !strings.Contains(err.Error(), "no observations") || report.Header.State != "failed" || report.Header.Observations != 0 || report.Header.Orders != 0 {
		t.Fatal("unvalued run was reported as complete", report.Header, err)
	}
}

func TestSimultaneousFillsDoNotDiscloseNextOutcomeThroughCancel(t *testing.T) {
	s, store, req, _ := setup(t, `module.exports={metadata:{name:"concurrent",tag:"v1",displayName:"Same print",events:["Trade","ExecReport"]},
 create({runtime,helpers}){
 let a,b
 return {
  onTrade(){if(!a){
   a=runtime.submitOrder("","buy","1","90")
   b=runtime.submitOrder("","buy","1","90")
  }},
  onOrderFilled(_,e,p){
    helpers.log("fill",p.clientOrderId,runtime.getOpenOrders().length,runtime.getAccount().position)
    if(p.clientOrderId===a){runtime.cancelOrder(b);helpers.log("cancel queued")}
  }
 }
 }}`)
	store.data[market.Trades] = []market.Point{trade(1000010, "100"), trade(1000110, "89")}
	store.data[market.Trades][1].Side = "sell"
	r := exec(t, s, "concurrent", req)
	if !slices.Equal(r.Logs, []string{"fill sim-00000001 1 1", "cancel queued", "fill sim-00000002 0 2"}) || r.Result.Balance.Position != "2" || len(r.Result.Fills) != 2 {
		t.Fatal("incorrect same-event visibility", r.Logs, r.Result)
	}
	last := r.Result.Account[len(r.Result.Account)-1]
	if last.Kind != "CANCEL_REJECTED" || last.Reason != "already_closed" || last.OrderID != "sim-00000002" || last.Time != 1000123 || r.Result.Orders[1].State != "FILLED" {
		t.Fatal("late cancel undid a fill or disappeared", last, r.Result.Orders)
	}
}

func TestConnectedSilenceAdvancesPaperTimersWithoutTrading(t *testing.T) {
	for _, end := range []string{"pulse", "stop", "next-print", "late-print", "pulse-stop", "disconnect-stop"} {
		t.Run(end, func(t *testing.T) {
			_, store, req, module := setup(t, `module.exports={metadata:{name:"quiet",tag:"v1",displayName:"Quiet expiry",events:["Trade","ExecReport"]},
    create({runtime,helpers}){
      let once=false
      return {
       onTrade(){if(!once){once=true;runtime.placeOrder({side:"buy",type:"limit",quantity:"1",price:"90",expireAt:1000100})}},
       onOrderAcknowledged(){helpers.log("ack",Date.now())},
       onOrderExpired(){helpers.log("expired",Date.now())}
      }
    }}`)
			now := int64(1000000)
			newBook, err := simulation.Prepare(store.i, req.Parameters)
			if err != nil {
				t.Fatal(err)
			}
			r := &run{meta: simulation.Report{Instrument: store.i, Request: req, Header: simulation.Header{Mode: "paper", State: "running", Feed: market.Trades}}, inputs: sha256.New(), engine: newBook(), now: func() time.Time { return time.UnixMilli(now) }}
			r.vm, err = js.NewSandbox(t.Context(), module, req.Config, store.i, r.engine, now, 1, log.New(&r.logger, "", 0))
			if err != nil {
				t.Fatal(err)
			}
			defer r.vm.Close()
			sink := forward{run: r}
			if err := sink.Observe(t.Context(), trade(now, "100")); err != nil {
				t.Fatal(err)
			}
			now = 1005001
			switch end {
			case "pulse", "pulse-stop":
				err = sink.Pulse(t.Context())
			case "disconnect-stop":
				err = sink.Pulse(t.Context())
				if err == nil {
					now += 100
					err = sink.Gap(market.Span{From: now - 50, To: now - 10})
				}
			case "late-print":
				now = 1005500
				err = sink.Observe(t.Context(), trade(1000400, "80"))
			case "next-print":
				err = sink.Observe(t.Context(), trade(now, "85"))
			case "stop":
				now = 1000120
				err = sink.finalizeQuiet(t.Context(), now)
			}
			if err != nil {
				t.Fatal(err)
			}
			snap := r.snapshotLocked()
			order := snap.Result.Orders[0]
			if order.Accepted != 1000013 || order.State != "EXPIRED" || order.Completed != 1000100 || len(snap.Result.Fills) != 0 || snap.Result.Balance.Frozen != "0" {
				t.Fatal("silence rewrote timer or manufactured liquidity", order, snap.Result.Account)
			}
			if end != "stop" && !slices.Equal(snap.Logs, []string{"ack 1000016", "expired 1000103"}) {
				t.Fatal("missing reports", snap.Logs)
			}
			if end == "pulse-stop" || end == "disconnect-stop" {
				initial := []market.Span{{From: 1000000, To: now + 1}}
				now = 1010000
				during := r.snapshotLocked()
				if err := sink.finalizeQuiet(t.Context(), now); err != nil {
					t.Fatal(err)
				}
				now += 6000
				after := r.snapshotLocked()
				want := []market.Span{{From: 1000000, To: 1010001}}
				if !slices.Equal(during.Gaps, want) || !slices.Equal(after.Gaps, want) || !slices.Equal(snap.Gaps, initial) {
					t.Errorf("truncated or moving tail: initial %v current %v final %v", snap.Gaps, during.Gaps, after.Gaps)
				}
			}
			if end == "pulse" {
				if r.engine.Active() || len(snap.Gaps) != 1 {
					t.Fatal("did not suspend")
				}
				if err := sink.Observe(t.Context(), trade(1004999, "80")); err != nil {
					t.Fatal(err)
				}
				if r.engine.Active() || r.meta.Header.Observations != 1 {
					t.Fatal("late frame before quiet watermark was matched")
				}
				if err := sink.Observe(t.Context(), trade(now, "95")); err != nil || !r.engine.Active() {
					t.Fatal("never resumed", err)
				}
				now += 1000
				resumed := r.snapshotLocked()
				if !slices.Equal(resumed.Gaps, []market.Span{{From: 1000000, To: 1005001}}) || snap.Gaps[0].To != 1005002 {
					t.Fatalf("polling changed the actual recovery boundary: %v %v", snap.Gaps, resumed.Gaps)
				}
			}
		})
	}
}

type lateReference struct {
	archive.Source
	published time.Time
	calls     int
}

func (s *lateReference) History(ctx context.Context, _ market.Instrument, w market.Window, emit func(market.Batch) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.calls++
	if time.Now().Before(s.published) {
		return nil
	}
	return emit(market.Batch{Series: w.Series, Points: []market.Point{trade(w.From, "47510.6230777877697841")}, Covered: []market.Span{w.Span}})
}

func TestPaperWaitsForFinalIndexWithoutSubstitutingPrices(t *testing.T) {
	for _, tc := range []struct {
		name          string
		after, cancel time.Duration
		ok            bool
	}{
		{"published after the first minute", 65 * time.Second, 0, true},
		{"missing beyond the bound", 3 * time.Minute, 0, false},
		{"operator stopped waiting", 65 * time.Second, 6 * time.Second, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				source := &lateReference{published: start.Add(tc.after)}
				store := &localStore{data: map[string][]market.Point{}}
				expires := start.UnixMilli()
				r := &run{meta: simulation.Report{Instrument: market.Instrument{Key: "okx:OPTION:test", Expires: expires}}, data: archive.New(store, source)}
				ctx := t.Context()
				if tc.cancel > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.cancel)
					defer cancel()
				}
				f := forward{run: r}
				points, err := f.references(ctx, market.Delivery, expires, expires+1)
				elapsed := time.Since(start)
				if elapsed > 2*time.Minute || source.calls > 40 {
					t.Fatal("unbounded finalization", elapsed, source.calls)
				}
				if tc.ok {
					if err != nil || len(points) != 1 || points[0].Price != "47510.6230777877697841" || points[0].Time != expires || elapsed < tc.after || len(store.data[market.Delivery]) != 1 {
						t.Fatal("missed delayed publication", elapsed, points, err)
					}
				} else if err == nil || len(points) > 0 || len(store.data[market.Delivery]) != 0 || tc.cancel != 0 && elapsed > tc.cancel {
					t.Fatal("unverified settlement", elapsed, points, err)
				}
			})
		})
	}
}

func TestPaperCannotSkipAnUnreportedFundingBoundary(t *testing.T) {
	const hour = int64(time.Hour / time.Millisecond)
	w := interval("okx:SWAP:BTC-USDT-SWAP", market.Funding, 4*hour, 12*hour+1)
	steps := []market.Point{trade(4*hour, "0.003"), trade(12*hour, "0.004")}
	if referencesAvailable(steps, w) {
		t.Fatal("approved an interval missing the UTC 08:00 settlement")
	}
	steps = []market.Point{steps[0], trade(8*hour, "0"), steps[1]}
	if !referencesAvailable(steps, w) {
		t.Fatal("a confirmed zero rate is not a gap")
	}
	w.From, w.To = 2*hour, 8*hour+1
	steps = []market.Point{trade(2*hour, "0.003"), trade(8*hour, "0.005")}
	if referencesAvailable(steps, w) {
		t.Fatal("02:00 and 08:00 cannot prove an uninterrupted funding interval")
	}
	steps = []market.Point{steps[0], trade(4*hour, "0"), steps[1]}
	if !referencesAvailable(steps, w) {
		t.Fatal("confirmed 2h then 4h rates rejected")
	}
}

type expiryTape struct{ lateReference }

func (*expiryTape) Stream(ctx context.Context, _ market.Instrument, _ string, connected func(), emit func(market.Point) error) error {
	connected()
	for id := int64(1); id <= 2; id++ {
		p := trade(time.Now().UnixMilli(), "0.01")
		p.Sequence = id
		p.Side = "sell"
		if err := emit(p); err != nil {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestPaperExpiryReleasesOrdersBeforeDelayedIndexAndSettlesOnce(t *testing.T) {
	checkPaperExpiry(t, false, false)
}

func TestPaperStoppedDuringSettlementRetainsUnsettledPositionAndReason(t *testing.T) {
	checkPaperExpiry(t, true, false)
}

func TestQuietPaperGapCoversOnlyUntilExpiry(t *testing.T) { checkPaperExpiry(t, false, true) }

func checkPaperExpiry(t *testing.T, stop, quiet bool) {
	t.Helper()
	s, store, req, _ := setup(t, `module.exports={metadata:{name:"expiring",tag:"v1",displayName:"Expiring",events:["Trade"]},create({runtime}) {
		let sent=false
		return {onTrade(){
			if(sent)return
			sent=true
			runtime.placeOrder({side:"BUY",type:"LIMIT",quantity:"1",price:"0.02"})
			runtime.placeOrder({side:"BUY",type:"LIMIT",quantity:"1",price:"0.005"})
		}}
	}}`)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		expiry := start.Add(time.Second).UnixMilli()
		if quiet {
			expiry = start.Add(20 * time.Second).UnixMilli()
		}
		i := &store.i
		i.Segment, i.Key = "OPTION", "okx:OPTION:X-Y"
		i.Category, i.Model, i.Face, i.Multiplier, i.Rule, i.ContractType, i.Settle = "option", "longOption", "1", "0.01", "normal", "inverse", "X"
		i.Option, i.Strike, i.Tick, i.Step, i.Minimum, i.Expires = "C", "47500", "0.0001", "1", "1", expiry
		i.TickBands = []market.TickBand{{Min: "0", Max: "1", Tick: "0.0001"}}
		i.Feeds = append(i.Feeds, market.Delivery)
		req.Window = interval(i.Key, market.Trades, 0, 0)
		tape := &expiryTape{lateReference{published: start.Add(66 * time.Second)}}
		s.archive = archive.New(store, tape)
		scenario, err := s.Prepare(t.Context(), "paper", req, 0)
		if err != nil {
			t.Fatal(err)
		}
		jobs := archive.NewJobs(t.Context())
		defer jobs.Close()
		job, err := scenario.Start(jobs, "")
		if err != nil {
			t.Fatal(err)
		}
		if quiet {
			time.Sleep(21 * time.Second)
			synctest.Wait()
			pending, err := s.Get(t.Context(), job.ID)
			if err != nil || pending.Header.State != "settling" || pending.Result.Balance.Position != "1" {
				t.Fatal("waiting", pending.Header, err)
			}
			want := []market.Span{{From: pending.Header.Last, To: expiry}}
			time.Sleep(60 * time.Second)
			synctest.Wait()
			closed, err := s.Get(t.Context(), job.ID)
			if err != nil || closed.Header.State != "partial" || closed.Result.Halted != "settled" || closed.Header.Fills != 1 || closed.Result.Balance.Position != "0" || !slices.Equal(pending.Gaps, want) || !slices.Equal(closed.Gaps, want) {
				t.Fatalf("gap must stop at expiry: waiting=%v settled=%v want=%v state=%q %v", pending.Gaps, closed.Gaps, want, closed.Header.State, err)
			}
			return
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if pendingJob := jobs.List()[0]; pendingJob.State != "settling" || pendingJob.Finished != 0 {
			t.Fatal("task still implies active trading", pendingJob.State)
		}
		pending, err := s.Get(t.Context(), job.ID)
		if err != nil || pending.Header.State != "settling" || pending.Header.Finished != 0 || pending.Header.Fills != 1 || pending.Header.Orders != 2 || pending.Result.Balance.Frozen != "0" || pending.Result.Balance.Position != "1" {
			t.Fatalf("premature final report or stale holds: %+v %+v %v", pending.Header, pending.Result.Balance, err)
		}
		if o := pending.Result.Orders[1]; o.State != "CANCELLED" || o.Completed != expiry || o.Reason != "contract_expired" {
			t.Fatal(o)
		}
		if _, err := s.PaperAction(t.Context(), job.ID, "", simulation.Intent{Type: "LIMIT", Side: "BUY", Quantity: "1", Price: "0.02"}); err == nil {
			t.Fatal("order admitted during settlement")
		}
		if stop {
			if jobs.Stop(job.ID) != nil {
				t.Fatal("failed to stop settlement")
			}
			synctest.Wait()
			jobs.Close()
			saved, err := s.Get(t.Context(), job.ID)
			receipt := jobs.List()[0]
			if err != nil || saved.Header.State != "stopped" || saved.Message != "Trading ended before the final settlement value was confirmed. This simulation is unsettled." || receipt.State != "stopped" || receipt.Message != saved.Message || receipt.Finished == 0 {
				t.Fatalf("unsettled stop not explained: state=%q report=%q job=%q %v", saved.Header.State, saved.Message, receipt.Message, err)
			}
			if saved.Result.Balance.Position != "1" || saved.Result.Balance.Frozen != "0" || saved.Header.Equity != pending.Header.Equity || saved.Result.Halted == "settled" || len(saved.References) != 0 || len(saved.Result.Account) != len(pending.Result.Account) {
				t.Fatal("cancellation substituted settlement", saved.Result.Balance, saved.Result.Halted, saved.References)
			}
			return
		}
		time.Sleep(70 * time.Second)
		synctest.Wait()
		final, err := s.Get(t.Context(), job.ID)
		if err != nil || final.Header.State != "complete" || final.Header.Finished < start.Add(66*time.Second).UnixMilli() || final.Result.Halted != "settled" || final.Result.Balance.Position != "0" || final.Header.Fills != 1 || len(final.References) != 1 {
			t.Fatal("lost expiry", final.Header, final.Result.Halted, err)
		}
		movement := final.Result.Account[len(final.Result.Account)-1]
		if movement.Kind != "exercise" || movement.Time != expiry || movement.Amount != "0.000002235937375600594822" {
			t.Fatal(movement)
		}
	})
}

type rollingFunding struct {
	referenceSource
	period int64
}

const fundingHour = int64(time.Hour / time.Millisecond)

func (s *rollingFunding) FundingSchedule(context.Context, market.Instrument) (market.FundingSchedule, error) {
	return market.FundingSchedule{Previous: 2 * s.period, Next: 3 * s.period}, nil
}

func (s *rollingFunding) History(ctx context.Context, i market.Instrument, w market.Window, emit func(market.Batch) error) error {
	if w.Feed != market.Funding {
		return s.referenceSource.History(ctx, i, w, emit)
	}
	var rows []market.Point
	for _, p := range []market.Point{trade(s.period, "0.01"), trade(2*s.period, "0.02")} {
		if w.Contains(p.Time) {
			rows = append(rows, p)
		}
	}
	return emit(market.Batch{Series: w.Series, Points: rows, Covered: []market.Span{w.Span}})
}

func TestNextScheduleCannotSkipAnEconomicBoundaryBetweenTrades(t *testing.T) {
	for _, hours := range []int64{1, 2, 4, 8} {
		t.Run(fmt.Sprintf("%dh", hours), func(t *testing.T) { checkRolledFunding(t, hours*fundingHour) })
	}
}

func checkRolledFunding(t *testing.T, period int64) {
	t.Helper()
	_, store, req, module := setup(t, probe)
	i := store.i
	i.Segment, i.Key = "SWAP", "okx:SWAP:X-Y"
	i.Category, i.Model, i.Face, i.Multiplier, i.Rule, i.ContractType, i.Settle = "perpetual", "future", "1", "1", "normal", "linear", "Y"
	book, err := simulation.Prepare(i, req.Parameters)
	if err != nil {
		t.Fatal(err)
	}
	now := period - 1000
	r := &run{meta: simulation.Report{Instrument: i, Request: req, Header: simulation.Header{Mode: "paper", State: "running", Feed: "trades"}}, engine: book(), inputs: sha256.New(), now: func() time.Time { return time.UnixMilli(now) }, data: archive.New(store, &rollingFunding{period: period})}
	r.vm, err = js.NewSandbox(t.Context(), module, req.Config, i, r.engine, now, 1, log.New(&r.logger, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	defer r.vm.Close()
	r.refs.due = period
	f := forward{run: r}
	for _, at := range []int64{period - 1000, period - 800} {
		now = at
		if err := f.Observe(t.Context(), trade(at, "100")); err != nil {
			t.Fatal(err)
		}
	}
	if r.engine.Balance().Position != "1" {
		t.Fatal("missing initial position", r.engine.Balance())
	}
	if err := f.Gap(market.Span{From: now, To: 2*period - 101}); err != nil {
		t.Fatal(err)
	}
	// Wall time and the public schedule have rolled past the second
	// settlement. The new trade belongs just before that boundary.
	now = 2*period + 100
	if err := f.Observe(t.Context(), trade(2*period-100, "100")); err != nil {
		t.Fatal(err)
	}
	if r.engine.Balance().Funding != "-1" || len(r.meta.References) != 1 {
		t.Fatal("read an early funding event", r.engine.Balance())
	}
	now = 2*period + 1000
	if err := f.Observe(t.Context(), trade(now, "100")); err != nil {
		t.Fatal(err)
	}
	if r.engine.Balance().Funding != "-3" || r.refs.due != 3*period || len(store.data[market.Funding]) != 2 {
		t.Fatal("unobserved funding skipped when wall time advanced", r.engine.Balance(), r.refs.due)
	}
}

type lateFunding struct {
	rollingFunding
	roll, publication time.Time
}

func (s *lateFunding) FundingSchedule(ctx context.Context, i market.Instrument) (market.FundingSchedule, error) {
	if time.Now().Before(s.roll) {
		return market.FundingSchedule{Previous: s.period, Next: 2 * s.period}, nil
	}
	return s.rollingFunding.FundingSchedule(ctx, i)
}
func (s *lateFunding) History(ctx context.Context, i market.Instrument, w market.Window, emit func(market.Batch) error) error {
	if w.Feed == market.Funding && time.Now().Before(s.publication) {
		// The first assessment has appeared. An HTTP success is not
		// proof that the most recent (non-8h) boundary was published.
		return emit(market.Batch{Series: w.Series, Points: []market.Point{trade(s.period, "0.01")}, Covered: []market.Span{w.Span}})
	}
	return s.rollingFunding.History(ctx, i, w, emit)
}

func TestPaperWaitsForScheduleRollAndLastReportedFunding(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		roll, publication, cancel time.Duration
		ok                        bool
	}{
		{"reported later", 35 * time.Second, 65 * time.Second, 0, true},
		{"rate missing", time.Second, 3 * time.Minute, 0, false},
		{"schedule missing", 3 * time.Minute, 3 * time.Minute, 0, false},
		{"stop", time.Minute, time.Minute, 5 * time.Second, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				const period = 2 * fundingHour
				source := &lateFunding{rollingFunding: rollingFunding{period: period}, roll: start.Add(tc.roll), publication: start.Add(tc.publication)}
				i := market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SWAP"}, Model: "future", Key: "okx:SWAP:X-Y"}
				store := &localStore{i: i, data: make(map[string][]market.Point)}
				r := &run{meta: simulation.Report{Instrument: i}, data: archive.New(store, source)}
				r.refs.due = period
				f := forward{run: r}
				ctx := t.Context()
				if tc.cancel > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.cancel)
					defer cancel()
				}
				err := f.refreshMark(ctx, 2*period+100)
				spent := time.Since(start)
				if r.meta.Header.State != "pricing" {
					t.Fatal("trading during repricing")
				}
				if tc.ok {
					if err != nil || spent < tc.publication || r.refs.due != 3*period || len(r.refs.rates) != 2 || len(store.data[market.Funding]) != 2 || len(r.meta.References) != 0 {
						t.Fatal("rolled past missing rate or applied ahead of the event", err, spent, r.refs.rates)
					}
				} else if err == nil || r.refs.due != period || len(r.refs.rates) > 0 || len(store.data[market.Funding]) != 0 || spent > 2*time.Minute || tc.cancel > 0 && spent > tc.cancel {
					t.Fatal("unconfirmed settlement advanced the book or failed to stop", spent, err)
				}
			})
		})
	}
}

func TestCallbackSeesSubmittedOrdersButNotTheNextRejection(t *testing.T) {
	s, store, req, _ := setup(t, `module.exports={metadata:{name:"pending",tag:"v1",displayName:"Pending",events:["Trade","ExecReport"]},
	create({runtime,helpers}){
	let first,second
	return {
	onTrade(){if(!first){
		first=runtime.submitOrder("","buy","1","90")
		second=runtime.placeOrder({side:"buy",type:"limit",quantity:"1",price:"90"})
	}},
	onOrderAcknowledged(_,e,p){
		if(p.clientOrderId!==first)return
		helpers.log("before",runtime.openOrderCount("buy"))
		runtime.cancelOrder(second)
		runtime.placeOrder({side:"buy",type:"limit",quantity:"1",price:"40"})
		helpers.log("pending",runtime.openOrderCount("buy"))
	},
	onOrderRejected(_,e,p){helpers.log("rejected",p.clientOrderId,runtime.openOrderCount("buy"))}
	}
	}}`)
	req.Parameters.Cash = "150"
	store.data[market.Trades] = []market.Point{trade(1000010, "100"), trade(1000100, "100")}
	r := exec(t, s, "pending", req)
	if !slices.Equal(r.Logs, []string{"before 2", "pending 3", "rejected sim-00000002 2"}) || r.Result.Orders[1].State != "REJECTED" || len(r.Result.Fills) > 0 {
		t.Fatal("strategy saw an undelivered rejection or lost its own order", r.Logs, r.Result.Orders)
	}
	if !slices.ContainsFunc(r.Result.Account, func(m simulation.Movement) bool {
		return m.Kind == "CANCEL_REJECTED" && m.OrderID == "sim-00000002" && m.Reason == "already_closed"
	}) {
		t.Fatal("missing cancellation outcome")
	}
}

func TestPaperManualAndStrategyOrdersCompeteByAcceptanceTime(t *testing.T) {
	service, store, req, module := setup(t, `module.exports={metadata:{name:"mixed",tag:"v1",displayName:"Mixed",events:["Trade","ExecReport"]},
	create({runtime}){
	let first
	return {
	onTrade(){if(!first)first=runtime.submitOrder("","buy","1","80")},
	onOrderAcknowledged(_,e,p){if(p.clientOrderId===first)runtime.submitOrder("","buy","1","90")}
	}
	}}`)
	now := int64(1000000)
	book, err := simulation.Prepare(store.i, req.Parameters)
	if err != nil {
		t.Fatal(err)
	}
	r := &run{meta: simulation.Report{Instrument: store.i, Request: req, Header: simulation.Header{Mode: "paper", State: "running", Feed: market.Trades}}, inputs: sha256.New(), engine: book(), now: func() time.Time { return time.UnixMilli(now) }}
	r.vm, err = js.NewSandbox(t.Context(), module, req.Config, store.i, r.engine, now, 1, log.New(&r.logger, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	defer r.vm.Close()
	service.active["paper"] = r
	sink := forward{run: r}
	if err := sink.Observe(t.Context(), trade(now, "100")); err != nil {
		t.Fatal(err)
	}
	now += 20
	manual, err := service.PaperAction(t.Context(), "paper", "", simulation.Intent{Side: "BUY", Type: "LIMIT", Quantity: "1", Price: "90"})
	if err != nil {
		t.Fatal(err)
	}
	now += 20
	p := trade(now, "90")
	p.Quantity, p.Side = "1", "sell"
	if err := sink.Observe(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	snapshot := r.engine.Snapshot()
	if len(snapshot.Orders) != 3 || snapshot.Orders[1].ID != manual || snapshot.Orders[1].Accepted != 1000030 || snapshot.Orders[2].Accepted != 1000026 || len(snapshot.Fills) != 1 || snapshot.Fills[0].OrderID != snapshot.Orders[2].ID {
		t.Fatal("later manual order took liquidity ahead of earlier callback", snapshot.Orders, snapshot.Fills)
	}
}

func TestFinalBarAndItsFundingHaveTheSameCausalPrefix(t *testing.T) {
	s, store, req, _ := setup(t, probe)
	i := &store.i
	i.Segment, i.Key = "SWAP", "okx:SWAP:X-Y"
	i.Category, i.Model, i.Face, i.Multiplier, i.Rule, i.ContractType, i.Settle = "perpetual", "future", "1", "1", "normal", "linear", "Y"
	i.Feeds = append(i.Feeds, market.Marks, market.Funding)
	const eight = 8 * 60 * market.Minute
	req.Window = interval(i.Key, market.Bars, eight-3*market.Minute, eight)
	for n := int64(-4); n <= 0; n++ {
		p := trade(eight+n*market.Minute, "100")
		p.Open, p.High, p.Low = "100", "100", "100"
		store.data[market.Bars] = append(store.data[market.Bars], p)
		store.data[market.Marks] = append(store.data[market.Marks], p)
	}
	store.data[market.Funding] = []market.Point{trade(eight, "0.01")}
	a := exec(t, s, "until-eight", req)
	req.Window.To += market.Minute
	b := exec(t, s, "after-eight", req)
	if a.Header.Fills != 1 || a.Result.Balance.Funding != "-1" || a.Header.PNL != "-1" || len(a.Result.Curve) != 4 || len(b.Result.Curve) != 5 || !slices.Equal(a.Result.Curve, b.Result.Curve[:4]) {
		t.Fatal("extending the range rewrote the last close", a.Header, a.Result.Curve, b.Result.Curve)
	}
	store.data[market.Trades] = []market.Point{trade(eight-100, "100"), trade(eight-50, "100"), trade(eight, "100")}
	req.Window = interval(i.Key, market.Trades, eight-100, eight)
	trades := exec(t, s, "trades-until-eight", req)
	if trades.Header.Observations != 2 || trades.Header.Fills != 1 || trades.Header.PNL != "0" || len(trades.References) != 0 {
		t.Fatal("the trade endpoint is exclusive", trades.Header, trades.References)
	}
}

func TestManualInstructionsDoNotRevealTheFutureToBackloggedReports(t *testing.T) {
	for _, test := range []struct {
		name          string
		manualAt      int64
		wantKnown     int
		earlierCancel bool
	}{
		{"seen pending before same-batch rejection", 3, 2, false},
		{"later submission stays invisible to earlier ack", 20, 1, false},
		{"earlier callback cancellation wins", 20, 1, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, store, req, module := setup(t, `module.exports={metadata:{name:"interleaved",tag:"v1",displayName:"Late events",events:["Trade","ExecReport"]},
			create({runtime,helpers,config}){
				let first,other
				return {
					onTrade(){
						if(!first) {first=runtime.submitOrder("","buy","1","90");return}
						const pending=runtime.getOpenOrders().find(o=>o.id!==first)
						if(pending)other=pending.id
					},
					onOrderAcknowledged(_,e,p){
						if(p.clientOrderId!==first)return
						const known=runtime.getOpenOrders()
						helpers.log("known",known.length,known.find(o=>o.id===first).cancelAt)
						if(config.recall)runtime.cancelOrder(first)
						else if(other)runtime.cancelOrder(other)
					},
				}
			}}`)
			req.Config["recall"] = test.earlierCancel
			req.Parameters.Cash = "150"
			const start = int64(1000000)
			now := start
			book, err := simulation.Prepare(store.i, req.Parameters)
			if err != nil {
				t.Fatal(err)
			}
			r := &run{meta: simulation.Report{Instrument: store.i, Request: req, Header: simulation.Header{Mode: "paper", State: "running", Feed: market.Trades}}, inputs: sha256.New(), engine: book(), now: func() time.Time { return time.UnixMilli(now) }}
			r.vm, err = js.NewSandbox(t.Context(), module, req.Config, store.i, r.engine, now, 1, log.New(&r.logger, "", 0))
			if err != nil {
				t.Fatal(err)
			}
			defer r.vm.Close()
			service.active["paper"] = r
			sink := forward{run: r}
			emit := func(ms int64, price string) {
				t.Helper()
				now = start + ms
				p := trade(now, price)
				p.Quantity, p.Side = "1", "sell"
				if err := sink.Observe(t.Context(), p); err != nil {
					t.Fatal(err)
				}
			}
			emit(0, "100")
			now = start + test.manualAt
			id := ""
			if test.earlierCancel {
				id = r.engine.OpenOrders()[0].ID
			}
			if _, err := service.PaperAction(t.Context(), "paper", id, simulation.Intent{Side: "BUY", Quantity: "1", Type: "LIMIT", Price: "90"}); err != nil {
				t.Fatal(err)
			}
			if test.manualAt == 3 {
				emit(5, "100")
			}
			emit(28, "90")
			emit(40, "100")
			report := r.snapshotLocked()
			if len(report.Logs) != 1 || report.Logs[0] != fmt.Sprintf("known %d 0", test.wantKnown) {
				t.Fatal("wrong visible orders or cancellation", report.Logs, report.Result.Orders)
			}
			if test.earlierCancel {
				if report.Header.Fills != 0 || report.Result.Orders[0].Completed != start+26 || report.Result.Orders[0].State != "CANCELLED" {
					t.Fatal("future operator action won", report.Result.Orders)
				}
				if !slices.ContainsFunc(report.Result.Account, func(m simulation.Movement) bool {
					return m.Kind == "CANCEL_REJECTED" && m.Time == start+30 && m.OrderID == id
				}) {
					t.Fatal("manual request vanished", report.Result.Account)
				}
			} else if test.manualAt == 3 {
				if report.Result.Orders[1].State != "REJECTED" || report.Result.Orders[1].CancelAt != start+26 {
					t.Fatal("pending order was not cancelable in earlier callback", report.Result.Orders)
				}
			}
		})
	}
}

func TestSimulationJobDoesNotCallUnknownPersistenceFailureOrSuccess(t *testing.T) {
	s, store, req, _ := setup(t, probe)
	store.data[market.Trades] = []market.Point{trade(1000010, "100")}
	repo := &controlledSave{memoryReports: memoryReports{}, entered: make(chan struct{}), release: make(chan struct{}), unverified: true}
	s.repository = repo
	jobs := archive.NewJobs(t.Context())
	scenario, err := s.Prepare(t.Context(), "backtest", req, 0)
	if err != nil {
		t.Fatal(err)
	}
	job, err := scenario.Start(jobs, "")
	if err != nil {
		t.Fatal(err)
	}
	<-repo.entered
	close(repo.release)
	jobs.Close()
	got := jobs.List()[0]
	if got.ID != job.ID || got.State != "save_unverified" || got.Finished == 0 || got.Message != simulation.ErrSaveUnverified.Error() || len(repo.memoryReports) != 0 {
		t.Fatal("invalid job receipt", got)
	}
}

func TestSandboxUsesPinnedQuoteStepWithoutRepairingRawOrders(t *testing.T) {
	service, store, req, mod := setup(t, `module.exports={
      metadata:{name:"price-ruler",tag:"test",displayName:"Price ruler",events:["Trade"]},
      create({runtime,helpers}) {
        let called=false;
        return {onTrade(_,event,row) {
          if(called)return;
          called=true;
          const levels=runtime.quotePrices(row.price, "0.5%", 1);
          const center=runtime.quotePrices("mid","50bps");
          helpers.log(levels.base,levels.buy,levels.sell,center.buy,center.sell);
          runtime.submitOrder(event.provider,"sell","0.1",levels.sell,event.symbol);
          runtime.submitOrder(event.provider,"sell","0.1","100.49999999999999",event.symbol);
        }};
      }
    }`)
	req.Parameters.Base = "1"
	store.data[market.Trades] = []market.Point{trade(1000010, "100"), trade(1000050, "101")}
	work, err := service.Prepare(t.Context(), "backtest", req, 0)
	if err != nil {
		t.Fatal(err)
	}
	store.i.Tick = "7"
	if _, err := work.register("ruler")(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	r, err := service.Get(t.Context(), "ruler")
	if err != nil || r.Header.Hash != mod.Hash || r.Instrument.Tick != "0.1" || !slices.Equal(r.Logs, []string{"100 99.5 100.5 99.5 100.5"}) {
		t.Fatal(r.Logs, r.Header, err)
	}
	orders := r.Result.Orders
	if len(orders) != 2 || orders[0].Price != "100.5" || orders[0].State != "FILLED" || orders[1].Price != "100.49999999999999" || orders[1].Reason != "invalid_tick" {
		t.Fatal(orders)
	}
}
