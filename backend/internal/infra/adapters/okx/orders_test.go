package okx

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	json "github.com/goccy/go-json"

	"github.com/coachpo/meltica/internal/domain/schema"
)

func TestSpotOrders(t *testing.T) {
	p := newTestOKXProvider(t)
	p.opts.Config.APIKey, p.opts.Config.APISecret, p.opts.Config.Passphrase = "test", "test", "test"
	for _, tc := range []struct {
		name    string
		kind    schema.OrderType
		status  int
		body    string
		unknown bool
	}{
		{"market", schema.OrderTypeMarket, 200, `{"code":"0","data":[{"ordId":"1","sCode":"0"}]}`, false},
		{"limit", schema.OrderTypeLimit, 200, `{"code":"0","data":[{"ordId":"2","sCode":"0"}]}`, false},
		{"rejected", schema.OrderTypeLimit, 400, `{"code":"1","data":[{"sCode":"51000"}]}`, false},
		{"timeout", schema.OrderTypeLimit, 400, `{"code":"50004","msg":"timeout"}`, true},
		{"row timeout", schema.OrderTypeLimit, 400, `{"code":"1","data":[{"sCode":"50004"}]}`, true},
		{"contradictory", schema.OrderTypeMarket, 200, `{"code":"1","data":[{"sCode":"0","ordId":"42"}]}`, true},
		{"wrong row", schema.OrderTypeMarket, 200, `{"code":"1","data":[{"sCode":"51000","clOrdId":"other"}]}`, true},
		{"duplicate", schema.OrderTypeMarket, 200, `{"code":"1","data":[{"sCode":"51016"}]}`, true},
		{"wrong count", schema.OrderTypeMarket, 200, `{"code":"1","data":[{"sCode":"51000"},{"sCode":"51000"}]}`, true},
		{"mixed status", schema.OrderTypeMarket, 200, `{"code":"0","data":[{"sCode":"51000"}]}`, true},
		{"unknown", schema.OrderTypeMarket, 400, `{"code":"1","data":[{"sCode":"59999"}]}`, true},
		{"server error", schema.OrderTypeMarket, 502, `bad gateway`, true},
		{"missing order", schema.OrderTypeMarket, 200, `{"code":"0","data":[]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if r.Method != "POST" || r.URL.Path != "/api/v5/trade/order" || body["sz"] != "1" || body["clOrdId"] != "local123" {
					t.Error("wrong submitted order")
				}
				if tc.kind == schema.OrderTypeMarket && (body["tgtCcy"] != "base_ccy" || body["px"] != nil || body["banAmend"] != true) {
					t.Error("market quantity must be denominated in base units")
				}
				if tc.kind == schema.OrderTypeLimit && (body["tgtCcy"] != nil || body["px"] != "99" || body["banAmend"] != nil) {
					t.Error("unexpected limit fields")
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
			err := p.submitOrder(t.Context(), symbolMeta{instID: "BTC-USDT"}, req, func() error { return nil }, func(id string) error {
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
		})
	}
}
