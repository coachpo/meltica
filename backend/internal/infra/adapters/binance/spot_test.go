package binance

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/testutil/httpfixture"
	"github.com/coachpo/meltica/internal/testutil/spotfixture"
)

func prepareFixture(t *testing.T) (*Provider, schema.Signal) {
	t.Helper()
	p := newTestProvider(t)
	p.started.Store(true)
	p.symbols["BTC-USDT"] = symbolMeta{canonical: "BTC-USDT", rest: "BTCUSDT"}
	p.restToCanon["BTCUSDT"] = "BTC-USDT"
	feeds := p.publisher.Streams
	feeds.Connect(true, schema.EventTypeTrade)
	feeds.Select(schema.EventTypeTrade, []string{"BTC-USDT"}, true)
	feeds.Account(true)
	stream, priv := feeds.Stamp(schema.EventTypeTrade, "BTC-USDT")
	return p, schema.Signal{Provider: p.name, Symbol: "BTC-USDT", Feed: schema.EventTypeTrade, Stream: stream, Private: priv, At: time.Now()}
}

func TestBinancePreflightPreventsDownstreamWrites(t *testing.T) {
	const listing = `{"exchangeFilters":[],"symbols":[{"symbol":"BTCUSDT","status":"TRADING","isSpotTradingAllowed":true,"baseAsset":"BTC","quoteAsset":"USDT","orderTypes":["LIMIT","MARKET"],"permissionSets":[["SPOT","OTHER"]],"filters":[
        {"filterType":"PRICE_FILTER","minPrice":"1","maxPrice":"300","tickSize":"0.1"},
        {"filterType":"LOT_SIZE","minQty":"0.01","maxQty":"5","stepSize":"0.01"},
        {"filterType":"MARKET_LOT_SIZE","minQty":"0","maxQty":"2","stepSize":"0"},
        {"filterType":"NOTIONAL","minNotional":"5","applyMinToMarket":true,"maxNotional":"250","applyMaxToMarket":false,"avgPriceMins":5},
        {"filterType":"PERCENT_PRICE_BY_SIDE","bidMultiplierUp":"1.2","bidMultiplierDown":"0.5","askMultiplierUp":"2","askMultiplierDown":"0.8","avgPriceMins":5},
        {"filterType":"MAX_NUM_ORDERS","maxNumOrders":2}
    ]}]}`
	const account = `{"uid":912345678901234567,"canTrade":true,"accountType":"SPOT","permissions":["SPOT"],"balances":[{"asset":"USDT","free":"201","locked":"300"},{"asset":"BTC","free":"1","locked":"1"}]}`
	const rules = `{"exchangeFilters":[],"assetFilters":[{"filterType":"MAX_ASSET","asset":"USDT","limit":"240"}],"symbolFilters":[{"filterType":"MAX_POSITION","maxPosition":"4"}]}`
	for _, tc := range []struct {
		name, qty, px, want string
		sell                bool
	}{
		{"at-limit", "2", "100", "", false}, {"ask-side", "1", "80", "", true}, {"execution-band", "2", "", "valuation", false}, {"market-walk", "2", "", "", false}, {"sell-market", "1", "", "", true},
		{"too-little", "1", "79.9", "PERCENT_PRICE", true}, {"bid-band", "1", "120.1", "PERCENT_PRICE", false},
		{"lot", "0.019", "100", "LOT_SIZE", false}, {"market-lot", "2.01", "", "MARKET_LOT_SIZE", false}, {"tick", "1", "99.99", "PRICE_FILTER", false},
		{"notional", "0.04", "100", "NOTIONAL", false}, {"notional-market", "0.04", "", "NOTIONAL", false},
		{"unsettled-price", "1", "", "valuation", false}, {"market-liquidity", "2", "", "valuation", false},
		{"position", "2", "100", "MAX_POSITION", false}, {"limit-asset", "2", "120", "MAX_ASSET", false},
		{"frozen", "2", "100.6", "insufficient", false}, {"sell-frozen", "1.01", "100", "insufficient", true},
		{"orders", "1", "100", "MAX_NUM_ORDERS", false}, {"exchange", "1", "100", "EXCHANGE_MAX", false},
		{"forbidden", "1", "100", "permission", false}, {"no-key", "1", "100", "permission", false}, {"missing-filters", "1", "100", "rules", false}, {"unknown-rule", "1", "100", "rules", false},
		{"read-limit", "1", "100", "rules", false}, {"mode", "1", "100", "permission", false}, {"suspended", "1", "100", "not available", false},
		{"no-trade-stream", "1", "100", "market reference", false}, {"no-private", "1", "100", "private execution", false}, {"reconnect", "1", "100", "private execution", false},
		{"average", "1", "100", "", false}, {"no-reference", "1", "100", "", false}, {"wrong-window", "1", "100", "valuation", false}, {"last-trade", "1", "100", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, sig := prepareFixture(t)
			ctx := t.Context()
			writes, averages := 0, 0
			if tc.name == "no-private" {
				p.publisher.Streams.Account(false)
			}
			if tc.name == "no-trade-stream" {
				p.publisher.Streams.Connect(false, schema.EventTypeTrade)
			}
			p.client.Transport = httpfixture.Transport(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Host != "api.binance.com" || r.Context().Err() != nil {
					t.Fatal("unexpected target")
				}
				if r.Method == "POST" {
					writes++
					if tc.want != "" || r.URL.Path != "/api/v3/order" || r.FormValue("quantity") != tc.qty || r.FormValue("price") != tc.px || r.FormValue("signature") == "" {
						t.Fatal("unexpected order")
					}
					fmt.Fprintf(w, `{"orderId":8,"symbol":"BTCUSDT","transactTime":1700000000000,"side":%q,"type":%q,"price":%q,"status":"NEW","origQty":%q,"executedQty":"0","clientOrderId":%q}`, r.FormValue("side"), r.FormValue("type"), tc.px, tc.qty, r.FormValue("newClientOrderId"))
					return
				}
				signed := false
				var raw string
				switch r.URL.Path {
				case "/api/v3/account":
					raw, signed = account, true
					if tc.name == "forbidden" {
						raw = strings.Replace(raw, "true", "false", 1)
					}
					if tc.name == "mode" {
						raw = strings.ReplaceAll(raw, "SPOT", "MARGIN")
					}
				case "/sapi/v1/account/apiRestrictions":
					raw, signed = `{"enableSpotAndMarginTrading":true}`, true
					if tc.name == "no-key" {
						raw = "{}"
					}
				case "/api/v3/exchangeInfo":
					raw = listing
					if tc.name == "suspended" {
						raw = strings.Replace(raw, "TRADING", "BREAK", 1)
					}
					if tc.name == "last-trade" {
						raw = strings.ReplaceAll(raw, `"avgPriceMins":5`, `"avgPriceMins":0`)
					}
				case "/api/v3/myFilters":
					signed, raw = true, rules
					if tc.name == "limit-asset" {
						raw = strings.Replace(raw, "240", "239.99", 1)
					}
					if tc.name == "read-limit" {
						w.WriteHeader(429)
					}
					if tc.name == "missing-filters" {
						raw = "{}"
					}
					if tc.name == "unknown-rule" {
						raw = strings.Replace(raw, "MAX_POSITION", "FUTURE_RULE", 1)
					}
					if tc.name == "exchange" {
						raw = strings.Replace(raw, "[]", `[{"filterType":"EXCHANGE_MAX_NUM_ORDERS","maxNumOrders":1}]`, 1)
					}
				case "/api/v3/executionRules":
					raw = `{"symbolRules":[{"symbol":"BTCUSDT","rules":[{"ruleType":"PRICE_RANGE","bidLimitMultUp":"1.01","askLimitMultDown":"0.99"}]}]}`
					if tc.name == "execution-band" {
						raw = strings.Replace(raw, "1.01", "1.0099", 1)
					}
				case "/api/v3/depth":
					raw = `{"lastUpdateId":120,"asks":[["100","1"],["101","2"]],"bids":[["99","2"]]}`
					if tc.name == "market-liquidity" {
						raw = `{"lastUpdateId":120,"asks":[["100","1"]],"bids":[["99","2"]]}`
					}
				case "/api/v3/openOrders":
					signed, raw = true, "[]"
					if tc.name == "position" {
						raw = `[{"side":"BUY","origQty":"1","executedQty":"0.9","symbol":"BTCUSDT"}]`
					}
					if tc.name == "orders" {
						raw = `[{"side":"SELL","symbol":"BTCUSDT"},{"side":"SELL","symbol":"BTCUSDT"}]`
					}
					if tc.name == "exchange" {
						raw = `[{"side":"SELL","symbol":"ETHUSDT"}]`
						if r.URL.Query().Has("symbol") {
							t.Fatal("filtered exchange-wide count")
						}
					}
					if tc.name == "reconnect" {
						p.publisher.Streams.Account(false)
						p.publisher.Streams.Account(true)
					}
				case "/api/v3/referencePrice":
					raw = `{"symbol":"BTCUSDT","referencePrice":"100","timestamp":1700000000000}`
					if tc.name == "average" || tc.name == "last-trade" || tc.name == "wrong-window" {
						raw = `{"symbol":"BTCUSDT","referencePrice":null}`
					}
					if tc.name == "unsettled-price" {
						raw = "{}"
					}
					if tc.name == "no-reference" {
						w.WriteHeader(400)
						raw = `{"code":-2043}`
					}
				case "/api/v3/ticker/price":
					raw = `{"symbol":"BTCUSDT","price":"100"}`
				case "/api/v3/avgPrice":
					averages++
					raw = `{"mins":5,"price":"100","closeTime":1700000000000}`
					if tc.name == "wrong-window" {
						raw = strings.Replace(raw, "5", "1", 1)
					}
				default:
					t.Fatal("unexpected read", r.URL.Path)
				}
				if signed != (r.URL.Query().Has("signature") && r.Header.Get("X-MBX-APIKEY") != "") {
					t.Fatal("credential scope", r.URL.Path)
				}
				fmt.Fprint(w, raw)
			})
			side := schema.TradeSideBuy
			if tc.sell {
				side = schema.TradeSideSell
			}
			err := spotfixture.Submit(t, p, sig, side, tc.qty, tc.px)
			if tc.want == "" {
				if err != nil || writes != 1 {
					t.Fatal("positive path", err, writes)
				}
				if (tc.name == "average" || tc.name == "no-reference") != (averages == 1) {
					t.Fatal("wrong dynamic reference", averages)
				}
				select {
				case evt := <-p.events:
					p.pools.ReturnEventInst(evt)
				case <-ctx.Done():
					t.Fatal("missing response")
				}
			} else if err == nil || writes != 0 || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q without downstream write, got %v, %d", tc.want, err, writes)
			}
		})
	}
}

