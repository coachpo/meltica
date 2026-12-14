package marketdata

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/market"
	json "github.com/goccy/go-json"
	"golang.org/x/time/rate"
)

func publicStub(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("X-MBX-APIKEY") != "" || r.Header.Get("OK-ACCESS-KEY") != "" || r.URL.Query().Has("signature") {
			t.Errorf("public client sent a private request")
			w.WriteHeader(400)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	c := New()
	c.okx = srv.URL
	c.now = func() time.Time { return time.UnixMilli(1200000) }
	for k := range c.binance {
		c.binance[k] = srv.URL
	}
	for _, budget := range c.limits {
		budget.limiter = rate.NewLimiter(rate.Inf, 100)
	}
	return c
}

func TestTradePaginationCrossesTimestampTies(t *testing.T) {
	c := publicStub(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var rows []okxTrade
		switch q.Get("type") {
		case "2":
			if q.Get("after") != "1100" {
				t.Error("wrong time cursor")
			}
			for id := 200; id >= 101; id-- {
				rows = append(rows, okxTrade{ID: "X", TradeID: strconv.Itoa(id), Timestamp: "1000", Side: "buy", Size: "1", Price: "100"})
			}
		case "1":
			if q.Get("after") != "101" {
				t.Error("trade ID cursor skipped the remaining bucket")
			}
			rows = []okxTrade{{ID: "X", TradeID: "100", Timestamp: "1000", Side: "buy", Size: "1", Price: "100"}}
		default:
			t.Error("missing cursor")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "0", "data": rows})
	})
	item := market.Instrument{Scope: market.Scope{Venue: "okx"}, Key: "market", NativeID: "X", Feeds: []string{market.Trades}}
	window := market.Window{Series: market.Series{Key: item.Key, Feed: market.Trades}, Span: market.Span{From: 900, To: 1100}}
	var batches []market.Batch
	if err := c.History(t.Context(), item, window, func(b market.Batch) error { batches = append(batches, b); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(batches) != 2 || len(batches[0].Points) != 100 || batches[0].Covered[0].From != 1001 || batches[1].Covered[0].To != 1001 || batches[1].Points[0].Sequence != 100 {
		t.Fatalf("boundary lost: %+v", batches)
	}
}

func TestBinanceAggregateContinuationAndRetention(t *testing.T) {
	c := publicStub(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("fromId") == "" {
			if q.Get("startTime") != "1000" || q.Get("endTime") != "1999" {
				t.Error("wrong inclusive end")
			}
			var trades []aggregate
			for id := int64(1); id <= 1000; id++ {
				trades = append(trades, aggregate{ID: id, Time: 1500, First: id, Last: id, Price: "99.50", Size: "0.1"})
			}
			_ = json.NewEncoder(w).Encode(trades)
		} else {
			if q.Get("fromId") != "1001" || q.Has("startTime") {
				t.Error("wrong aggregate cursor")
			}
			_, _ = w.Write([]byte(`[{"a":1001,"T":1500,"f":1001,"l":1001,"p":"99.50","q":"1","m":true},{"a":1002,"T":2000,"f":1002,"l":1002,"p":"100","q":"2","m":false}]`))
		}
	})
	item := market.Instrument{Scope: market.Scope{Venue: "binance", Segment: "UM"}, Key: "key", NativeID: "BTCUSDT", Feeds: []string{market.Aggregates}}
	win := market.Window{Series: market.Series{Key: item.Key, Feed: market.Aggregates}, Span: market.Span{From: 1000, To: 2000}}
	var total int
	collect := func(batch market.Batch) error { total += len(batch.Points); return nil }
	if err := c.History(t.Context(), item, win, collect); err != nil || total != 1001 {
		t.Fatalf("aggregate history: %d %v", total, err)
	}
	c.now = func() time.Time { return time.UnixMilli(1000).Add(72 * time.Hour) }
	if err := c.History(t.Context(), item, win, collect); err != nil || total != 1001 {
		t.Fatal("attempted out-of-retention request")
	}
}

