package simulation

import (
	"slices"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/market"
)

func parameters() Parameters {
	return Parameters{Cash: "1000", Base: "0", MakerBPS: "0", TakerBPS: "0", HalfSpreadBPS: "0", SlippageBPS: "0", Participation: "100", MaxAge: 5000, Leverage: 1, MaintenanceBPS: "40", SettlementBPS: "0"}
}
func spot() market.Instrument {
	return market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, NativeID: "X-Y", Key: "okx:SPOT:X-Y", Category: "spot", Base: "X", Quote: "Y", Tick: "0.1", Step: "0.01", Minimum: "0.01", Feeds: []string{market.Bars, market.Trades}, Model: "spot"}
}
func testBook(t *testing.T, i market.Instrument, p Parameters) *Engine {
	t.Helper()
	newBook, err := Prepare(i, p)
	if err != nil {
		t.Fatal(err)
	}
	return newBook()
}
func tick(t *testing.T, e *Engine, at int64, px, size string) {
	t.Helper()
	err := e.Step(market.Trades, market.Point{Time: at, Sequence: at, Price: px, Quantity: size}, px)
	if err != nil {
		t.Fatal(err)
	}
}
func send(t *testing.T, e *Engine, order Intent) string {
	t.Helper()
	receipt, err := e.Submit(e.at, order)
	if err != nil {
		t.Fatal(err)
	}
	return receipt.ID
}

func TestLatencyMakerPartialCancelAndFeeAccounting(t *testing.T) {
	params := parameters()
	params.MakerBPS = "100"
	params.TakerBPS = "200"
	params.Participation = "50"
	params.OrderLatency = 15
	e := testBook(t, spot(), params)
	tick(t, e, 1000, "100", "20")
	id := send(t, e, Intent{Side: "buy", Quantity: "4", Type: "limit", Price: "99"})
	tick(t, e, 1010, "100", "8")
	if o := e.OpenOrders()[0]; o.State != "PENDING" || o.Due != 1015 || len(e.fills) != 0 {
		t.Fatal(o)
	}
	// The first eligible print trades at the limit. Half of its volume
	// is available to the book, and the 1% fee is charged in the base asset.
	tick(t, e, 1020, "99", "4")
	if a := e.Balance(); a.Position != "1.98" || a.Cash != "802" || a.Frozen != "198" || a.Free != "604" || a.Fees != "1.98" || a.Realized != "-1.98" {
		t.Fatalf("partial: %+v", a)
	}
	if f := e.fills[0]; f.Fee != "0.02" || f.FeeAsset != "X" || f.Liquidity != "maker" {
		t.Fatal(f)
	}
	if err := e.Cancel(1020, id); err != nil {
		t.Fatal(err)
	}
	if err := e.Cancel(1020, id); err == nil {
		t.Fatal("duplicate cancel accepted")
	}
	tick(t, e, 1034, "100", "10")
	if e.Balance().Frozen != "198" {
		t.Fatal("early release")
	}
	tick(t, e, 1035, "100", "10")
	if e.Balance().Frozen != "0" || e.Balance().Cash != "802" || e.orders[0].State != "CANCELLED" || e.orders[0].Filled != "2" {
		t.Fatalf("cancel: %+v", e.Snapshot())
	}
	send(t, e, Intent{Side: "sell", Type: "market", Quantity: "1.98"})
	tick(t, e, 1060, "110", "4")
	// Sell proceeds = 1.98 x 110 x .98 = 213.444.
	if a := e.Balance(); a.Position != "0" || a.Realized != "15.444" || a.Equity != "1015.444" || a.Fees != "6.336" || a.HeldUnits != "0" {
		t.Fatalf("closed: %+v", a)
	}
	if f := e.fills[1]; f.Fee != "4.356" || f.FeeAsset != "Y" {
		t.Fatal(f)
	}
}

func TestOrderRulesSpreadAndSharedLiquidity(t *testing.T) {
	i := spot()
	i.MinNotional = "5"
	p := parameters()
	p.HalfSpreadBPS = "10"
	p.SlippageBPS = "10"
	e := testBook(t, i, p)
	tick(t, e, 100, "100", "2")
	if bid, ask := e.BidAsk(); bid != "99.9" || ask != "100.1" {
		t.Fatal(bid, ask)
	}
	for _, intent := range []Intent{
		{Side: "BUY", Quantity: "0.011", Type: "MARKET"},
		{Side: "BUY", Quantity: "1", Price: "100.01", Type: "LIMIT"},
		{Side: "BUY", Quantity: "1", Price: "101", Type: "POST_ONLY"},
		{Side: "SELL", Quantity: "2", Price: "101", Type: "LIMIT"},
		{Side: "BUY", Quantity: "30", Type: "MARKET"},
		{Side: "BUY", Quantity: "0.01", Price: "90", Type: "LIMIT"},
		{Side: "BUY", Quantity: "1", Type: "STOP"},
		{Side: "BUY", Quantity: "1", Type: "MARKET", TIF: "FOK"},
		{Side: "BUY", Quantity: "3", Type: "LIMIT", TIF: "FOK", Price: "101"},
		{Side: "BUY", Quantity: "1", Type: "MARKET"},
		{Side: "BUY", Quantity: "2", Type: "LIMIT", Price: "101", TIF: "IOC"},
	} {
		send(t, e, intent)
	}
	tick(t, e, 103, "100", "2")
	reasons := []string{}
	for _, o := range e.orders {
		reasons = append(reasons, o.Reason)
	}
	if !slices.Equal(reasons, []string{"invalid_lot", "invalid_tick", "post_only_would_cross", "insufficient_units", "insufficient_cash", "invalid_notional", "unsupported_order_type", "invalid_market_order", "fill_or_kill", "", "immediate_or_cancel"}) {
		t.Fatal(reasons)
	}
	if len(e.fills) != 2 || e.fills[0].Price != "100.2" || e.fills[1].Quantity != "1" || e.Balance().Position != "2" || e.Balance().Free != "799.6" {
		t.Fatalf("shared volume: %+v", e.Snapshot())
	}
	if e.Balance().Frozen != "0" || len(e.OpenOrders()) != 0 {
		t.Fatal("leaked hold")
	}
	send(t, e, Intent{Side: "SELL", Type: "POST_ONLY", Quantity: "1", Price: "120", ExpireAt: 110})
	tick(t, e, 105, "110", "0")
	if e.Balance().HeldUnits != "1" {
		t.Fatal("units not held")
	}
	tick(t, e, 111, "125", "5")
	if e.Balance().HeldUnits != "0" || e.orders[len(e.orders)-1].State != "EXPIRED" || e.Balance().Position != "2" {
		t.Fatal("filled expired order")
	}
}