func TestLookupByExactIDAfterCancellationAndRevokedTrading(t *testing.T) {
	p, _ := prepareFixture(t)
	p.client.Transport = httpfixture.Transport(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/account":
			fmt.Fprint(w, `{"uid":12,"canTrade":false}`)
		case "/api/v3/order":
			if r.URL.Query().Get("orderId") != "32" || r.Method != "GET" {
				t.Fatal("bad query")
			}
			fmt.Fprint(w, `{"symbol":"BTCUSDT","orderId":32,"clientOrderId":"cancellation","origQty":"1","executedQty":"0","side":"SELL","type":"LIMIT","price":"10","status":"CANCELED","updateTime":1700000000000}`)
		default:
			t.Fatal("unexpected request")
		}
	})
	if owner, err := p.AccountOwner(t.Context()); err != nil || owner == "" {
		t.Fatal(err)
	}
	if _, err := p.Identify(t.Context()); err == nil {
		t.Fatal("no trade permission")
	}
	r, err := p.LookupSpot(t.Context(), orderstore.Reservation{Key: orderstore.Key{ClientOrderID: "mine", Symbol: "BTC-USDT"}, ExternalReference: "32"})
	if err != nil || r.ClientOrderID != "mine" || r.State != schema.ExecReportStateCANCELLED || r.Side != schema.TradeSideSell {
		t.Fatal(r, err)
	}
	p.handleUserDataMessage([]byte(`{"e":"executionReport","E":1700000000000,"T":1700000000001,"t":-1,"s":"BTCUSDT","S":"SELL","c":"cancelled","C":"mine","x":"CANCELED","X":"CANCELED","o":"LIMIT","q":"1","Q":"0","p":"10","P":"0","i":32,"I":44,"z":"0","Z":"0"}`))
	select {
	case evt := <-p.events:
		report := evt.Payload.(schema.ExecReportPayload)
		p.pools.ReturnEventInst(evt)
		if report.ClientOrderID != "mine" || report.ExchangeOrderID != "32" || report.Quantity != "1" || report.Timestamp.UnixMilli() != 1700000000001 {
			t.Fatal(report)
		}
	default:
		t.Fatal("missing cancel event")
	}
}