func TestBarStateMissingIntervalsAndRetry(t *testing.T) {
	var calls atomic.Int32
	c := publicStub(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "0.001")
			w.WriteHeader(429)
			return
		}
		switch r.URL.Path {
		case "/market/history-candles":
			if r.URL.Query().Get("before") != "59999" || r.URL.Query().Get("after") != "300000" {
				t.Error("wrong bounds")
			}
			_, _ = w.Write([]byte(`{"code":"0","data":[["240000","1","1","1","1","0","0","0","0"],["180000","2","2","2","2","0","0","0","1"],["60000","1","2","1","2","10","0","0","1"]]}`))
		case "/market/history-mark-price-candles":
			_, _ = w.Write([]byte(`{"code":"0","data":[["60000","1","2","1","2","1"]]}`))
		case "/klines":
			_, _ = w.Write([]byte(`[[60000,"3","4","2","3","2.50",119999]]`))
		}
	})
	item := market.Instrument{Scope: market.Scope{Venue: "okx"}, Key: "test", Feeds: []string{"1m", "mark1m"}}
	win := market.Window{Series: market.Series{Key: item.Key, Feed: "1m"}, Span: market.Span{From: 60000, To: 300000}}
	var out market.Batch
	collect := func(b market.Batch) error { out = b; return nil }
	if err := c.History(t.Context(), item, win, collect); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || len(out.Points) != 2 || out.Points[0].Quantity != "0" || out.Points[1].Price != "2" || !slices.Equal(out.Covered, []market.Span{{From: 180000, To: 240000}, {From: 60000, To: 120000}}) {
		t.Fatalf("false coverage: %+v", out)
	}
	win.Feed = market.Marks
	if err := c.History(t.Context(), item, win, collect); err != nil || len(out.Points) != 1 || out.Points[0].Quantity != "" {
		t.Fatalf("mark is not a trade: %+v %v", out, err)
	}
	item.Venue, item.Segment, win.Feed = "binance", "SPOT", "1m"
	if err := c.History(t.Context(), item, win, collect); err != nil || out.Points[0].High != "4" || out.Points[0].Quantity != "2.5" {
		t.Fatal("binance candle mismatch")
	}
	win.From++
	if err := c.History(t.Context(), item, win, collect); err == nil {
		t.Fatal("fractional bar accepted")
	}
}