func future(inverse bool) market.Instrument {
	i := spot()
	i.Category, i.Segment, i.Key, i.NativeID, i.Model, i.Rule = "perpetual", "SWAP", "okx:SWAP:X-Y-SWAP", "X-Y-SWAP", "future", "normal"
	i.Settle, i.Face, i.Multiplier, i.ContractType = "Y", "0.1", "1", "linear"
	if inverse {
		i.Settle, i.ContractType, i.Face = "X", "inverse", "100"
	}
	return i
}

func TestDatedBookCannotStartWithoutAUsableSettlementTime(t *testing.T) {
	i := future(true)
	i.Category, i.ListedAt = "future", 100
	for _, expiry := range []int64{0, -1, 100, 253402300800000} {
		i.Expires = expiry
		if _, err := Prepare(i, parameters()); err == nil {
			t.Errorf("started a dated book with expiry %d", expiry)
		}
	}
	i.Expires = 101
	testBook(t, i, parameters())

	i.Category, i.Model, i.Option, i.Strike = "option", "longOption", "C", "100"
	i.TickBands = []market.TickBand{{Min: "0", Max: "1", Tick: "0.001"}}
	i.ContinuousAt = 200
	for _, expiry := range []int64{0, 150, 200} {
		i.Expires = expiry
		if _, err := Prepare(i, parameters()); err == nil {
			t.Errorf("started an option with expiry %d before continuous trading", expiry)
		}
	}
	i.Expires = 201
	testBook(t, i, parameters())
}

func TestLinearMarginFundingAndRealizedPNL(t *testing.T) {
	p := parameters()
	p.Leverage = 5
	p.TakerBPS = "10"
	e := testBook(t, future(false), p)
	tick(t, e, 1000, "100", "9")
	send(t, e, Intent{Side: "BUY", Type: "MARKET", Quantity: "2"})
	tick(t, e, 1100, "100", "8")
	if a := e.Balance(); a.Margin != "4" || a.Maintenance != "0.08" || a.Cash != "999.98" || a.Free != "995.98" || a.Fees != "0.02" {
		t.Fatal(a)
	}
	if err := e.ApplyFunding(1200, "0.01", "110"); err != nil {
		t.Fatal(err)
	}
	if a := e.Balance(); a.Funding != "-0.22" || a.Unrealized != "2" || a.Equity != "1001.76" {
		t.Fatal(a)
	}
	if err := e.ApplyFunding(1200, "0.01", "110"); err == nil {
		t.Fatal("funding paid twice")
	}
	send(t, e, Intent{Side: "SELL", Type: "MARKET", Quantity: "2"})
	tick(t, e, 1300, "120", "4")
	if a := e.Balance(); a.Equity != "1003.736" || a.Margin != "0" || a.Position != "0" || a.Realized != "3.736" {
		t.Fatal(a)
	}
}

func TestInverseCostBasisSettlementAndHalt(t *testing.T) {
	p := parameters()
	p.Cash = "1"
	p.Leverage = 5
	i := future(true)
	e := testBook(t, i, p)
	tick(t, e, 10, "1000", "2")
	send(t, e, Intent{Side: "BUY", Quantity: "1", Type: "MARKET"})
	tick(t, e, 20, "1000", "2")
	send(t, e, Intent{Side: "BUY", Quantity: "2", Type: "MARKET"})
	tick(t, e, 30, "2000", "2")
	// 3 / (1/1000 + 2/2000) = 1500; 300*(1/1500-1/2000)=.05.
	if a := e.Balance(); a.Entry != "1500" || a.Margin != "0.03" || a.Unrealized != "0.05" || a.Equity != "1.05" {
		t.Fatal(a)
	}
	if err := e.ApplyFunding(40, "-0.01", "2000"); err != nil || e.Balance().Funding != "0.0015" {
		t.Fatal(e.Balance(), err)
	}
	tick(t, e, 50, "200", "1")
	if e.Active() || e.Snapshot().Halted != "maintenance_breach" {
		t.Fatal("unsafe continued trading")
	}
	if _, err := e.Submit(50, Intent{}); err == nil {
		t.Fatal("accepted after halt")
	}

	i.Category, i.Expires = "future", 40
	e = testBook(t, i, p)
	tick(t, e, 10, "1000", "1")
	send(t, e, Intent{Side: "SELL", Quantity: "1", Type: "MARKET"})
	tick(t, e, 20, "1000", "1")
	send(t, e, Intent{Side: "BUY", Quantity: "1", Price: "100", Type: "LIMIT"})
	tick(t, e, 30, "1000", "1")
	if err := e.Settle(39, "800"); err == nil {
		t.Fatal("early settlement")
	}
	if err := e.Settle(40, "800"); err != nil {
		t.Fatal(err)
	}
	if a := e.Balance(); a.Equity != "1.025" || a.Realized != "0.025" || a.Position != "0" || a.Frozen != "0" || a.Margin != "0" || e.orders[1].State != "CANCELLED" {
		t.Fatal(a)
	}
}

