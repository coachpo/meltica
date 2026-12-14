package okx

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/testutil/httpfixture"
	json "github.com/goccy/go-json"
)

func mockAccount(t *testing.T, handler func(http.ResponseWriter, *http.Request, []byte)) *wallet {
	t.Helper()
	client := newWallet(map[string]string{"api_key": "test-key", "api_secret": "test-secret", "passphrase": "test-phrase"}).(*wallet)
	client.now = func() time.Time { return time.UnixMilli(1704067200000) }
	client.client.Transport = httpfixture.Transport(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Scheme != "https" || r.URL.Host != "openapi.okx.com" || r.Header.Get("OK-ACCESS-KEY") != "test-key" || r.Header.Get("OK-ACCESS-PASSPHRASE") != "test-phrase" || r.Header.Get("OK-ACCESS-TIMESTAMP") != "2024-01-01T00:00:00.000Z" {
			t.Fatal("wrong signed host, key or time")
		}
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		mac := hmac.New(sha256.New, []byte("test-secret"))
		_, _ = mac.Write([]byte("2024-01-01T00:00:00.000Z" + r.Method + r.URL.RequestURI() + string(body)))
		if r.Header.Get("OK-ACCESS-SIGN") != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
			t.Fatal("incorrect request preimage")
		}
		handler(w, r, body)
	})
	return client
}

func TestUnifiedAccountModesNeverExposeSeparateProductWallets(t *testing.T) {
	for _, tc := range []struct {
		level, master, perm, mode, permission string
		routes                                int
	}{
		{"1", "10", "read_only,trade", "spot", funds.Conditional, 2},
		{"2", "10", "trade", "futures", funds.Conditional, 2},
		{"3", "10", "trade", "multi_currency", funds.Conditional, 2},
		{"4", "10", "trade", "portfolio", funds.Conditional, 2},
		{"4", "10", "read_only,withdraw", "portfolio", funds.Denied, 0},
		{"1", "11", "trade", "subaccount", funds.Denied, 0},
		{"1", "", "trade", "unknown", funds.Unknown, 0},
		{"other", "10", "trade", "unknown", funds.Unknown, 0},
	} {
		c := mockAccount(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
			if r.Method != "GET" || r.URL.Path != "/api/v5/account/config" {
				t.Fatal("unexpected action")
			}
			_, _ = fmt.Fprintf(w, `{"code":"0","data":[{"uid":"10","mainUid":%q,"acctLv":%q,"perm":%q}]}`, tc.master, tc.level, tc.perm)
		})
		a, err := c.Inspect(t.Context())
		if err != nil || a.Mode != tc.mode || a.TransferPermission != tc.permission || len(a.Routes) != tc.routes || !slices.Equal(a.Wallets, []string{"funding", "trading"}) {
			t.Fatal(tc, a, err)
		}
	}
}