func TestFundingDeliveryAndOptionTrades(t *testing.T) {
	c := publicStub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/public/funding-rate-history":
			_, _ = fmt.Fprint(w, `{"code":"0","data":[{"instId":"X","fundingRate":"0.02","realizedRate":"-0.01","fundingTime":"90000"}]}`)
		case "/public/delivery-exercise-history":
			_, _ = fmt.Fprint(w, `{"code":"0","data":[{"ts":"90000","details":[{"insId":"other","px":"999"},{"insId":"X","px":"45","type":"delivery"}]}]}`)
		case "/trades":
			_, _ = fmt.Fprint(w, `[{"id":2314850435353956400,"tradeId":67,"symbol":"X","price":"310","qty":"0.2","side":1,"time":90000}]`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	i := market.Instrument{Scope: market.Scope{Venue: market.OKX, Segment: "FUTURES"}, Key: "m", NativeID: "X", Expires: 90000, Feeds: []string{"funding", "delivery", "trades"}}
	for _, feed := range []string{"delivery", "funding", "trades"} {
		w := market.Window{Series: market.Series{Key: i.Key, Feed: feed}, Span: market.Span{From: 60000, To: 120000}}
		if feed == "funding" {
			i.Segment = "SWAP"
			i.Expires = 0
		}
		if feed == "trades" {
			i.Venue, i.Segment = "binance", "OPTION"
		}
		var b market.Batch
		if err := c.History(t.Context(), i, w, func(batch market.Batch) error { b = batch; return nil }); err != nil {
			t.Fatal(err)
		}
		if len(b.Points) != 1 || b.Points[0].Price != map[string]string{"delivery": "45", "funding": "-0.01", "trades": "310"}[feed] {
			t.Fatalf("wrong reference selected: %+v", b)
		}
		if feed == "trades" && (b.Covered[0].From != 90001 || b.Points[0].Sequence != 67) {
			t.Fatalf("overstated option history: %+v", b)
		}
	}
}

func TestCatalogSeparatesUnderlyingFromContract(t *testing.T) {
	c := publicStub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/public/instrument-tick-bands":
			_, _ = fmt.Fprint(w, `{"code":"0","data":[{"instFamily":"BTC-USD_UM","tickBand":[{"maxPx":"100","minPx":"0","tickSz":"5"}]}]}`)
		case "/public/instruments":
			_, _ = fmt.Fprint(w, `{"code":"0","data":[{"instType":"OPTION","state":"live","ruleType":"normal","ctType":"linear","ctMult":"0.01","ctVal":"1","ctValCcy":"BTC","instId":"BTC-USD_UM-261225-100000-P","instFamily":"BTC-USD_UM","uly":"BTC-USD","expTime":"1798185600000","settleCcy":"USD","stk":"100000","optType":"P","tickSz":"1","lotSz":"1","minSz":"1"}]}`)
		case "/exchangeInfo":
			_, _ = fmt.Fprint(w, `{"symbols":[{"symbol":"BTCUSD_PERP","contractType":"PERPETUAL","contractStatus":"TRADING","marginAsset":"BTC","quoteAsset":"USD","contractSize":100,"filters":[{"filterType":"LOT_SIZE","minQty":"1","stepSize":"1"},{"filterType":"PRICE_FILTER","tickSize":"0.1"}]}],"optionSymbols":[{"symbol":"X","side":"CALL","unit":1,"underlying":"BTCUSDT","strikePrice":"45000","expiryDate":1700000000000}],"optionContracts":[{"baseAsset":"BTC","quoteAsset":"USDT","underlying":"BTCUSDT","settleAsset":"USDT"}]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	scope := market.Scope{Venue: market.OKX, Segment: "OPTION", Family: "BTC-USD_UM"}
	families, err := c.Families(t.Context(), scope)
	if err != nil || !slices.Equal(families, []string{scope.Family}) {
		t.Fatal(families, err)
	}
	rows, err := c.Discover(t.Context(), scope)
	if err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	i := rows[0]
	if i.Category != "option" || i.Option != "P" || i.Quote != "USD" || i.Settle != "USD" || i.TickBands[0].Tick != "5" || i.Multiplier != "0.01" || i.TradableAt(i.Expires) {
		t.Fatalf("bad option: %+v", i)
	}
	scope = market.Scope{Venue: market.Binance, Segment: "CM"}
	rows, err = c.Discover(t.Context(), scope)
	if err != nil || rows[0].Face != "100" || rows[0].ContractType != "inverse" || rows[0].Model != "quotes" {
		t.Fatalf("unproven contract trading: %+v %v", rows, err)
	}
	scope.Segment = "OPTION"
	rows, err = c.Discover(t.Context(), scope)
	if err != nil || rows[0].Settle != "USDT" || rows[0].Option != "C" {
		t.Fatal(err, rows)
	}
}

func TestDeliveryMarketRequiresASettlementTime(t *testing.T) {
	for _, tc := range []struct {
		segment, expiry, model string
		delivery               bool
	}{
		{"FUTURES", "1798185600000", "future", true},
		{"FUTURES", "", "quotes", false},
		{"FUTURES", "TBD", "quotes", false},
		{"FUTURES", "-1", "quotes", false},
		{"FUTURES", "999999999999999999999", "quotes", false},
		{"FUTURES", "1700000000000", "quotes", false},
		{"SWAP", "", "future", false},
	} {
		t.Run(tc.segment+"-"+tc.expiry, func(t *testing.T) {
			c := publicStub(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `{"code":"0","data":[{"instType":%q,"instId":"X-Y-Z","state":"live","ruleType":"normal","instCategory":"1","ctType":"inverse","ctMult":"1","ctVal":"100","ctValCcy":"Y","instFamily":"X-Y","uly":"X-Y","listTime":"1700000000000","expTime":%q,"settleCcy":"X","tickSz":"0.1","lotSz":"0.1","minSz":"0.1"}]}`, tc.segment, tc.expiry)
			})
			items, err := c.Discover(t.Context(), market.Scope{Venue: market.OKX, Segment: tc.segment})
			if err != nil || len(items) != 1 {
				t.Fatalf("listing lost: %+v %v", items, err)
			}
			i := items[0]
			if i.Model != tc.model || i.Supports(market.Delivery) != tc.delivery ||
				i.Supports(market.Funding) != (tc.segment == "SWAP") || !i.Supports(market.Marks) ||
				!i.Supports(market.Bars) || !i.Supports(market.Trades) {
				t.Fatalf("incorrect capabilities: model %q feeds %v", i.Model, i.Feeds)
			}
			if i.Expires < 0 || (tc.delivery && i.Expires != 1798185600000) || (!tc.delivery && i.Expires > i.ListedAt) {
				t.Fatalf("invalid expiry %d", i.Expires)
			}
		})
	}
}

func TestCoinOptionNeedsAnExpiryAfterListing(t *testing.T) {
	c := publicStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/public/instrument-tick-bands" {
			_, _ = fmt.Fprint(w, `{"code":"0","data":[{"instFamily":"X-USD","tickBand":[{"maxPx":"1","minPx":"0","tickSz":"0.001"}]}]}`)
			return
		}
		rows := make([]map[string]string, 0, 4)
		for n, expiry := range []string{"", "250", "300", "600"} {
			rows = append(rows, map[string]string{
				"instId": "X-USD-" + strconv.Itoa(n), "instType": "OPTION", "instFamily": "X-USD", "uly": "X-USD",
				"state": "live", "ctType": "inverse", "ctMult": "1", "ctVal": "1", "ctValCcy": "X", "settleCcy": "X",
				"stk": "10", "optType": "C", "tickSz": "0.001", "lotSz": "1", "minSz": "1",
				"listTime": "300", "expTime": expiry,
			})
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"code": "0", "data": rows}); err != nil {
			t.Error(err)
		}
	})
	items, err := c.Discover(t.Context(), market.Scope{Venue: market.OKX, Segment: "OPTION", Family: "X-USD"})
	if err != nil || len(items) != 4 {
		t.Fatalf("catalog: %v %v", items, err)
	}
	for n, want := range []string{"quotes", "quotes", "quotes", "longOption"} {
		if items[n].Model != want || items[n].Supports(market.Delivery) != (want == "longOption") {
			t.Fatalf("wrong option capabilities: %+v", items[n])
		}
	}
}

func TestRefusesWrongMarketAndCanceledBudget(t *testing.T) {
	c := publicStub(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"code":"51001","msg":"Instrument does not exist."}`)
	})
	if _, err := c.Discover(t.Context(), market.Scope{Venue: "okx", Segment: "SPOT"}); err == nil || !strings.Contains(err.Error(), "51001") {
		t.Errorf("API error lost: %v", err)
	}
	if _, err := c.Discover(t.Context(), market.Scope{Venue: "http://untrusted"}); err == nil {
		t.Fatal("unexpected venue")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.limits["okx"].block(time.Hour)
	if err := c.limits["okx"].acquire(ctx, 1); err == nil {
		t.Error("ignored cancellation while rate limited")
	}
}

