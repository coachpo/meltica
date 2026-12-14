package okx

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
	json "github.com/goccy/go-json"
)

func cashFixture(t *testing.T) (*Provider, schema.Signal) {
	t.Helper()
	p := newTestOKXProvider(t)
	p.started.Store(true)
	p.opts.Config.APIKey, p.opts.Config.APISecret, p.opts.Config.Passphrase = "test", "test", "test"
	p.metas["BTC-USDT"] = symbolMeta{canonical: "BTC-USDT", instID: "BTC-USDT"}
	p.instIDToSym["BTC-USDT"] = "BTC-USDT"
	feeds := p.publisher.Streams
	feeds.Connect(true, schema.EventTypeTrade)
	feeds.Select(schema.EventTypeTrade, []string{"BTC-USDT"}, true)
	feeds.Account(true)
	stream, priv := feeds.Stamp(schema.EventTypeTrade, "BTC-USDT")
	return p, schema.Signal{Provider: p.name, Symbol: "BTC-USDT", Feed: schema.EventTypeTrade, Stream: stream, Private: priv, At: time.Now()}
}

func TestOKXCashPreflightDoesNotSubmitUnverifiedOrders(t *testing.T) {
	const row = `{"instId":"BTC-USDT","instType":"SPOT","baseCcy":"BTC","quoteCcy":"USDT","tickSz":"0.1","lotSz":"0.01","minSz":"0.02","maxLmtSz":"3","maxMktSz":"201","maxLmtAmt":"225","maxMktAmt":"202","state":"live","tradeQuoteCcyList":["USDT"]}`
	for _, tc := range []struct {
		name, qty, px, want string
		sell                bool
	}{
		{"limit", "2", "110", "", false}, {"market", "2", "", "", false}, {"sell-market", "1", "", "", true}, {"sell", "1", "90", "", true},
		{"tick", "1", "99.91", "tickSz", false}, {"min", "0.01", "100", "minSz", false}, {"step", "0.025", "100", "lotSz", false}, {"max-size", "3.01", "10", "maxLmtSz", false},
		{"market-size", "2.01", "", "maxMktSz", false}, {"usd-market", "2", "", "USD amount", false}, {"usd-limit", "2.4", "100", "USD amount", false},
		{"fx", "1", "100", "valuation", false}, {"sell-band", "1", "89.9", "outside", true}, {"buy-band", "1", "110.1", "outside", false},
		{"availability", "1", "100", "insufficient", false}, {"freeze", "2", "", "insufficient", false}, {"frozen", "1", "100", "insufficient", true}, {"no-cash", "1", "100", "insufficient", false},
		{"portfolio", "1", "100", "permission", false}, {"denied", "1", "100", "permission", false}, {"disabled", "1", "100", "not available", false}, {"not-open", "1", "100", "not open", false},
		{"unsupported-quote", "1", "100", "quote currency", false}, {"stale-session", "1", "100", "private execution", false},
		{"wrong-asset", "1", "100", "balance", true}, {"missing-size", "1", "100", "balance", false}, {"missing-book", "1", "", "valuation", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, sig := cashFixture(t)
			writes := 0
			p.client.Transport = httpfixture.Transport(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Host != "openapi.okx.com" {
					t.Fatal("unexpected venue")
				}
				signed := strings.Contains(r.URL.Path, "/account/") || r.Method == "POST"
				if (r.Header.Get("OK-ACCESS-SIGN") != "") != signed {
					t.Fatal("wrong authentication scope", r.URL.Path)
				}
				var data string
				q := r.URL.Query()
				switch r.URL.Path {
				case "/api/v5/account/config":
					data = `{"uid":"1234","mainUid":"1234","perm":"read_only,trade","acctLv":"1"}`
					if tc.name == "portfolio" {
						data = strings.Replace(data, `"acctLv":"1"`, `"acctLv":"4"`, 1)
					}
					if tc.name == "denied" {
						data = strings.Replace(data, ",trade", "", 1)
					}
				case "/api/v5/account/instruments":
					if q.Get("instType") != "SPOT" || q.Get("instId") != "BTC-USDT" {
						t.Fatal("wrong venue scope")
					}
					data = row
					switch tc.name {
					case "disabled":
						data = strings.Replace(data, "live", "suspended", 1)
					case "unsupported-quote":
						data = strings.Replace(data, `["USDT"]`, `["USDC"]`, 1)
					case "not-open":
						data = strings.Replace(data, `"state"`, `"contTdSwTime":"4102444800000","state"`, 1)
					}
				case "/api/v5/public/price-limit":
					data = `{"instType":"MARGIN","instId":"BTC-USDT","buyLmt":"110","sellLmt":"90","enabled":true,"ts":"1700000000000"}`
				case "/api/v5/market/index-tickers":
					if q.Get("instId") != "USDT-USD" {
						t.Fatal("wrong conversion")
					}
					data = `{"instId":"USDT-USD","idxPx":"0.9994","ts":"1700000000000"}`
					if tc.name == "usd-market" {
						data = strings.Replace(data, "0.9994", "1.01", 1)
					}
					if tc.name == "fx" {
						data = "{}"
					}
				case "/api/v5/market/books":
					data = `{"ts":"1700000000000","bids":[["99","5"]],"asks":[["100","1"],["101","2"]]}`
					if tc.name == "missing-book" {
						data = "{}"
					}
				case "/api/v5/account/balance":
					asset := q.Get("ccy")
					if (asset == "BTC") != tc.sell {
						t.Fatal("wrong denomination", asset)
					}
					if tc.name == "wrong-asset" {
						asset = "XYZ"
					}
					cash := "1000"
					if tc.name == "no-cash" {
						cash = "90"
					}
					available := "1000"
					if tc.name == "availability" {
						available = "3"
					}
					data = fmt.Sprintf(`{"details":[{"ccy":%q,"cashBal":%q,"availBal":%q}]}`, asset, cash, available)
				case "/api/v5/account/max-avail-size":
					if q.Get("instId") != "BTC-USDT" || q.Get("tdMode") != "cash" || q.Get("tradeQuoteCcy") != "USDT" {
						t.Fatal("wrong account mode")
					}
					data = `{"instId":"BTC-USDT","availBuy":"220","availSell":"1"}`
					if tc.name == "market" {
						data = strings.Replace(data, "220", "211.05", 1)
					}
					if tc.name == "freeze" {
						data = strings.Replace(data, "220", "211.049999999999", 1)
					}
					if tc.name == "frozen" {
						data = strings.Replace(data, `"1"`, `"0.99"`, 1)
					}
					if tc.name == "missing-size" {
						data = "{}"
					}
					if tc.name == "stale-session" {
						p.publisher.Streams.Account(false)
					}
				case "/api/v5/trade/order":
					writes++
					var body map[string]any
					if r.Method != "POST" || tc.want != "" || json.NewDecoder(r.Body).Decode(&body) != nil || body["tradeQuoteCcy"] != "USDT" || body["sz"] != tc.qty || body["tdMode"] != "cash" {
						t.Fatal("invalid send")
					}
					if tc.px == "" && (body["banAmend"] != true || body["tgtCcy"] != "base_ccy") {
						t.Fatal("venue may silently resize request")
					}
					data = fmt.Sprintf(`{"clOrdId":%q,"ordId":"10","sCode":"0"}`, body["clOrdId"])
				default:
					t.Fatal("unexpected request", r.URL.Path)
				}
				fmt.Fprintf(w, `{"code":"0","data":[%s]}`, data)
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
			} else if err == nil || writes != 0 || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q without downstream write, got %v, %d", tc.want, err, writes)
			}
		})
	}
}

