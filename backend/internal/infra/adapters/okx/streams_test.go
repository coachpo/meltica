package okx

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	json "github.com/goccy/go-json"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/testutil/httpfixture"
)

func TestLocalCatalogCanExceedPoolAndStreamMarketData(t *testing.T) {
	p := newTestOKXProvider(t)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v5/public/instruments", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"code":"0","data":[`)
		for i := range 32 {
			if i > 0 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `{"instId":"A%d-USDT","instType":"SPOT","baseCcy":"A%d","quoteCcy":"USDT","state":"live","tickSz":"0.1","lotSz":"1"}`, i, i)
		}
		fmt.Fprint(w, `]}`)
	})
	mux.HandleFunc("/public", func(w http.ResponseWriter, r *http.Request) {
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
			var command wsRequest
			if err := json.Unmarshal(data, &command); err != nil || len(command.Args) != 1 || command.Args[0].InstID != "A1-USDT" {
				t.Error("invalid control message")
				return
			}
			if command.Op == "unsubscribe" {
				continue
			}
			channel := command.Args[0].Channel
			frame := fmt.Sprintf(`{"arg":{"channel":%q,"instId":"A1-USDT"},"data":[{"tradeId":"12","px":"10","sz":"1","side":"buy","last":"10","bidPx":"9","askPx":"11","ts":"1700000000000"}]}`, channel)
			if err := conn.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
				return
			}
		}
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	p.opts.privateMeta.apiBaseURL = server.URL
	p.opts.privateMeta.publicWSURL = "ws" + strings.TrimPrefix(server.URL, "http") + "/public"
	if err := p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if len(p.Catalog().List()) != 32 {
		t.Fatal("catalog was not installed synchronously")
	}
	for range 32 {
		select {
		case <-ctx.Done():
			t.Fatal("initial catalog blocked startup")
		case evt := <-p.Events():
			if evt == nil || evt.Type != schema.EventTypeInstrumentUpdate {
				t.Fatal("missing instrument update")
			}
			p.pools.ReturnEventInst(evt)
		}
	}
	for _, kind := range []schema.RouteType{schema.RouteTypeTrade, schema.RouteTypeTicker} {
		route := dispatcher.Route{Provider: p.Name(), Type: kind, Filters: []dispatcher.FilterRule{{Field: "instrument", Op: "eq", Value: "A1-USDT"}}}
		if err := p.SubscribeRoute(route); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-p.Errors():
			t.Fatal(err)
		case evt := <-p.Events():
			want, _ := schema.EventTypeForRoute(kind)
			if evt == nil || evt.Type != want || evt.Symbol != "A1-USDT" {
				t.Fatalf("missing normalized %s event", kind)
			}
			p.pools.ReturnEventInst(evt)
		case <-ctx.Done():
			t.Fatalf("missing stream %s", kind)
		}
		if err := p.UnsubscribeRoute(route); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	select {
	case <-time.After(2 * time.Second):
		t.Fatal("did not stop")
	case _, ok := <-p.Events():
		if ok {
			t.Fatal("extra event")
		}
	}
}

func TestPrivateSocketAuthenticatesBeforeEverySubscriptionReplay(t *testing.T) {
	p := newTestOKXProvider(t)
	p.opts.Config.APIKey, p.opts.Config.APISecret, p.opts.Config.Passphrase = "test", "test", "test"
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	p.ctx = ctx
	p.instIDToSym["BTC-USDT"] = "BTC-USDT"
	var sessions atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v5/account/balance", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"code":"0","data":[{"details":[]}]}`) })
	mux.HandleFunc("/private", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		session := sessions.Add(1)
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var login wsLoginRequest
		if json.Unmarshal(data, &login) != nil || login.Op != "login" || len(login.Args) != 1 || login.Args[0].Sign == "" {
			t.Error("private connection did not start with login")
			return
		}
		if err := conn.Write(ctx, websocket.MessageText, []byte(`{"event":"login","code":"0"}`)); err != nil {
			return
		}
		_, data, err = conn.Read(ctx)
		if err != nil {
			return
		}
		var command wsRequest
		if json.Unmarshal(data, &command) != nil || command.Op != "subscribe" || len(command.Args) != 2 || command.Args[0].Channel != "account" || command.Args[1].Channel != "orders" || command.Args[1].InstType != "SPOT" {
			t.Error("private subscriptions missing or mixed with credentials")
			return
		}
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"event":"subscribe","arg":{"channel":"account"}}`))
		if p.publisher.Streams.Private() != 0 {
			t.Error("account channel alone opened order gate")
		}
		if session == 1 {
			_ = conn.Write(ctx, websocket.MessageText, []byte(`{"event":"error","code":"60012"}`))
			_, _, _ = conn.Read(ctx)
			return
		}
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"event":"subscribe","arg":{"channel":"orders","instType":"SPOT"}}`))
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"arg":{"channel":"orders"},"data":[{"instId":"BTC-USDT","ordId":"1","tdMode":"cash","clOrdId":"local","side":"sell","state":"partially_filled","ordType":"limit","sz":"2","accFillSz":"1","avgPx":"9","uTime":"1700000000100"}]}`))
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"arg":{"channel":"account"},"data":[{"uTime":"1700000000150","details":[{"ccy":"USDT","cashBal":"3","availBal":"2"}]}]}`))
		_, _, _ = conn.Read(ctx)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	p.client.Transport = httpfixture.Transport(mux.ServeHTTP)
	p.opts.privateMeta.privateWSURL = "ws" + strings.TrimPrefix(server.URL, "http") + "/private"
	done := make(chan struct{})
	go func() { defer close(done); p.startUserDataStream() }()
	for _, kind := range []schema.EventType{schema.EventTypeExecReport, schema.EventTypeBalanceUpdate} {
		select {
		case <-ctx.Done():
			t.Fatalf("private stream reconnect failed at session %d", sessions.Load())
		case evt := <-p.Events():
			if evt.Private == 0 || evt.Private != p.publisher.Streams.Private() {
				t.Error("execution feed not acknowledged")
			}
			if evt.Type != kind {
				t.Errorf("wrong private stream event: %s", evt.Type)
			}
			if report, ok := evt.Payload.(schema.ExecReportPayload); ok && (report.FilledQuantity != "1" || report.State != schema.ExecReportStatePARTIAL) {
				t.Errorf("report: %+v", report)
			}
			if balance, ok := evt.Payload.(schema.BalanceUpdatePayload); ok && (balance.Timestamp.UnixMilli() != 1700000000150 || balance.Total != "3") {
				t.Errorf("balance: %+v", balance)
			}
			p.pools.ReturnEventInst(evt)
		}
	}
	cancel()
	<-done
	if p.publisher.Streams.Private() != 0 {
		t.Error("session lingered after shutdown")
	}
	if sessions.Load() != 2 {
		t.Fatalf("expected one reconnect, got %d sessions", sessions.Load())
	}
}