func TestOptionPremiumTickBandsAndExercise(t *testing.T) {
	expiry := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC).UnixMilli()
	for _, tc := range []struct{ kind, index, equity string }{
		{"C", "125", "1.001795"}, {"P", "80", "1.002295"}, {"C", "80", "0.999797"},
	} {
		i := future(true)
		i.Category, i.Model, i.Strike, i.Option, i.Face, i.Multiplier, i.Expires = "option", "longOption", "100", tc.kind, "1", "0.01", expiry
		i.Tick = "0.0001"
		i.Minimum = "1"
		i.Step = "1"
		i.TickBands = []market.TickBand{{Min: "0", Max: "0.005", Tick: "0.0001"}, {Min: "0.005", Max: "100", Tick: "0.0005"}}
		p := parameters()
		p.Cash = "1"
		p.TakerBPS = "3"
		e := testBook(t, i, p)
		tick(t, e, 10, "0.02", "2")
		send(t, e, Intent{Side: "BUY", Quantity: "1", Price: "0.0201", Type: "LIMIT"})
		send(t, e, Intent{Side: "BUY", Quantity: "1", Type: "MARKET"})
		send(t, e, Intent{Side: "BUY", Quantity: "1", Price: "0.02", Type: "LIMIT"})
		tick(t, e, 20, "0.02", "2")
		if e.orders[0].Reason != "invalid_tick" || e.orders[1].Reason != "unsupported_order_type" || e.Balance().Cash != "0.999797" || e.Balance().Margin != "0" {
			t.Fatal(e.Snapshot())
		}
		if err := e.Settle(expiry, tc.index); err != nil {
			t.Fatal(err)
		}
		if a := e.Balance(); a.Equity != tc.equity || a.Position != "0" {
			t.Fatalf("expected %s: %+v", tc.equity, a)
		}
	}
}

func TestUnsupportedMarketAndInvalidSettingsAreRejected(t *testing.T) {
	i := spot()
	i.Model = "quotes"
	if _, err := Prepare(i, parameters()); err == nil {
		t.Fatal("quotes-only execution")
	}
	i = spot()
	for _, bad := range []string{"", "0", "-1", "1e9999", "NaN", "100.1"} {
		p := parameters()
		p.Participation = bad
		if _, err := Prepare(i, p); err == nil {
			t.Errorf("accepted participation %s", bad)
		}
	}
	e := testBook(t, i, parameters())
	if _, err := e.Submit(1000, Intent{}); err == nil {
		t.Fatal("no reference accepted")
	}
	tick(t, e, 1000, "100", "2")
	if err := e.Step(market.Trades, market.Point{Time: 1000, Sequence: 1000, Price: "100", Quantity: "2"}, ""); err == nil {
		t.Fatal("duplicate tick")
	}
}

func TestPriceMovesBeforeArrivalChangeLiquidityRole(t *testing.T) {
	p := parameters()
	p.OrderLatency = 15
	p.MakerBPS = "100"
	p.TakerBPS = "200"
	p.Participation = "50"
	e := testBook(t, spot(), p)
	tick(t, e, 1000, "100", "20")
	send(t, e, Intent{Side: "BUY", Quantity: "4", Type: "LIMIT", Price: "99"})
	tick(t, e, 1010, "98", "8")
	if o := e.OpenOrders()[0]; o.State != "PENDING" || o.Due != 1015 || len(e.fills) != 0 {
		t.Fatal("latency ignored", o)
	}
	tick(t, e, 1020, "99", "4")
	if e.fills[0].Liquidity != "taker" || e.Balance().Position != "1.96" || e.Balance().Fees != "3.96" {
		t.Fatalf("marketable at acceptance: %+v", e.Snapshot())
	}
}

