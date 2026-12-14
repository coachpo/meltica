package okx

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/infra/adapters/shared"
	json "github.com/goccy/go-json"
)

type wallet struct {
	cfg    Config
	base   string
	now    func() time.Time
	client *http.Client
}

func newWallet(keys map[string]string) funds.Client {
	w := new(wallet)
	w.cfg.APIKey, w.cfg.APISecret, w.cfg.Passphrase = keys["api_key"], keys["api_secret"], keys["passphrase"]
	w.base, w.now, w.client = okxPrivateMetadata.apiBaseURL, time.Now, shared.AccountHTTP(defaultHTTPTimeout)
	return w
}

var okCode = regexp.MustCompile(`^[0-9]{1,8}$`)
var okIdentifier = regexp.MustCompile(`^[A-Za-z0-9]{1,64}$`)

func (w *wallet) call(ctx context.Context, method, path string, params url.Values, body []byte, out any) (string, error) {
	target := w.base + "/api/v5" + path

	req, err := shared.AccountRequest(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return "", funds.ErrUnavailable
	}
	req.URL.RawQuery = params.Encode()
	req.Header.Set("Content-Type", "application/json")
	signRequest(w.cfg, req, w.now().UTC().Format(accountTimeLayout), string(body))
	status, data, err := shared.PrivateResponse(w.client.Do(req))
	if err != nil {
		return "", funds.ErrUnavailable
	}
	var payload struct {
		Code string          `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(data, &payload) != nil || !okCode.MatchString(payload.Code) {
		return "", funds.ErrUnavailable
	}
	if payload.Code != "0" {
		// An error envelope that also describes an accepted transfer is
		// contradictory. Never release a reservation on its code alone.
		if method == http.MethodPost && len(payload.Data) > 0 {
			var rows []json.RawMessage
			if json.Unmarshal(payload.Data, &rows) != nil || len(rows) > 0 {
				return "", funds.ErrUnavailable
			}
		}
		if payload.Code == "50011" && status != http.StatusOK && status != http.StatusTooManyRequests || (payload.Code == "58129" || payload.Code == "58015") && status != http.StatusOK {
			return "", funds.ErrUnavailable
		}
		return payload.Code, funds.ErrUnavailable
	}
	if status != http.StatusOK || json.Unmarshal(payload.Data, out) != nil {
		return "", funds.ErrUnavailable
	}
	return payload.Code, nil
}

func (w *wallet) Inspect(ctx context.Context) (funds.Account, error) {
	var a funds.Account
	var rows []struct {
		UID         string `json:"uid"`
		Master      string `json:"mainUid"`
		Level       string `json:"acctLv"`
		Permissions string `json:"perm"`
	}
	_, err := w.call(ctx, http.MethodGet, "/account/config", nil, nil, &rows)
	if err != nil || len(rows) != 1 || !okIdentifier.MatchString(rows[0].UID) {
		return a, funds.ErrUnavailable
	}
	row := rows[0]
	a.Venue, a.UID = "okx", row.UID
	a.Wallets = []string{funds.Funding, funds.Trading}
	a.Mode = map[string]string{"1": "spot", "2": "futures", "3": "multi_currency", "4": "portfolio"}[row.Level]
	a.TransferPermission, a.SpotPermission = funds.Unknown, funds.Unknown
	if row.Permissions != "" {
		a.SpotPermission = funds.Denied
		a.TransferPermission = funds.Denied
		if slices.ContainsFunc(strings.Split(row.Permissions, ","), func(v string) bool { return strings.TrimSpace(v) == "trade" }) {
			// The config endpoint has no dedicated Transfer grant. Trade is a
			// prerequisite, not proof this transfer or instrument is permitted.
			a.SpotPermission, a.TransferPermission = funds.Conditional, funds.Conditional
		}
	}
	if a.Mode == "" || row.Master == "" {
		a.Mode = funds.Unknown
		a.TransferPermission = funds.Unknown
		return a, nil
	}
	if row.UID != row.Master {
		a.Mode = "subaccount"
		a.TransferPermission = funds.Denied
		return a, nil
	}
	if a.TransferPermission == funds.Conditional {
		a.Routes = []funds.Route{{From: funds.Funding, To: funds.Trading}, {From: funds.Trading, To: funds.Funding}}
	}
	return a, nil
}

func (w *wallet) Available(ctx context.Context, from, asset string) (funds.Allowance, error) {
	var a funds.Allowance
	var rows []struct {
		Currency string `json:"ccy"`
		Free     string `json:"availBal"`
		Maximum  string `json:"maxWd"`
	}
	path := "/asset/balances"
	switch from {
	case funds.Trading:
		path = "/account/max-withdrawal"
	case funds.Funding:
	default:
		return a, funds.ErrRoute
	}
	_, err := w.call(ctx, http.MethodGet, path, url.Values{"ccy": {asset}}, nil, &rows)
	if err != nil || len(rows) != 1 || rows[0].Currency != asset {
		return a, funds.ErrBalance
	}
	if from == funds.Trading {
		a.Available, a.Basis = rows[0].Maximum, "maxWd"
	} else {
		a.Available, a.Basis = rows[0].Free, "availBal"
	}
	return a, nil
}

const transferPath = "/asset/transfer"

type okTransfer struct {
	ID     string `json:"transId"`
	Client string `json:"clientId"`
	Type   string `json:"type"`
	State  string `json:"state"`
	Asset  string `json:"ccy"`
	Amount string `json:"amt"`
	From   string `json:"from"`
	To     string `json:"to"`
	Sub    string `json:"subAcct"`
}

func okWallet(name string) string {
	return map[string]string{funds.Funding: "6", funds.Trading: "18"}[name]
}
func clientID(id string) string { return strings.ReplaceAll(id, "-", "") }
func (v okTransfer) matches(t funds.Terms) bool {
	return okIdentifier.MatchString(v.ID) && v.Client == clientID(t.ID) && v.Sub == "" && v.Asset == t.Asset && funds.SameAmount(v.Amount, t.Amount) && v.From == okWallet(t.From) && v.To == okWallet(t.To)
}

func (w *wallet) Issue(ctx context.Context, t funds.Terms) funds.Outcome {
	var out funds.Outcome
	out.State = funds.Unknown
	from, to := okWallet(t.From), okWallet(t.To)
	if !t.Valid() || t.Venue != "okx" || from == "" || to == "" {
		out.State, out.Code = funds.Failed, "unsupported_path"
		return out
	}
	params := map[string]any{"type": "0", "ccy": t.Asset, "amt": t.Amount, "from": from, "to": to, "clientId": clientID(t.ID)}
	switch t.Mode {
	case "portfolio":
		params["omitPosRisk"] = "false"
		params["loanTrans"] = false
	case "spot", "multi_currency":
		params["loanTrans"] = false
	case "futures":
	default:
		out.State, out.Code = funds.Failed, "unsupported_mode"
		return out
	}
	body, err := json.Marshal(params)
	if err != nil {
		out.State, out.Code = funds.Failed, "not_sent"
		return out
	}
	var rows []okTransfer
	code, err := w.call(ctx, http.MethodPost, transferPath, nil, body, &rows)
	if err != nil {
		out.Code = code
		switch code {
		case "58124":
			out.State = funds.Pending
		case "50011", "58015", "58129", "50030", "50102", "50111", "50113", "50120", "58100", "58101", "58102", "58103",
			"58104", "58105", "58106", "58107", "58110", "58111", "58112", "58113", "58114", "58115",
			"58116", "58117", "58119", "58120", "58121", "58123", "58125", "58126", "58127":
			out.State = funds.Failed
		}
		return out
	}
	if len(rows) != 1 || !rows[0].matches(t) || rows[0].Type != "" && rows[0].Type != "0" {
		out.Code = "receipt_mismatch"
		return out
	}
	out.State, out.VenueID = funds.Pending, rows[0].ID
	return out
}

func (w *wallet) Lookup(ctx context.Context, r funds.Record) (funds.Outcome, error) {
	var out funds.Outcome
	params := url.Values{"type": {"0"}}
	if r.VenueID != "" {
		params.Set("transId", r.VenueID)
	} else {
		params.Set("clientId", clientID(r.ID))
	}
	var rows []okTransfer
	_, err := w.call(ctx, http.MethodGet, transferPath+"-state", params, nil, &rows)
	if err != nil || len(rows) != 1 {
		return out, funds.ErrUnconfirmed
	}
	v := rows[0]
	if !v.matches(r.Terms) || v.Type != "0" || r.VenueID != "" && r.VenueID != v.ID {
		return out, funds.ErrUnconfirmed
	}
	switch v.State {
	case "success":
		out.State = funds.Succeeded
	case "failed":
		out.State = funds.Failed
	case "pending":
		out.State = funds.Pending
	default:
		return out, funds.ErrUnconfirmed
	}
	out.VenueID = v.ID
	return out, nil
}
