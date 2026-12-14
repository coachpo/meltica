package binance

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	json "github.com/goccy/go-json"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/testutil/httpfixture"
)

func TestLocalSpotStreamsAndDepthReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	unsubscribed := make(chan string, 3)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/exchangeInfo", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"symbols":[{"symbol":"BTCUSDT","status":"TRADING","baseAsset":"BTC","quoteAsset":"USDT","baseAssetPrecision":6,"quotePrecision":2,"filters":[{"filterType":"PRICE_FILTER","tickSize":"0.01"},{"filterType":"LOT_SIZE","stepSize":"0.0001","minQty":"0.001"}]}]}`)
	})
	mux.HandleFunc("/api/v3/depth", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("symbol") != "BTCUSDT" {
			t.Error("wrong snapshot instrument")
		}
		fmt.Fprint(w, `{"lastUpdateId":10,"bids":[["99.00","1"]],"asks":[["110","2"]]}`)
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var req subscribeRequest
			if err := json.Unmarshal(data, &req); err != nil || len(req.Params) != 1 {
				t.Error("expected a single stream control request")
				return
			}
			if req.Method == "UNSUBSCRIBE" {
				unsubscribed <- req.Params[0]
				continue
			}
			var payload string
			switch req.Params[0] {
			case "btcusdt@trade":
				payload = `{"e":"trade","s":"BTCUSDT","p":"100.01","q":"2","t":17,"T":1700000000101,"m":false}`
			case "btcusdt@ticker":
				payload = `{"e":"24hrTicker","s":"BTCUSDT","b":"99","a":"102","c":"100","v":"2","E":1700000000101}`
			case "btcusdt@depth@100ms":
				payload = `{"e":"depthUpdate","s":"BTCUSDT","U":10,"u":11,"b":[["99","0"],["100.00","2.50"]],"a":[],"E":1700000000101}`
			default:
				t.Errorf("unexpected stream: %v", req.Params)
				return
			}
			if err := conn.Write(ctx, websocket.MessageText, []byte(payload)); err != nil {
				return
			}
		}
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	p := newTestProvider(t)
	p.opts.Config.APIKey, p.opts.Config.APISecret = "", ""
	p.opts.privateMeta.apiBaseURL = server.URL
	p.opts.privateMeta.websocketBaseURL = "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	p.opts.privateMeta.websocketAPIURL = "ws" + strings.TrimPrefix(server.URL, "http") + "/ws-api/v3"
	if err := p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if len(p.Catalog().List()) != 1 || p.Catalog().List()[0].Symbol != "BTC-USDT" {
		t.Fatal("missing instrument")
	}
	for _, kind := range []schema.RouteType{schema.RouteTypeTrade, schema.RouteTypeTicker, schema.RouteTypeOrderbookSnapshot} {
		route := dispatcher.Route{Provider: p.Name(), Type: kind, Filters: []dispatcher.FilterRule{{Field: "instrument", Op: "eq", Value: "BTC-USDT"}}}
		if err := p.SubscribeRoute(route); err != nil {
			t.Fatal(err)
		}
		if err := p.SubscribeRoute(route); err != nil {
			t.Fatal(err)
		}
		expected := 1
		if kind == schema.RouteTypeOrderbookSnapshot {
			expected = 2
		}
		for i := range expected {
			select {
			case <-ctx.Done():
				t.Fatalf("timeout reading %s", kind)
			case err := <-p.Errors():
				t.Fatal(err)
			case event := <-p.Events():
				if event == nil {
					t.Fatal("unexpected stream close")
				}
				want, _ := schema.EventTypeForRoute(kind)
				if event.Type != want || event.Symbol != "BTC-USDT" {
					t.Fatalf("received %v instead of %s", event, kind)
				}
				switch payload := event.Payload.(type) {
				case schema.TradePayload:
					if payload.TradeID != "BTC-USDT-17" || payload.Price != "100.01" {
						t.Errorf("trade: %+v", payload)
					}
				case schema.TickerPayload:
					if payload.AskPrice != "102" {
						t.Errorf("ticker: %+v", payload)
					}
				case schema.BookSnapshotPayload:
					if i == 0 && (!payload.LastUpdate.IsZero() || !event.IngestTS.IsZero() || p.publisher.Streams.Current(event.Signal())) {
						t.Errorf("REST depth seed became a tradable mark at %v", payload.LastUpdate)
					}
					if i == 1 && (payload.LastUpdate.UnixMilli() != 1700000000101 || event.IngestTS != payload.LastUpdate || !p.publisher.Streams.Current(event.Signal())) {
						t.Errorf("buffered update did not become the active venue signal: %+v", event.Signal())
					}
					if payload.FinalUpdateID != uint64(10+i) || (i == 1 && (len(payload.Bids) != 1 || payload.Bids[0].Quantity != "2.50")) {
						t.Errorf("depth: %+v", payload)
					}
				default:
					t.Errorf("unexpected payload: %T", payload)
				}
				p.pools.ReturnEventInst(event)
			}
		}
		if err := p.UnsubscribeRoute(route); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal("unsubscribe missing")
		case <-unsubscribed:
		}
	}
	cancel()
	select {
	case <-time.After(2 * time.Second):
		t.Fatal("provider did not stop")
	case _, ok := <-p.Events():
		if ok {
			t.Fatal("extra event")
		}
	}
}

