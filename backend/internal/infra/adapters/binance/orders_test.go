package binance

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/coachpo/meltica/internal/domain/schema"
)

func TestSpotOrders(t *testing.T) {
	p := newTestProvider(t)
	meta := symbolMeta{canonical: "BTC-USDT", rest: "BTCUSDT"}
	for _, tc := range []struct {
		name    string
		kind    schema.OrderType
		status  int
		body    string
		unknown bool
	}{
		{"market", schema.OrderTypeMarket, 200, `{"orderId":1,"symbol":"BTCUSDT","side":"BUY","type":"MARKET","clientOrderId":"local123","transactTime":1700000000000,"status":"FILLED","executedQty":"1","origQty":"1","cummulativeQuoteQty":"98","fills":[{"qty":"0.5","price":"97","commission":"0.1","commissionAsset":"BNB","tradeId":11},{"qty":"0.5","price":"99","commission":"0.02","commissionAsset":"BTC","tradeId":12}]}`, false},
		{"limit", schema.OrderTypeLimit, 200, `{"orderId":2,"symbol":"BTCUSDT","side":"BUY","type":"LIMIT","price":"99","clientOrderId":"local123","transactTime":1700000000000,"status":"NEW","origQty":"1","executedQty":"0"}`, false},
		{"rejected", schema.OrderTypeLimit, 400, `{"code":-2010,"msg":"rejected"}`, false},
		{"timeout", schema.OrderTypeLimit, 400, `{"code":-1007,"msg":"timeout"}`, true},
		{"unknown", schema.OrderTypeMarket, 400, `{"code":-1000,"msg":"unknown"}`, true},
		{"duplicate", schema.OrderTypeMarket, 400, `{"code":-2010,"msg":"Duplicate order sent."}`, true},
		{"invalid signature", schema.OrderTypeMarket, 400, `{"code":-1022}`, false},
		{"unidentified", schema.OrderTypeMarket, 400, `{"code":-123456}`, true},
		{"missing", schema.OrderTypeMarket, 400, `{}`, true},
		{"server error", schema.OrderTypeMarket, 502, `bad gateway`, true},
		{"missing order", schema.OrderTypeMarket, 200, `{}`, true},
		{"conflicting cumulative amount", schema.OrderTypeMarket, 200, `{"orderId":1,"symbol":"BTCUSDT","side":"BUY","type":"MARKET","clientOrderId":"local123","transactTime":1700000000000,"status":"FILLED","executedQty":"1","origQty":"1","cummulativeQuoteQty":"1","fills":[{"qty":"0.5","price":"97"},{"qty":"0.5","price":"99"}]}`, true},
		{"wrong side", schema.OrderTypeMarket, 200, `{"orderId":1,"symbol":"BTCUSDT","side":"SELL","type":"MARKET","clientOrderId":"local123","transactTime":1700000000000,"status":"FILLED","executedQty":"1","origQty":"1","cummulativeQuoteQty":"98"}`, true},
		{"unidentified full", schema.OrderTypeMarket, 200, `{"orderId":1,"status":"FILLED","executedQty":"1","origQty":"1","cummulativeQuoteQty":"98"}`, true},
		{"truncated", schema.OrderTypeMarket, 200, `{"orderId":`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/api/v3/order" || r.FormValue("symbol") != "BTCUSDT" ||
					r.FormValue("newClientOrderId") != "local123" || r.FormValue("quantity") != "1" {
					t.Error("wrong submitted order")
				}
				if tc.kind == schema.OrderTypeMarket && (r.FormValue("timeInForce") != "" || r.FormValue("price") != "") {
					t.Error("unexpected limit fields on market order")
				}
				if tc.kind == schema.OrderTypeLimit && (r.FormValue("timeInForce") != "GTC" || r.FormValue("price") != "99") {
					t.Error("missing limit fields")
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			p.opts.privateMeta.apiBaseURL = server.URL
			req := schema.OrderRequest{ClientOrderID: "local123", OrderType: tc.kind, Quantity: "1", Side: schema.TradeSideBuy}
			if tc.kind == schema.OrderTypeLimit {
				price := "99"
				req.Price = &price
			}
			var receipt string
			err := p.submitOrder(t.Context(), meta, req, func() error { return nil }, func(id string) error {
				if receipt != "" {
					t.Fatal("duplicate receipt")
				}
				receipt = id
				return nil
			})
			if (err == nil && (tc.name == "market" && receipt != "1" || tc.name == "limit" && receipt != "2")) || err != nil && receipt != "" {
				t.Fatal("wrong receipt", receipt, err)
			}
			if (err == nil) != (tc.status == 200 && !tc.unknown) || errors.Is(err, schema.ErrOrderOutcomeUnknown) != tc.unknown {
				t.Fatalf("order result: %v", err)
			}
			if err != nil && len(p.events) > 0 {
				t.Fatal("unconfirmed response emitted")
			}
			if err == nil {
				evt := <-p.Events()
				defer p.pools.ReturnEventInst(evt)
				report := evt.Payload.(schema.ExecReportPayload)
				if report.ClientOrderID != req.ClientOrderID || evt.Symbol != meta.canonical || report.OrderType != tc.kind {
					t.Fatalf("acknowledgement: %+v", report)
				}
				if tc.kind == schema.OrderTypeMarket && (report.State != schema.ExecReportStateFILLED || report.AvgFillPrice != "98" || len(report.Matches) != 2 || report.Matches[0].FeeAsset != "BNB" || report.Matches[1].Fee != "0.02") {
					t.Fatalf("fill: %+v", report)
				}
			}
		})
	}
}