func TestNativeOrderFilterUnits(t *testing.T) {
	c := publicStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/public/instruments" {
			_, _ = fmt.Fprint(w, `{"code":"0","data":[{"instType":"SPOT","instId":"X-USDT","baseCcy":"X","quoteCcy":"USDT","state":"live","ruleType":"normal","tickSz":"0.001","lotSz":"1","minSz":"1","maxLmtSz":"9999999999","maxMktSz":"1000000","maxMktAmt":"900000"}]}`)
		} else {
			_, _ = fmt.Fprint(w, `{"symbols":[{"symbol":"XUSDT","baseAsset":"X","quoteAsset":"USDT","status":"TRADING","filters":[{"filterType":"LOT_SIZE","minQty":"1","maxQty":"1000000000","stepSize":"1"},{"filterType":"PRICE_FILTER","tickSize":"0.1"},{"filterType":"NOTIONAL","minNotional":"5","applyMinToMarket":true,"maxNotional":"9000000","applyMaxToMarket":false,"avgPriceMins":5},{"filterType":"PERCENT_PRICE_BY_SIDE","bidMultiplierUp":"1.2","bidMultiplierDown":"0.5","askMultiplierUp":"2","askMultiplierDown":"0.8","avgPriceMins":5},{"filterType":"MAX_NUM_ORDERS","maxNumOrders":200}]}]}`)
		}
	})
	okx, err := c.Discover(t.Context(), market.Scope{Venue: "okx", Segment: "SPOT"})
	if err != nil || len(okx) != 1 || okx[0].MarketMaximum != "" || okx[0].MarketCapUSDT != "1000000" || okx[0].MaxMarketUSD != "900000" {
		t.Fatal(okx, err)
	}
	bin, err := c.Discover(t.Context(), market.Scope{Venue: "binance", Segment: "SPOT"})
	if err != nil || len(bin) != 1 || bin[0].MinMarketNotional != "5" || bin[0].MaxMarketNotional != "" || bin[0].AskLower != "0.8" || bin[0].MaxOrders != 200 || bin[0].NotionalMinutes != 5 {
		t.Fatal(bin, err)
	}
}

