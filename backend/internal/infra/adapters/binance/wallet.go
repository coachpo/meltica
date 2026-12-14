package binance

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/infra/adapters/shared"
	json "github.com/goccy/go-json"
)

const walletHost = "https://api.binance.com"
const universalPath = "/sapi/v1/asset/transfer"

type wallet struct {
	key, secret string
	client      *http.Client
	now         func() time.Time
	spot        map[string]string
}

func newWallet(keys map[string]string) funds.Client {
	return &wallet{key: keys["api_key"], secret: keys["api_secret"], client: shared.AccountHTTP(defaultHTTPTimeout), now: time.Now, spot: make(map[string]string)}
}

// Host selection is internal, not an account setting. Each body is signed
// verbatim and submitted once. Do not retry transfers on a transport error.
func (w *wallet) call(ctx context.Context, method, endpoint string, params url.Values, out any) (int, error) {
	if params == nil {
		params = url.Values{}
	}
	params.Set("timestamp", strconv.FormatInt(w.now().UnixMilli(), 10))
	if !params.Has("recvWindow") {
		params.Set("recvWindow", "5000")
	}
	encoded := params.Encode()
	encoded += "&signature=" + signPayload(encoded, w.secret)
	body := ""
	if method == http.MethodPost {
		body = encoded
	}
	req, err := shared.AccountRequest(ctx, method, endpoint, strings.NewReader(body))
	if err != nil {
		return 0, funds.ErrUnavailable
	}
	if method == http.MethodGet {
		req.URL.RawQuery = encoded
	}
	req.Header.Set("X-MBX-APIKEY", w.key)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	status, data, err := shared.PrivateResponse(w.client.Do(req))
	if err != nil {
		return 0, funds.ErrUnavailable
	}
	var errorBody struct {
		Code    int             `json:"code"`
		Receipt json.RawMessage `json:"tranId"`
	}
	if json.Unmarshal(data, &errorBody) == nil && errorBody.Code < 0 {
		if len(errorBody.Receipt) > 0 {
			return 0, funds.ErrUnavailable
		}
		return errorBody.Code, funds.ErrUnavailable
	}
	if status != http.StatusOK || json.Unmarshal(data, out) != nil {
		return 0, funds.ErrUnavailable
	}
	return 0, nil
}

type accountFlags struct {
	Futures   bool  `json:"isFutureEnabled"`
	Options   bool  `json:"isOptionsEnabled"`
	Cross     bool  `json:"isMarginEnabled"`
	Portfolio *bool `json:"isPortfolioMarginRetailEnabled"`
}

func (w *wallet) Inspect(ctx context.Context) (funds.Account, error) {
	var a funds.Account
	var spot struct {
		UID      json.Number `json:"uid"`
		CanTrade *bool       `json:"canTrade"`
		Balances []struct {
			Asset string `json:"asset"`
			Free  string `json:"free"`
		} `json:"balances"`
	}
	_, err := w.call(ctx, http.MethodGet, walletHost+"/api/v3/account", url.Values{"omitZeroBalances": {"true"}}, &spot)
	if err != nil || !positiveID(spot.UID) {
		return a, funds.ErrUnavailable
	}
	a.UID, a.Venue = spot.UID.String(), "binance"
	a.Wallets = []string{funds.Spot, funds.Funding, funds.USDSeries, funds.CoinSeries, funds.Cross, funds.Options, funds.Portfolio}
	for _, b := range spot.Balances {
		w.spot[b.Asset] = b.Free
	}
	var permissions struct {
		Universal *bool `json:"permitsUniversalTransfer"`
		Trading   *bool `json:"enableSpotAndMarginTrading"`
	}
	if _, err := w.call(ctx, http.MethodGet, walletHost+"/sapi/v1/account/apiRestrictions", nil, &permissions); err != nil {
		return a, funds.ErrUnavailable
	}
	a.TransferPermission, a.SpotPermission = funds.Unknown, funds.Unknown
	if spot.CanTrade != nil && permissions.Trading != nil {
		a.SpotPermission = funds.Denied
		if *spot.CanTrade && *permissions.Trading {
			a.SpotPermission = funds.Granted
		}
	}
	if permissions.Universal != nil {
		a.TransferPermission = funds.Denied
		if *permissions.Universal {
			a.TransferPermission = funds.Granted
		}
	}
	var flags accountFlags
	if _, err := w.call(ctx, http.MethodGet, walletHost+"/sapi/v1/account/info", nil, &flags); err != nil {
		return a, funds.ErrUnavailable
	}
	var pm struct {
		Kind string `json:"accountType"`
	}
	code, err := w.call(ctx, http.MethodGet, walletHost+"/sapi/v2/portfolio/account", nil, &pm)
	// A missing grant, timeout or retail=false alone does not prove that the
	// account has independent wallets. PM Pro is not the retail PM product.
	a.Mode = funds.Unknown
	switch {
	case code == -21001 && flags.Portfolio != nil && !*flags.Portfolio:
		a.Mode = "separate"
	case err == nil && pm.Kind == "PM_2" && flags.Portfolio != nil && *flags.Portfolio:
		a.Mode = "portfolio"
	case err == nil && (pm.Kind == "PM_1" || pm.Kind == "PM_3"):
		a.Mode = "portfolio_pro"
	}
	if a.TransferPermission == funds.Granted {
		a.Routes = routesFor(a.Mode, flags)
	}
	return a, nil
}