func TestSpotStatusReadOnlyAndMissingTradeTimestamp(t *testing.T) {
	p, _ := cashFixture(t)
	var wrong bool
	p.client.Transport = httpfixture.Transport(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Fatal("write during reconciliation")
		}
		if r.URL.Path == "/api/v5/account/config" {
			fmt.Fprint(w, `{"code":"0","data":[{"uid":"5","mainUid":"5","acctLv":"2","perm":"read_only"}]}`)
			return
		}
		if r.URL.Query().Get("clOrdId") != "client" || r.URL.Query().Get("instId") != "BTC-USDT" {
			t.Fatal("wrong order")
		}
		raw := `{"code":"0","data":[{"tdMode":"cash","clOrdId":"client","ordId":"123","instId":"BTC-USDT","ordType":"limit","side":"buy","state":"filled","accFillSz":"1","sz":"1","avgPx":"9","px":"10","uTime":"1700000000000"}]}`
		if wrong {
			raw = strings.Replace(raw, "cash", "cross", 1)
		}
		fmt.Fprint(w, raw)
	})
	if owner, err := p.AccountOwner(t.Context()); err != nil || owner == "" {
		t.Fatal("unable to read account", err)
	}
	if _, err := p.Identify(t.Context()); err == nil {
		t.Fatal("read-only credential allowed to trade")
	}
	key := orderstore.Reservation{Key: orderstore.Key{ClientOrderID: "client", Symbol: "BTC-USDT"}}
	r, err := p.LookupSpot(t.Context(), key)
	if err != nil || r.State != schema.ExecReportStateFILLED || r.AvgFillPrice != "9" {
		t.Fatal(err, r)
	}
	wrong = true
	if _, err := p.LookupSpot(t.Context(), key); err == nil {
		t.Fatal("wrong account mode")
	}
	if err := p.handleTrades(wsEnvelope{Arg: wsArgument{InstID: "BTC-USDT"}, Data: []json.RawMessage{json.RawMessage(`{"px":"100","side":"sell","sz":"1","ts":"bad"}`)}}); err != nil {
		t.Fatal(err)
	}
	event := <-p.events
	defer p.pools.ReturnEventInst(event)
	if !event.IngestTS.IsZero() || p.Current(event.Signal()) {
		t.Fatal("malformed time became live")
	}
}

func TestIncompletePrivateEventIsNotActionable(t *testing.T) {
	p, _ := cashFixture(t)
	if err := p.handleAccount(wsEnvelope{Data: []json.RawMessage{json.RawMessage(`{"details":[{"ccy":"USDT","availBal":"1","cashBal":"1"}]}`)}}); err == nil || len(p.events) > 0 {
		t.Fatal("false freshness")
	}
	raw := json.RawMessage(`{"instId":"BTC-USDT","ordId":"1","clOrdId":"mine","tdMode":"cash","state":"canceled","ordType":"limit","sz":"1","px":"10","side":"buy","uTime":"1700000000000"}`)
	if err := p.handleOrders(wsEnvelope{Data: []json.RawMessage{raw}}); err != nil || len(p.events) > 0 {
		t.Fatal("missing cumulative amount closed order")
	}
}