func TestManualTransferIsNotAWithdrawalAndRequiresStateLookup(t *testing.T) {
	const id = "32000000-0000-4000-8000-0123456789ab"
	const client = "320000000000400080000123456789ab"
	for _, reverse := range []bool{false, true} {
		from, to, source, target, expected := "6", "18", "funding", "trading", "2.1"
		if reverse {
			from, to, source, target, expected = "18", "6", "trading", "funding", "1.9"
		}
		write := 0
		response := fmt.Sprintf(`{"code":"0","data":[{"transId":"98765432123456789","clientId":"%s","amt":"1.50","ccy":"USDT","from":"%s","to":"%s","type":"0","state":"success"}]}`, client, from, to)
		c := mockAccount(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
			switch r.Method + " " + r.URL.Path {
			case "GET /api/v5/asset/balances", "GET /api/v5/account/max-withdrawal":
				if r.URL.Query().Get("ccy") != "USDT" || strings.HasSuffix(r.URL.Path, "balances") == reverse {
					t.Fatal("wrong source balance query")
				}
				_, _ = fmt.Fprint(w, `{"code":"0","data":[{"ccy":"USDT","availBal":"2.1","maxWd":"1.9","maxWdEx":"10"}]}`)
			case "POST /api/v5/asset/transfer":
				write++
				var m map[string]any
				if err := json.Unmarshal(body, &m); err != nil || len(m) != 8 || m["type"] != "0" || m["amt"] != "1.5" || m["ccy"] != "USDT" || m["from"] != from || m["to"] != to || m["clientId"] != client || m["loanTrans"] != false || m["omitPosRisk"] != "false" {
					t.Fatal("unsafe or imprecise transfer instruction")
				}
				_, _ = fmt.Fprint(w, response)
			case "GET /api/v5/asset/transfer-state":
				q := r.URL.Query()
				if q.Get("type") != "0" || len(q) != 2 || q.Get("transId") != "98765432123456789" && q.Get("clientId") != client {
					t.Fatal("wrong confirmation lookup")
				}
				_, _ = fmt.Fprint(w, response)
			default:
				t.Fatal("unexpected private endpoint")
			}
		})
		ctx := t.Context()
		a, err := c.Available(ctx, source, "USDT")
		if err != nil || a.Available != expected {
			t.Fatal(a, err)
		}
		terms := funds.Terms{Intent: funds.Intent{Route: funds.Route{From: source, To: target}, Provider: "test", Asset: "USDT", Amount: "1.5"}, ID: id, Venue: "okx", Mode: "portfolio"}
		receipt := c.Issue(ctx, terms)
		if receipt.State != funds.Pending || receipt.VenueID != "98765432123456789" || write != 1 {
			t.Fatal(receipt)
		}
		for _, ref := range []string{"", "98765432123456789"} {
			result, err := c.Lookup(ctx, funds.Record{Terms: terms, Outcome: funds.Outcome{VenueID: ref}})
			if err != nil || result.State != funds.Succeeded || result.VenueID != receipt.VenueID {
				t.Fatal(result, err)
			}
		}
		response = strings.Replace(response, `"1.50"`, `"1.51"`, 1)
		if _, err := c.Lookup(ctx, funds.Record{Terms: terms}); !errors.Is(err, funds.ErrUnconfirmed) {
			t.Fatal("confirmed another transfer")
		}
		response = `{"code":"58124","msg":"transfer in progress"}`
		if got := c.Issue(ctx, terms); got.State != funds.Pending || got.VenueID != "" {
			t.Fatal(got)
		}
		response = `{"code":"50004","msg":"request timed out"}`
		if got := c.Issue(ctx, terms); got.State != funds.Unknown {
			t.Fatal(got)
		}
		terms.To = "external"
		if got := c.Issue(ctx, terms); got.State != funds.Failed || write != 3 {
			t.Fatal("outside route sent")
		}
	}
}

func TestTransferRejectionRequiresAnUnambiguousExchangeFailure(t *testing.T) {
	for _, tc := range []struct {
		status           int
		code, data, want string
	}{
		{408, "58116", "[]", funds.Unknown}, {429, "50011", "[]", funds.Failed}, {200, "50011", "[]", funds.Failed}, {200, "58129", "[]", funds.Failed}, {200, "58015", "[]", funds.Failed},
		{200, "50011", `[{"transId":"9"}]`, funds.Unknown}, {500, "50011", "[]", funds.Unknown}, {400, "50004", "[]", funds.Unknown}, {200, "58124", "[]", funds.Pending},
	} {
		c := mockAccount(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			w.WriteHeader(tc.status)
			_, _ = fmt.Fprintf(w, `{"code":%q,"data":%s}`, tc.code, tc.data)
		})
		terms := funds.Terms{Intent: funds.Intent{Route: funds.Route{From: "funding", To: "trading"}, Provider: "desk", Asset: "USDT", Amount: "1"}, ID: "32000000-0000-4000-8000-0123456789ab", Venue: "okx", Mode: "spot"}
		if got := c.Issue(t.Context(), terms); got.State != tc.want {
			t.Error(tc, got)
		}
	}
}
