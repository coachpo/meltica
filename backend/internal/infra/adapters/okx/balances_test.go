package okx

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/testutil/httpfixture"
	json "github.com/goccy/go-json"
)

func TestBalanceSnapshotsAndUpdatesUseCurrencyTimeAndCompleteAmounts(t *testing.T) {
	p := newTestOKXProvider(t)
	p.opts.Config.APIKey, p.opts.Config.APISecret, p.opts.Config.Passphrase = "fixture", "fixture", "fixture"
	defer func() {
		for len(p.events) > 0 {
			p.pools.ReturnEventInst(<-p.events)
		}
	}()
	const row = `{"uTime":"1700000000300","details":[{"ccy":"USDT","uTime":"1700000000100","availBal":"0","cashBal":"2"}]}`
	p.client.Transport = httpfixture.Transport(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "openapi.okx.com" || r.URL.Path != "/api/v5/account/balance" {
			t.Error("wrong signed host")
		}
		fmt.Fprint(w, `{"code":"0","data":[`+row+`]}`)
	})

	read := func() {
		t.Helper()
		if len(p.events) != 1 {
			t.Fatal("missing account balance")
		}
		evt := <-p.events
		defer p.pools.ReturnEventInst(evt)
		payload := evt.Payload.(schema.BalanceUpdatePayload)
		if payload.Timestamp.UnixMilli() != 1700000000100 || evt.IngestTS != payload.Timestamp || payload.Total != "2" || payload.Available != "0" {
			t.Error("wrong currency observation", payload)
		}
	}
	if err := p.publishBalanceSnapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	read()
	if err := p.handleAccount(wsEnvelope{Data: []json.RawMessage{json.RawMessage(row)}}); err != nil {
		t.Fatal(err)
	}
	read()
	for _, bad := range []string{
		`{"uTime":"1700000000300","details":[{"ccy":"BTC","availBal":"","cashBal":"0"}]}`,
		`{"details":[{"ccy":"BTC","cashBal":"1","availBal":"1"}]}`,
		`{"uTime":"1700000000300","details":[{"ccy":"BTC","uTime":"bad","availBal":"3","cashBal":"0"}]}`,
	} {
		if err := p.handleAccount(wsEnvelope{Data: []json.RawMessage{json.RawMessage(bad)}}); err == nil {
			t.Error("accepted malformed balance")
		}
	}
	if len(p.events) != 0 {
		t.Fatal("published incomplete or undated balance")
	}
}