// These are direct pairs in the Wallet Universal Transfer API. Never
// synthesize an indirect move or infer a direction by joining input strings.
var directPairs = [][2]string{
	{funds.Spot, funds.Funding},
	{funds.Spot, funds.USDSeries}, {funds.Spot, funds.CoinSeries}, {funds.Spot, funds.Cross}, {funds.Spot, funds.Options},
	{funds.Funding, funds.USDSeries}, {funds.Funding, funds.CoinSeries}, {funds.Funding, funds.Cross}, {funds.Funding, funds.Options},
	{funds.Cross, funds.USDSeries}, {funds.Cross, funds.CoinSeries}, {funds.Cross, funds.Options}, {funds.USDSeries, funds.Options},
	{funds.Spot, funds.Portfolio},
}

func routesFor(mode string, flags accountFlags) []funds.Route {
	enabled := map[string]bool{funds.Spot: true, funds.Funding: true}
	switch mode {
	case "separate":
		enabled[funds.USDSeries], enabled[funds.CoinSeries] = flags.Futures, flags.Futures
		enabled[funds.Options], enabled[funds.Cross] = flags.Options, flags.Cross
	case "portfolio":
		enabled[funds.Portfolio] = true
	}
	var routes []funds.Route
	for _, p := range directPairs {
		if enabled[p[0]] && enabled[p[1]] {
			routes = append(routes, funds.Route{From: p[0], To: p[1]}, funds.Route{From: p[1], To: p[0]})
		}
	}
	return routes
}

func transferType(route funds.Route) string {
	wallets := map[string]string{funds.Spot: "MAIN", funds.Funding: "FUNDING", funds.USDSeries: "UMFUTURE", funds.CoinSeries: "CMFUTURE", funds.Options: "OPTION", funds.Portfolio: "PORTFOLIO_MARGIN", funds.Cross: "MARGIN"}
	for _, p := range directPairs {
		if route.From == p[0] && route.To == p[1] || route.From == p[1] && route.To == p[0] {
			return wallets[route.From] + "_" + wallets[route.To]
		}
	}
	return ""
}

type currencyBalance struct {
	Asset        string `json:"asset"`
	Free         string `json:"free"`
	Maximum      string `json:"maxWithdrawAmount"`
	Withdrawable string `json:"withdrawAvailable"`
	Available    string `json:"available"`
}

