package binance

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/testutil/httpfixture"
)

func mockWallet(t *testing.T, handle func(http.ResponseWriter, *http.Request, url.Values)) *wallet {
	t.Helper()
	c := newWallet(map[string]string{"api_key": "fixture", "api_secret": "signing-test"}).(*wallet)
	c.now = func() time.Time { return time.UnixMilli(1704067200000) }
	c.client.Transport = httpfixture.Transport(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-MBX-APIKEY") != "fixture" || r.URL.Scheme != "https" {
			t.Fatal("unsigned request")
		}
		raw := r.URL.RawQuery
		if r.Method == "POST" {
			if raw != "" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
				t.Fatal("wrong body encoding")
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			raw = string(body)
		}
		input, sign, ok := strings.Cut(raw, "&signature=")
		mac := hmac.New(sha256.New, []byte("signing-test"))
		_, _ = mac.Write([]byte(input))
		if !ok || hex.EncodeToString(mac.Sum(nil)) != sign {
			t.Fatal("wrong signature")
		}
		params, err := url.ParseQuery(input)
		if err != nil || params.Get("timestamp") != "1704067200000" || params.Get("recvWindow") != "5000" {
			t.Fatal("bad timing")
		}
		handle(w, r, params)
	})
	return c
}

func TestWalletModeAndKeyPermissionLimitRoutes(t *testing.T) {
	for _, tc := range []struct {
		pm             string
		retail, permit bool
		mode           string
		count          int
	}{
		{`{"code":-21001}`, false, true, "separate", 26},
		{`{"accountType":"PM_2"}`, true, true, "portfolio", 4},
		{`{"accountType":"PM_1"}`, false, true, "portfolio_pro", 2},
		{`{"accountType":"PM_3"}`, false, true, "portfolio_pro", 2},
		{`{"code":-2015}`, false, true, "unknown", 2},
		{`{"code":-21001}`, true, true, "unknown", 2},
		{`{"code":-21001}`, false, false, "separate", 0},
	} {
		c := mockWallet(t, func(w http.ResponseWriter, r *http.Request, q url.Values) {
			if r.Method != "GET" || r.URL.Host != "api.binance.com" {
				t.Fatal("inspection must not move funds")
			}
			switch r.URL.Path {
			case "/api/v3/account":
				if q.Get("omitZeroBalances") != "true" {
					t.Fatal("missing filter")
				}
				_, _ = fmt.Fprint(w, `{"uid":911223344556677889,"canTrade":false,"balances":[{"asset":"USDT","free":"1.0000000000001"}]}`)
			case "/sapi/v1/account/info":
				_, _ = fmt.Fprintf(w, `{"isMarginEnabled":true,"isFutureEnabled":true,"isOptionsEnabled":true,"isPortfolioMarginRetailEnabled":%t}`, tc.retail)
			case "/sapi/v1/account/apiRestrictions":
				_, _ = fmt.Fprintf(w, `{"enableSpotAndMarginTrading":true,"permitsUniversalTransfer":%t}`, tc.permit)
			case "/sapi/v2/portfolio/account":
				if strings.Contains(tc.pm, "code") {
					w.WriteHeader(400)
				}
				_, _ = fmt.Fprint(w, tc.pm)
			default:
				t.Fatal("unexpected account lookup")
			}
		})
		a, err := c.Inspect(t.Context())
		if err != nil || a.UID != "911223344556677889" || a.SpotPermission != "denied" || a.Mode != tc.mode || len(a.Routes) != tc.count {
			t.Fatal(tc, a, err)
		}
		for _, route := range a.Routes {
			k := transferType(route)
			if k == "" || strings.Contains(k, "ISOLATED") || tc.mode != "separate" && strings.Contains(k, "FUTURE") {
				t.Fatal("unexpected route", k)
			}
		}
		if tc.mode == "portfolio" && !slices.Contains(a.Routes, funds.Route{From: "portfolio", To: "spot"}) {
			t.Fatal("portfolio has no route")
		}
		if balance, err := c.Available(t.Context(), funds.Spot, "USDT"); err != nil || balance.Available != "1.0000000000001" {
			t.Fatal(balance, err)
		}
	}
}