func TestTicketTimersCannotBorrowFutureReleasedFunds(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		p := parameters()
		p.Cash = "100"
		p.OrderLatency = 10
		e := testBook(t, spot(), p)
		tick(t, e, 1000, "100", "2")
		first := send(t, e, Intent{Side: "BUY", Quantity: "1", Type: "LIMIT", Price: "90", ExpireAt: 1013})
		if _, err := e.Submit(1001, Intent{Side: "BUY", Quantity: "1", Type: "LIMIT", Price: "80"}); err != nil {
			t.Fatal(err)
		}
		if cancel {
			if err := e.Cancel(1002, first); err != nil {
				t.Fatal(err)
			}
		}
		tick(t, e, 1020, "100", "2")
		if e.orders[1].Reason != "insufficient_cash" || e.Balance().Frozen != "0" || e.entries[1].Time != 1011 || len(e.entries) != 3 {
			t.Fatalf("borrowed a later release: %+v", e.entries)
		}
		if cancel && e.orders[0].Reason != "requested" || !cancel && e.orders[0].State != "EXPIRED" {
			t.Fatal(e.orders[0])
		}
	}
}

func TestMarginUsesMarkedLossAndPermitsRiskReduction(t *testing.T) {
	p := parameters()
	p.Cash = "10"
	p.Leverage = 2
	e := testBook(t, future(false), p)
	tick(t, e, 100, "100", "10")
	send(t, e, Intent{Side: "BUY", Quantity: "1", Type: "MARKET"})
	tick(t, e, 110, "100", "10")
	tick(t, e, 120, "50", "10")
	if a := e.Balance(); a.Equity != "5" || a.Free != "2.5" {
		t.Fatal(a)
	}
	send(t, e, Intent{Side: "BUY", Quantity: "2", Type: "MARKET"})
	tick(t, e, 130, "50", "10")
	if e.orders[1].Reason != "insufficient_cash" || e.Balance().Position != "1" {
		t.Fatal("unfunded position increase")
	}
	p.Leverage = 1
	e = testBook(t, future(false), p)
	tick(t, e, 10, "100", "2")
	send(t, e, Intent{Side: "BUY", Quantity: "1", Type: "MARKET"})
	tick(t, e, 20, "100", "2")
	tick(t, e, 30, "110", "2")
	send(t, e, Intent{Side: "SELL", Quantity: "1", Type: "MARKET"})
	tick(t, e, 40, "110", "2")
	if e.Balance().Position != "0" || e.Balance().Cash != "11" {
		t.Fatal("blocked a closing order")
	}
}

func TestReversalPartialLocksOnlyRemainingOpeningQuantity(t *testing.T) {
	p := parameters()
	p.Leverage = 2
	e := testBook(t, future(false), p)
	tick(t, e, 10, "100", "2")
	send(t, e, Intent{Side: "BUY", Quantity: "1", Type: "MARKET"})
	tick(t, e, 20, "100", "2")
	send(t, e, Intent{Side: "SELL", Quantity: "2", Type: "LIMIT", Price: "100"})
	tick(t, e, 30, "100", "1")
	if a := e.Balance(); a.Position != "0" || a.HeldUnits != "0" || a.Frozen != "5" || a.Free != "995" {
		t.Fatal(a)
	}
	tick(t, e, 40, "100", "1")
	if a := e.Balance(); a.Position != "-1" || a.Frozen != "0" || a.Margin != "5" {
		t.Fatal(a)
	}
}

func TestImmediateOrderNeverWaitsForAPriceMove(t *testing.T) {
	e := testBook(t, spot(), parameters())
	tick(t, e, 10, "100", "2")
	for _, tif := range []string{"IOC", "FOK"} {
		send(t, e, Intent{Side: "BUY", Type: "LIMIT", Quantity: "1", Price: "90", TIF: tif})
	}
	tick(t, e, 20, "80", "2")
	if len(e.fills) != 0 || len(e.open) > 0 || e.orders[0].Completed != 10 || e.orders[1].Completed != 10 {
		t.Fatal(e.Snapshot())
	}
}

func TestCancelReleasesAndReassignsClosingCapacity(t *testing.T) {
	p := parameters()
	p.Leverage, p.Cash = 2, "11"
	e := testBook(t, future(false), p)
	tick(t, e, 10, "100", "2")
	send(t, e, Intent{Side: "BUY", Quantity: "1", Type: "MARKET"})
	tick(t, e, 20, "100", "2")
	first := send(t, e, Intent{Side: "SELL", Quantity: "1", Type: "LIMIT", Price: "110"})
	send(t, e, Intent{Side: "SELL", Quantity: "1", Type: "LIMIT", Price: "120"})
	tick(t, e, 30, "100", "2")
	if e.Balance().Frozen != "6" {
		t.Fatal(e.Balance())
	}
	if err := e.Cancel(30, first); err != nil {
		t.Fatal(err)
	}
	tick(t, e, 40, "100", "2")
	if a := e.Balance(); a.HeldUnits != "1" || a.Frozen != "0" || a.Free != "6" {
		t.Fatal(a)
	}
}