func TestSignedUserStreamHandlesEnvelopesAndTermination(t *testing.T) {
	p := newTestProvider(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p.ctx = ctx
	p.clock = func() time.Time { return time.UnixMilli(1700000000123) }
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/account", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"updateTime":1700000000100,"balances":[{"asset":"USD","free":"1","locked":"0"}]}`)
	})
	mux.HandleFunc("/ws-api/v3", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		var req struct {
			ID, Method string
			Params     struct {
				APIKey, Signature     string
				Timestamp, RecvWindow int64
			}
		}
		if err := json.Unmarshal(data, &req); err != nil {
			t.Error(err)
			return
		}
		if req.Method != "userDataStream.subscribe.signature" || req.Params.APIKey != p.opts.Config.APIKey ||
			req.Params.Signature != signPayload("apiKey=key&recvWindow=5000&timestamp=1700000000123", p.opts.Config.APISecret) {
			t.Error("expected signed subscription with sorted parameters")
			return
		}
		for _, reply := range []string{
			fmt.Sprintf(`{"id":%q,"status":200,"result":{"subscriptionId":0}}`, req.ID),
			`{"subscriptionId":2,"event":{"e":"balanceUpdate","a":"USD","d":"90"}}`,
			`{"subscriptionId":0,"event":{"e":"balanceUpdate","a":"USD","d":"1","T":1700000000100,"E":1700000000110}}`,
			`{"subscriptionId":0,"event":{"e":"outboundAccountPosition","E":1700000000200,"B":[{"a":"USD","f":"3","l":"1"}]}}`,
			`{"subscriptionId":0,"event":{"e":"eventStreamTerminated"}}`,
		} {
			if err := conn.Write(ctx, websocket.MessageText, []byte(reply)); err != nil {
				t.Error(err)
				return
			}
		}
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	p.client.Transport = httpfixture.Transport(mux.ServeHTTP)
	p.opts.privateMeta.websocketAPIURL = "ws" + strings.TrimPrefix(server.URL, "http") + "/ws-api/v3"
	connected := false
	err := p.consumeUserDataStream(ctx, func() { connected = true })
	if !connected || err == nil || !strings.Contains(err.Error(), "terminated") {
		t.Fatalf("termination should request reconnect: %v", err)
	}
	if len(p.events) != 2 {
		t.Fatalf("wrong number of account events: %d", len(p.events))
	}
	initial := <-p.Events()
	defer p.pools.ReturnEventInst(initial)
	if initial.Payload.(schema.BalanceUpdatePayload).Timestamp.UnixMilli() != 1700000000100 {
		t.Fatal("lost server snapshot time")
	}
	event := <-p.Events()
	defer p.pools.ReturnEventInst(event)
	if event.Private == 0 || p.publisher.Streams.Private() != 0 {
		t.Fatal("private session survived termination or never opened")
	}
	if payload, ok := event.Payload.(schema.BalanceUpdatePayload); !ok || payload.Total != "4" || payload.Currency != "USD" {
		t.Fatalf("balance: %+v", event)
	}
}