func TestWalletAvailabilityUsesNativeAccountAndAsset(t *testing.T) {
	c := mockWallet(t, func(w http.ResponseWriter, r *http.Request, q url.Values) {
		switch r.Method + " " + r.URL.Host + r.URL.Path {
		case "POST api.binance.com/sapi/v1/asset/get-funding-asset":
			_, _ = fmt.Fprint(w, `[{"asset":"ETH","free":"1","locked":"4"}]`)
		case "GET fapi.binance.com/fapi/v3/balance":
			_, _ = fmt.Fprint(w, `[{"asset":"BTC","maxWithdrawAmount":"100"},{"asset":"ETH","maxWithdrawAmount":"2"}]`)
		case "GET dapi.binance.com/dapi/v1/balance":
			_, _ = fmt.Fprint(w, `[{"asset":"ETH","withdrawAvailable":"3","availableBalance":"200"}]`)
		case "GET eapi.binance.com/eapi/v1/marginAccount":
			_, _ = fmt.Fprint(w, `{"asset":[{"asset":"ETH","available":"4"}]}`)
		case "GET api.binance.com/sapi/v1/margin/maxTransferable", "GET papi.binance.com/papi/v1/margin/maxWithdraw":
			if q.Get("asset") != "ETH" || q.Has("isolatedSymbol") {
				t.Fatal("wrong asset or product")
			}
			_, _ = fmt.Fprint(w, `{"amount":"5"}`)
		default:
			t.Fatal("unexpected balance request")
		}
	})
	for name, expected := range map[string]string{"funding": "1", "um": "2", "cm": "3", "options": "4", "portfolio": "5", "cross": "5"} {
		a, err := c.Available(t.Context(), name, "ETH")
		if err != nil || a.Available != expected {
			t.Fatal(a, err)
		}
	}
	if _, err := c.Available(t.Context(), "um", "USDT"); err == nil {
		t.Fatal("treated missing currency as zero")
	}
}

func TestWalletReceiptsRequireExactIDsAndHistoryPagination(t *testing.T) {
	const ack = `{"tranId":9223372036854775806}`
	for _, tc := range []struct {
		status      int
		body, state string
	}{
		{200, ack, "pending"}, {500, ack, "unknown"}, {408, `{"code":-5010}`, "unknown"}, {400, `{"code":-5010,"tranId":9234}`, "unknown"}, {200, `{"tranId":null}`, "unknown"}, {200, "{", "unknown"}, {400, `{"code":-5012}`, "unknown"}, {400, `{"code":-1007}`, "unknown"}, {400, `{"code":-5010}`, "failed"}, {307, "", "unknown"},
	} {
		writes, reads := 0, 0
		terminal := "CONFIRMED"
		c := mockWallet(t, func(w http.ResponseWriter, r *http.Request, q url.Values) {
			if r.URL.Host != "api.binance.com" || r.URL.Path != "/sapi/v1/asset/transfer" || q.Get("type") != "MAIN_UMFUTURE" {
				t.Fatal("unexpected host, path, direction or redirect")
			}
			if r.Method == "POST" {
				writes++
				if len(q) != 5 || q.Get("asset") != "USDT" || q.Get("amount") != "0.000000000000000001" {
					t.Fatal("changed numeric precision or sent extra fields")
				}
				if tc.status == 307 {
					w.Header().Set("Location", "https://api.binance.com/sapi/v1/unexpected")
				}
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
				return
			}
			reads++
			if q.Get("size") != "100" || q.Get("startTime") != "1704067139000" || q.Get("endTime") != "1704067200000" {
				t.Fatal("unbounded lookup")
			}
			if q.Get("current") == "1" {
				_, _ = fmt.Fprint(w, `{"total":101,"rows":[{"tranId":9223372036854775805,"asset":"USDT","amount":"0.000000000000000001","status":"CONFIRMED","type":"MAIN_UMFUTURE"}]}`)
			} else {
				_, _ = fmt.Fprintf(w, `{"total":101,"rows":[{"tranId":9223372036854775806,"asset":"USDT","amount":"0.0000000000000000010","status":%q,"type":"MAIN_UMFUTURE"}]}`, terminal)
			}
		})
		terms := funds.Terms{Venue: "binance", Intent: funds.Intent{Route: funds.Route{From: funds.Spot, To: funds.USDSeries}, Provider: "test", Amount: "0.000000000000000001", Asset: "USDT"}}
		receipt := c.Issue(t.Context(), terms)
		if receipt.State != tc.state || writes != 1 {
			t.Fatal(tc, receipt, writes)
		}
		r := funds.Record{Terms: terms, Outcome: receipt, Requested: 1704067199000}
		if tc.state == "pending" {
			if receipt.VenueID != "9223372036854775806" {
				t.Fatal("precision lost")
			}
			for status, want := range map[string]string{"CONFIRMED": "succeeded", "PENDING": "pending", "FAILED": "failed"} {
				terminal = status
				got, err := c.Lookup(t.Context(), r)
				if err != nil || got.State != want || got.VenueID != receipt.VenueID {
					t.Fatal(got, err)
				}
			}
			r.Amount = "1"
			if _, err := c.Lookup(t.Context(), r); err == nil {
				t.Fatal("accepted mismatched receipt")
			}
		} else if _, err := c.Lookup(t.Context(), r); err == nil || reads != 0 {
			t.Fatal("unauditable receipt matched by amount")
		}
		terms.From = "cm"
		if blocked := c.Issue(t.Context(), terms); blocked.State != funds.Failed || writes != 1 {
			t.Fatal("unexpected CM to UM transfer")
		}
	}
}