func TestLimitsUseComparableAmountsAndCausalPriceBands(t *testing.T) {
	i := spot()
	i.Quote = "USDT"
	i.Tick = "0.001"
	i.MarketCapUSDT = "1000000"
	p := parameters()
	p.Cash = "10000"
	e := testBook(t, i, p)
	tick(t, e, 10, "0.001", "3000000")
	send(t, e, Intent{Side: "BUY", Quantity: "2000000", Type: "MARKET"})
	tick(t, e, 20, "0.001", "3000000")
	if e.Balance().Position != "2000000" || e.Balance().Cash != "8000" {
		t.Fatal(e.Snapshot())
	}
	i = future(true)
	i.Quote = "USD"
	i.MaxLimitUSD = "150"
	e = testBook(t, i, p)
	tick(t, e, 10, "1000", "2")
	send(t, e, Intent{Side: "BUY", Type: "LIMIT", Quantity: "2", Price: "1000"})
	tick(t, e, 20, "1000", "2")
	if e.orders[0].Reason != "invalid_notional" {
		t.Fatal("inverse USD cap treated as coins")
	}

	i = spot()
	i.Scope.Venue = "binance"
	i.Key = i.Identity(i.NativeID)
	i.NotionalMinutes, i.BandMinutes = 1, 1
	i.MinMarketNotional, i.MaxNotional = "95", "150"
	i.AskLower, i.BidUpper = "0.8", "1.2"
	i.MaxOrders = 2
	e = testBook(t, i, p)
	tick(t, e, 100, "80", "3")
	tick(t, e, 200, "120", "1")
	send(t, e, Intent{Side: "BUY", Quantity: "1", Type: "MARKET"})
	send(t, e, Intent{Side: "BUY", Quantity: "1", Type: "LIMIT", Price: "110"})
	send(t, e, Intent{Side: "BUY", Quantity: "2", Type: "MARKET"})
	tick(t, e, 300, "100", "2")
	if e.orders[0].Reason != "invalid_notional" || e.orders[1].Reason != "price_band" || e.orders[2].State != "FILLED" {
		t.Fatal(e.Snapshot())
	}
	for range 3 {
		send(t, e, Intent{Side: "BUY", Quantity: "1", Type: "LIMIT", Price: "89"})
	}
	tick(t, e, 400, "100", "2")
	if e.orders[5].Reason != "too_many_orders" {
		t.Fatal(e.orders[5])
	}
}

func TestExpiryCannotAcknowledgeADeferredInstruction(t *testing.T) {
	i := future(false)
	i.Category, i.Expires = "future", 40
	p := parameters()
	p.OrderLatency = 10
	e := testBook(t, i, p)
	tick(t, e, 30, "100", "2")
	buy := Intent{Side: "BUY", Quantity: "1", Type: "MARKET"}
	if _, err := e.Submit(50, buy); err == nil {
		t.Fatal("accepted after expiry")
	}
	send(t, e, buy)
	if err := e.Settle(40, "100"); err != nil {
		t.Fatal(err)
	}
	if e.orders[0].Accepted != 0 || e.orders[0].Completed != 40 || e.orders[0].Reason != "contract_expired" {
		t.Fatal(e.orders[0])
	}
}

func TestMarginBreachStopsWithinOneTrade(t *testing.T) {
	p := parameters()
	p.Cash, p.Leverage = "0.305", 100
	e := testBook(t, future(false), p)
	tick(t, e, 10, "100", "4")
	send(t, e, Intent{Side: "BUY", Quantity: "3", Type: "MARKET"})
	tick(t, e, 20, "100", "4")
	for range 2 {
		send(t, e, Intent{Side: "SELL", Quantity: "1", Type: "MARKET"})
	}
	if err := e.Step(market.Trades, market.Point{Time: 30, Sequence: 30, Quantity: "2", Price: "97.7"}, "100"); err != nil {
		t.Fatal(err)
	}
	if len(e.fills) != 2 || e.Halted() != "maintenance_breach" || e.Balance().Equity != "0.075" || e.Balance().Position != "2" || e.orders[2].State != "CANCELLED" {
		t.Fatal(e.Balance(), e.orders)
	}
}

func TestRestingOrdersUsePriceThenArrival(t *testing.T) {
	for _, side := range []string{"BUY", "SELL"} {
		p := parameters()
		p.Base = "3"
		e := testBook(t, spot(), p)
		tick(t, e, 10, "100", "4")
		first, better := "90", "95"
		if side == "SELL" {
			first, better = "110", "105"
		}
		for _, px := range []string{first, better, better} {
			send(t, e, Intent{Side: side, Quantity: "1", Type: "LIMIT", Price: px})
		}
		tick(t, e, 20, first, "1")
		if len(e.fills) != 1 || e.orders[1].State != "FILLED" || e.fills[0].Price != better {
			t.Fatal(e.fills)
		}
	}
}