func (w *wallet) Available(ctx context.Context, from, asset string) (funds.Allowance, error) {
	var a funds.Allowance
	var rows []currencyBalance
	var err error
	filter := url.Values{"asset": {asset}}
	switch from {
	case funds.Spot:
		a.Available, a.Basis = w.spot[asset], "free"
	case funds.Funding:
		_, err = w.call(ctx, http.MethodPost, walletHost+"/sapi/v1/asset/get-funding-asset", filter, &rows)
	case funds.USDSeries:
		_, err = w.call(ctx, http.MethodGet, "https://fapi.binance.com/fapi/v3/balance", nil, &rows)
	case funds.CoinSeries:
		_, err = w.call(ctx, http.MethodGet, "https://dapi.binance.com/dapi/v1/balance", nil, &rows)
	case funds.Options:
		var option struct {
			Assets []currencyBalance `json:"asset"`
		}
		_, err = w.call(ctx, http.MethodGet, "https://eapi.binance.com/eapi/v1/marginAccount", nil, &option)
		rows = option.Assets
	case funds.Portfolio, funds.Cross:
		endpoint := walletHost + "/sapi/v1/margin/maxTransferable"
		a.Basis = "maxTransferable"
		if from == funds.Portfolio {
			endpoint = "https://papi.binance.com/papi/v1/margin/maxWithdraw"
			a.Basis = "maxWithdraw"
		}
		var balance struct {
			Amount string `json:"amount"`
		}
		_, err = w.call(ctx, http.MethodGet, endpoint, filter, &balance)
		a.Available = balance.Amount
	default:
		return a, funds.ErrRoute
	}
	if err != nil {
		return a, funds.ErrBalance
	}
	for _, v := range rows {
		if v.Asset != asset {
			continue
		}
		if a.Basis != "" {
			return a, funds.ErrBalance
		}
		switch from {
		case funds.Funding:
			a.Available, a.Basis = v.Free, "free"
		case funds.Options:
			a.Available, a.Basis = v.Available, "available"
		case funds.CoinSeries:
			a.Available, a.Basis = v.Withdrawable, "withdrawAvailable"
		case funds.USDSeries:
			a.Available, a.Basis = v.Maximum, "maxWithdrawAmount"
		}
	}
	if a.Available == "" {
		return a, funds.ErrBalance
	}
	return a, nil
}

func positiveID(n json.Number) bool {
	id, err := strconv.ParseInt(n.String(), 10, 64)
	return err == nil && id > 0
}

func (w *wallet) Issue(ctx context.Context, t funds.Terms) funds.Outcome {
	var out funds.Outcome
	kind := transferType(t.Route)
	if kind == "" || !t.Valid() || t.Venue != "binance" {
		out.State, out.Code = funds.Failed, "unsupported_path"
		return out
	}
	var ack struct {
		ID json.Number `json:"tranId"`
	}
	code, err := w.call(ctx, http.MethodPost, walletHost+universalPath, url.Values{"type": {kind}, "amount": {t.Amount}, "asset": {t.Asset}}, &ack)
	if err != nil || !positiveID(ack.ID) {
		out.State = funds.Unknown
		if code != 0 {
			out.Code = strconv.Itoa(code)
		}
		switch code {
		case -1021, -1022, -2014, -2015, -5002, -5003, -5007, -5010, -5011:
			out.State = funds.Failed
			// The documented -5012 has both pending and account-error meanings.
			// Never infer success or rejection, and never retry it automatically.
		}
		return out
	}
	out.State, out.VenueID = funds.Pending, ack.ID.String()
	return out
}

type historyRow struct {
	ID     json.Number `json:"tranId"`
	Asset  string      `json:"asset"`
	Amount string      `json:"amount"`
	Type   string      `json:"type"`
	Status string      `json:"status"`
}

func (w *wallet) Lookup(ctx context.Context, r funds.Record) (funds.Outcome, error) {
	var out funds.Outcome
	kind := transferType(r.Route)
	if r.VenueID == "" || kind == "" {
		return out, funds.ErrUnconfirmed
	}
	// Anchor on the original request time. A matching amount, timestamp or
	// symbol alone cannot identify a transfer when an acknowledgement is lost.
	params := url.Values{
		"type": {kind}, "size": {"100"}, "startTime": {strconv.FormatInt(r.Requested-60000, 10)},
		"endTime": {strconv.FormatInt(min(w.now().UnixMilli(), r.Requested+600000), 10)},
	}
	for page := 1; ; page++ {
		params.Set("current", strconv.Itoa(page))
		var result struct {
			Total int          `json:"total"`
			Rows  []historyRow `json:"rows"`
		}
		if _, err := w.call(ctx, http.MethodGet, walletHost+universalPath, params, &result); err != nil {
			return out, funds.ErrUnconfirmed
		}
		for _, v := range result.Rows {
			if v.ID.String() != r.VenueID {
				continue
			}
			if v.Type != kind || v.Asset != r.Asset || !funds.SameAmount(v.Amount, r.Amount) {
				return out, funds.ErrUnconfirmed
			}
			switch v.Status {
			case "CONFIRMED":
				out.State = funds.Succeeded
			case "FAILED":
				out.State = funds.Failed
			case "PENDING":
				out.State = funds.Pending
			default:
				return out, funds.ErrUnconfirmed
			}
			out.VenueID = r.VenueID
			return out, nil
		}
		if len(result.Rows) == 0 || page*100 >= result.Total {
			return out, funds.ErrUnconfirmed
		}
	}
}