func TestFundingScheduleRequiresObservedBoundariesNotForecast(t *testing.T) {
	i := market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SWAP"}, NativeID: "X"}
	for _, tc := range []struct {
		id, prev, next string
		ok             bool
	}{
		{"X", "1797076800000", "1797091200000", true},
		{"Y", "1797076800000", "1797091200000", false},
		{"X", "", "1797091200000", false},
		{"X", "1797091200000", "1797076800000", false},
	} {
		c := publicStub(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/public/funding-rate" || r.URL.Query().Get("instId") != i.NativeID {
				t.Error(r.URL)
			}
			_, _ = fmt.Fprintf(w, `{"code":"0","data":[{"instId":%q,"prevFundingTime":%q,"fundingTime":%q,"nextFundingTime":"1797094800000","fundingRate":"0.4"}]}`, tc.id, tc.prev, tc.next)
		})
		period, err := c.FundingSchedule(t.Context(), i)
		if tc.ok {
			if err != nil || period.Previous != 1797076800000 || period.Next != 1797091200000 {
				t.Fatal(period, err)
			}
		} else if err == nil {
			t.Fatal("incomplete or mismatched schedule", period)
		}
	}
}

func TestDeliveryPublishesOnlyAConsistentFinalOutcome(t *testing.T) {
	const justAbove = "47500.00000000000000001"
	const justBelow = "47499.99999999999999999"
	for _, tc := range []struct {
		label, segment, side, index, kind, duplicate string
		accepted                                     bool
	}{
		{"call", "OPTION", "C", justAbove, "exercised", "", true},
		{"put", "OPTION", "P", justBelow, "exercised", "", true},
		{"out-of-money", "OPTION", "C", justBelow, "expired_otm", "", true},
		{"flat-payoff", "OPTION", "P", "47500", "expired_otm", "", true},
		{"delivery", "FUTURES", "", "45000", "delivery", "", true},
		{"repeated-identical", "OPTION", "C", justAbove, "exercised", justAbove, true},
		{"inconsistent-call", "OPTION", "C", justAbove, "expired_otm", "", false},
		{"inconsistent-put", "OPTION", "P", justAbove, "exercised", "", false},
		{"wrong-kind", "OPTION", "C", "47600", "delivery", "", false},
		{"missing-kind", "OPTION", "C", "47600", "", "", false},
		{"estimate", "FUTURES", "", "47500", "estimated", "", false},
		{"multiple-values", "OPTION", "C", justAbove, "exercised", "48888", false},
		{"invalid-value", "FUTURES", "", "0", "delivery", "", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			c := publicStub(t, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.URL.Path != "/public/delivery-exercise-history" || q.Get("instType") != tc.segment || q.Get("instFamily") != "BTC-USD" || q.Get("after") != "90001" {
					t.Error("not a final-index query", r.URL)
				}
				_, _ = fmt.Fprintf(w, `{"code":"0","data":[{"ts":"89999","details":[{"insId":"X","px":"999"}]},{"ts":"90000","details":[{"insId":"X","px":%q,"type":%q}] }`, tc.index, tc.kind)
				if tc.duplicate != "" {
					_, _ = fmt.Fprintf(w, `,{"ts":"90000","details":[{"insId":"X","px":%q,"type":%q}]}`, tc.duplicate, tc.kind)
				}
				_, _ = fmt.Fprint(w, "]}")
			})
			i := market.Instrument{Scope: market.Scope{Venue: market.OKX, Segment: tc.segment, Family: "BTC-USD"}, Key: "market", NativeID: "X", Option: tc.side, Strike: "47500", Expires: 90000, Feeds: []string{market.Delivery}}
			window := market.Window{Series: market.Series{Key: i.Key, Feed: market.Delivery}, Span: market.Span{From: 90000, To: 90001}}
			var batches []market.Batch
			err := c.History(t.Context(), i, window, func(b market.Batch) error { batches = append(batches, b); return nil })
			if !tc.accepted {
				if err == nil || len(batches) > 0 {
					t.Errorf("unconfirmed value published: %s %s batches=%d err=%v", tc.index, tc.kind, len(batches), err)
				}
				return
			}
			if err != nil || len(batches) != 1 || len(batches[0].Points) != 1 || !slices.Equal(batches[0].Covered, []market.Span{window.Span}) {
				t.Fatalf("missing final: %+v %v", batches, err)
			}
			p := batches[0].Points[0]
			if p.Time != 90000 || p.Sequence != 90000 || p.Origin != "okx:"+tc.kind || p.Price != tc.index {
				t.Fatalf("wrong outcome: %+v", p)
			}
		})
	}
}