func TestPartialIOCReleasesExactlyItsOwnRemainder(t *testing.T) {
	t.Run("spot", func(t *testing.T) {
		p := parameters()
		p.Cash = "105"
		e := testBook(t, spot(), p)
		tick(t, e, 10, "100", "2")
		id := send(t, e, Intent{Side: "BUY", Type: "MARKET", Quantity: "1"})
		tick(t, e, 20, "110", "0.5")
		// OKX's 5% headroom is a check at acceptance. The unfilled
		// half cancels now, so only 55 of the 105 is actually spent.
		if a := e.Balance(); a.Position != "0.5" || a.Cash != "50" || a.Free != "50" || a.Frozen != "0" {
			t.Fatal("canceled an affordable IOC fill", a, e.Snapshot().Orders)
		}
		if len(e.fills) != 1 || e.fills[0].OrderID != id || e.orders[0].Reason != "immediate_or_cancel" || e.orders[0].Filled != "0.5" {
			t.Fatal(e.Snapshot())
		}
	})
	t.Run("cannot borrow a different bid", func(t *testing.T) {
		p := parameters()
		p.Cash = "195"
		e := testBook(t, spot(), p)
		tick(t, e, 10, "100", "3")
		other := send(t, e, Intent{Side: "BUY", Type: "LIMIT", Quantity: "1", Price: "90"})
		send(t, e, Intent{Side: "BUY", Type: "MARKET", Quantity: "1"})
		tick(t, e, 20, "220", "0.5")
		if a := e.Balance(); len(e.fills) != 0 || a.Frozen != "90" || a.Cash != "195" || len(e.open) != 1 || e.open[0].ID != other || e.orders[1].Reason != "insufficient_funds_at_fill" {
			t.Fatal("overspent reserved cash", a, e.Snapshot().Orders)
		}
	})
	t.Run("isolated margin", func(t *testing.T) {
		p := parameters()
		p.Cash, p.Leverage = "10", 2
		e := testBook(t, future(false), p)
		tick(t, e, 10, "100", "3")
		send(t, e, Intent{Side: "BUY", Type: "MARKET", Quantity: "1"})
		other := send(t, e, Intent{Side: "BUY", Type: "LIMIT", Quantity: "1", Price: "90"})
		tick(t, e, 20, "130", "0.5")
		if a := e.Balance(); a.Margin != "3.25" || a.Free != "2.25" || a.Frozen != "4.5" || len(e.open) != 1 || e.open[0].ID != other {
			t.Fatal("IOC remainder displaced a funded order", a, e.Snapshot().Orders)
		}
		if err := e.Cancel(21, other); err != nil {
			t.Fatal(err)
		}
		e.Advance(21)
		if a := e.Balance(); a.Frozen != "0" || a.Free != "6.75" {
			t.Fatal("failed to release exactly once", a)
		}
	})
}

func TestTrialMarginFollowsThePositionAfterMatching(t *testing.T) {
	p := parameters()
	p.Cash, p.Leverage = "10", 2
	e := testBook(t, future(false), p)
	tick(t, e, 10, "100", "3")
	ask := send(t, e, Intent{Side: "SELL", Type: "LIMIT", Quantity: "1", Price: "110"})
	bid := send(t, e, Intent{Side: "BUY", Type: "LIMIT", Quantity: "1", Price: "90"})
	e.Advance(10)
	if a := e.Balance(); a.Frozen != "10" {
		t.Fatal(a)
	}
	tick(t, e, 20, "80", "1")
	// The outstanding ask now closes the long, so it no longer
	// needs the 5.5 opening hold. 10 - (90-80)*0.1 - 4 = 5.
	if a := e.Balance(); a.Position != "1" || a.HeldUnits != "1" || a.Margin != "4" || a.Frozen != "0" || a.Free != "5" || a.Equity != "9" || len(e.fills) != 1 || e.fills[0].OrderID != bid || len(e.open) != 1 || e.open[0].ID != ask {
		t.Fatal("old collateral test misclassified a closing ask", a, e.Snapshot().Orders)
	}
	tick(t, e, 30, "120", "1")
	if a := e.Balance(); a.Position != "0" || a.Free != "12" || a.HeldUnits != "0" || a.Realized != "2" {
		t.Fatal("close", a)
	}
	e = testBook(t, future(false), p)
	tick(t, e, 100, "100", "2")
	resting := send(t, e, Intent{Side: "BUY", Type: "LIMIT", Quantity: "1", Price: "90"})
	send(t, e, Intent{Side: "BUY", Type: "MARKET", Quantity: "1"})
	tick(t, e, 110, "140", "1")
	if a := e.Balance(); len(e.fills) != 0 || a.Frozen != "4.5" || len(e.open) != 1 || e.open[0].ID != resting {
		t.Fatal("borrowed collateral from a same-side order", a)
	}
}

func TestInverseOrderUsesBaseVolumeForItsAverageAndNotice(t *testing.T) {
	p := parameters()
	p.Cash, p.Leverage = "1", 5
	e := testBook(t, future(true), p)
	tick(t, e, 10, "1000", "2")
	send(t, e, Intent{Side: "BUY", Type: "LIMIT", Quantity: "3", Price: "2000"})
	tick(t, e, 20, "1000", "1")
	tick(t, e, 30, "2000", "2")
	events := e.Drain()
	// Inverse: 300 USD / (100/1000 + 200/2000) BTC.
	if a := e.Balance(); a.Entry != "1500" || a.Unrealized != "0.05" || e.orders[0].Average != "1500" || len(events) != 3 || events[2].Order.Average != "1500" || events[1].Order.Average != "1000" {
		t.Fatal("order and execution averages differ from matched base volume", a, e.Snapshot().Orders)
	}
}

func TestSimulationQuoteMidpointUsesValidStepsOnBothSides(t *testing.T) {
	i := spot()
	i.TickBands = []market.TickBand{{Min: "0", Max: "1.1", Tick: "0.1"}, {Min: "1.1", Max: "10", Tick: "0.25"}}
	p := parameters()
	p.HalfSpreadBPS = "900"
	e := testBook(t, i, p)
	if _, err := e.QuotePrices("mid"); err == nil {
		t.Fatal("quoted before active")
	}
	tick(t, e, 10, "1", "2")
	quotes, err := e.QuotePrices("mid")
	if err != nil || quotes.Base != "1.075" || quotes.Buy != "1" || quotes.Sell != "1.25" {
		t.Fatal(quotes, err)
	}
}

func TestOptionOutcomeUsesPositionAndIntrinsicBeforeDivision(t *testing.T) {
	expiry := time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC).UnixMilli()
	for _, tc := range []struct {
		label, side, price, kind string
		buy                      bool
	}{
		{"flat call", "C", "49000", "expired_flat", false},
		{"flat put", "P", "49000", "expired_flat", false},
		{"positive before rounding", "C", "47500.00000000000000000001", "exercise", true},
		{"put before rounding", "P", "47499.99999999999999999999", "exercise", true},
		{"no positive payoff", "C", "47499.99999999999999999999", "expired_otm", true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			i := future(true)
			i.Category, i.Model, i.Strike, i.Option, i.Face, i.Multiplier, i.Expires = "option", "longOption", "47500", tc.side, "1", "0.01", expiry
			i.Tick, i.Step, i.Minimum = "0.0001", "1", "1"
			i.TickBands = []market.TickBand{{Min: "0", Max: "1", Tick: "0.0001"}}
			p := parameters()
			p.Cash = "1"
			e := testBook(t, i, p)
			tick(t, e, 10, "0.01", "2")
			if tc.buy {
				send(t, e, Intent{Side: "BUY", Quantity: "1", Price: "0.01", Type: "LIMIT"})
				tick(t, e, 20, "0.01", "2")
				if e.Balance().Position != "1" {
					t.Fatal(e.Balance())
				}
			}
			before := e.Balance()
			if err := e.Settle(expiry, tc.price); err != nil {
				t.Fatal(err)
			}
			result := e.Snapshot()
			last := result.Account[len(result.Account)-1]
			if last.Kind != tc.kind || last.Amount != "0" || last.Balance.Position != "0" || last.Balance.Cash != before.Cash || last.Balance.Fees != before.Fees {
				t.Fatalf("kind %q, want %q; amount %s, balance %+v", last.Kind, tc.kind, last.Amount, last.Balance)
			}
		})
	}
}

func TestLinearMarginUsesAccumulatedCostNotRoundedAverage(t *testing.T) {
	for _, tc := range []struct {
		cash  string
		exact bool
	}{
		{"30.2", true},
		{"30.199999999999999999999999999999999999", false},
	} {
		t.Run(tc.cash, func(t *testing.T) {
			p := parameters()
			p.Cash = tc.cash
			e := testBook(t, future(false), p)
			tick(t, e, 10, "100", "2")
			send(t, e, Intent{Side: "BUY", Quantity: "1", Type: "MARKET"})
			tick(t, e, 20, "100", "2")
			send(t, e, Intent{Side: "BUY", Quantity: "2", Type: "MARKET"})
			tick(t, e, 30, "101", "2")
			o, b := e.orders[1], e.Balance()
			if !tc.exact {
				if len(e.fills) != 1 || o.Reason != "insufficient_funds_at_fill" || b.Position != "1" || b.Frozen != "0" {
					t.Fatalf("spent more than the wallet: %s %s %+v", o.State, o.Reason, b)
				}
				return
			}
			// 0.1 × (100 + 2 × 101) = 30.2 in opening costs, with 0.1
			// unrealized at the second print. Equity exactly covers 30.3.
			if len(e.fills) != 2 || o.State != "FILLED" || b.Position != "3" || b.Equity != "30.3" || b.Margin != "30.3" || b.Free != "0" || b.Entry != "100.666666666666666666666667" || b.Unrealized != "0.1" || b.Realized != "0" {
				t.Fatalf("fully funded linear order: %s %s %+v", o.State, o.Reason, b)
			}
			send(t, e, Intent{Side: "SELL", Quantity: "1", Type: "MARKET"})
			tick(t, e, 40, "101", "2")
			next := e.Balance()
			if next.Entry != b.Entry || next.Position != "2" || next.Realized != "0.033333333333333333333333" || next.Unrealized != "0.066666666666666666666667" || next.PNL != "0.1" {
				t.Fatalf("partial close changed the average or lost value: %+v", next)
			}
			send(t, e, Intent{Side: "SELL", Quantity: "2", Type: "MARKET"})
			tick(t, e, 50, "101", "2")
			if flat := e.Balance(); flat.Entry != "0" || flat.Realized != "0.1" || flat.Position != "0" || flat.Cash != "30.3" || flat.Unrealized != "0" {
				t.Fatalf("round trip: %+v", flat)
			}
		})
	}
}

func TestSplitMarginMatchesSingleOrderAtRecurringPrices(t *testing.T) {
	for _, tc := range []struct {
		label              string
		inverse            bool
		leverage           int
		cash, short, price string
	}{
		{"inverse", true, 1, "0.005", "0.004999999999999999999999999999999999", "60000"},
		{"linear", false, 3, "10.1", "10.099999999999999999999999999999999999", "101"},
	} {
		for _, amount := range []string{tc.cash, tc.short} {
			t.Run(tc.label+"/"+amount, func(t *testing.T) {
				for _, side := range []string{"BUY", "SELL"} {
					p := parameters()
					p.Cash, p.Leverage = amount, tc.leverage
					e := testBook(t, future(tc.inverse), p)
					tick(t, e, 10, tc.price, "3")
					for range 3 {
						send(t, e, Intent{Side: side, Type: "LIMIT", Quantity: "1", Price: tc.price})
					}
					e.Advance(10)
					if amount == tc.short {
						if len(e.open) != 2 || e.orders[2].State != "REJECTED" || e.orders[2].Reason != "insufficient_cash" {
							t.Fatalf("underfunded %s admitted: %+v", side, e.Snapshot().Orders)
						}
						continue
					}
					if a := e.Balance(); len(e.open) != 3 || a.Frozen != tc.cash || a.Free != "0" {
						t.Fatalf("split %s holds: %+v %+v", side, a, e.Snapshot().Orders)
					}
					tick(t, e, 20, tc.price, "3")
					if a := e.Balance(); len(e.fills) != 3 || a.Frozen != "0" || a.Margin != tc.cash || a.Free != "0" || a.Entry != tc.price || a.PNL != "0" || a.Unrealized != "0" {
						t.Fatalf("split %s fills: %+v %+v", side, a, e.Snapshot().Orders)
					}
				}
			})
		}
	}
}

func TestExpiryCannotBeDisplacedByALaterCancellation(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		p := parameters()
		p.Cash, p.OrderLatency = "100", 10
		e := testBook(t, spot(), p)
		tick(t, e, 1000, "100", "1")
		id := send(t, e, Intent{Side: "BUY", Type: "LIMIT", Price: "90", Quantity: "1", ExpireAt: 1020})
		e.Advance(1010)
		send(t, e, Intent{Side: "BUY", Type: "LIMIT", Price: "80", Quantity: "1"})
		if cancel {
			if err := e.Cancel(1010, id); err != nil {
				t.Fatal(err)
			}
		}
		e.Advance(1020)
		r := e.Snapshot()
		if r.Orders[0].State != "EXPIRED" || r.Orders[1].State != "ACK" || r.Balance.Frozen != "80" || r.Balance.Free != "20" {
			t.Fatalf("later cancellation changed earlier funding: cancel=%t %+v", cancel, r.Orders)
		}
		if cancel {
			last := r.Account[len(r.Account)-1]
			if last.Kind != "CANCEL_REJECTED" || last.Reason != "already_closed" || last.Time != 1020 || last.OrderID != id {
				t.Fatal(last)
			}
		}
	}
}

func TestInverseBasisSurvivesReductionReversalAndDelivery(t *testing.T) {
	i := future(true)
	i.Category, i.Expires = "future", 80
	p := parameters()
	p.Cash = "2"
	e := testBook(t, i, p)
	tick(t, e, 10, "1000", "3")
	send(t, e, Intent{Side: "SELL", Type: "MARKET", Quantity: "1"})
	tick(t, e, 20, "1000", "3")
	send(t, e, Intent{Side: "SELL", Type: "MARKET", Quantity: "2"})
	tick(t, e, 30, "2000", "3")
	// Entry cost 100/1000 + 200/2000 = 0.2. Close half the
	// short at 1200: 150/1200 - 0.1 = 0.025.
	send(t, e, Intent{Side: "BUY", Type: "MARKET", Quantity: "1.5"})
	tick(t, e, 40, "1200", "3")
	if a := e.Balance(); a.Position != "-1.5" || a.Entry != "1500" || a.Unrealized != "0.025" || a.Realized != "0.025" || a.Cash != "2.025" {
		t.Fatalf("short reduction: %+v", a)
	}
	send(t, e, Intent{Side: "BUY", Type: "MARKET", Quantity: "2.5"})
	tick(t, e, 50, "1000", "3")
	if a := e.Balance(); a.Position != "1" || a.Entry != "1000" || a.Realized != "0.075" || a.Unrealized != "0" || a.Cash != "2.075" {
		t.Fatalf("reversal: %+v", a)
	}
	if err := e.Settle(80, "2000"); err != nil {
		t.Fatal(err)
	}
	if a := e.Balance(); a.Position != "0" || a.Entry != "0" || a.Margin != "0" || a.Unrealized != "0" || a.Realized != "0.125" || a.Equity != "2.125" {
		t.Fatalf("delivery: %+v", a)
	}
}

func TestClosingFeeHoldIsNotABorrowedBalance(t *testing.T) {
	p := parameters()
	p.Cash, p.MakerBPS, p.TakerBPS = "10.1", "100", "100"
	e := testBook(t, future(false), p)
	tick(t, e, 10, "100", "2")
	send(t, e, Intent{Side: "BUY", Type: "MARKET", Quantity: "1"})
	tick(t, e, 20, "100", "2")
	exit := send(t, e, Intent{Side: "SELL", Type: "LIMIT", Quantity: "1", Price: "110"})
	e.Advance(20)
	// Reducing exposure remains possible with no opening capacity.
	// The possible fee is reserved, not debited as a settled charge.
	if a := e.Balance(); a.Cash != "10" || a.Margin != "10" || a.Frozen != "0.11" || a.Free != "-0.11" || a.Fees != "0.1" {
		t.Fatal(a)
	}
	send(t, e, Intent{Side: "BUY", Type: "LIMIT", Quantity: "0.1", Price: "90"})
	e.Advance(21)
	if e.orders[2].Reason != "insufficient_cash" {
		t.Fatal(e.orders[2].Order)
	}
	if err := e.Cancel(22, exit); err != nil {
		t.Fatal(err)
	}
	e.Advance(22)
	if a := e.Balance(); a.Free != "0" || a.Frozen != "0" || a.Cash != "10" || a.Fees != "0.1" {
		t.Fatal(a)
	}
}
