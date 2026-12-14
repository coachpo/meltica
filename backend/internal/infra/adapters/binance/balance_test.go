package binance

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/testutil/httpfixture"
)

func TestAccountPrecisionAndMissingFieldsCannotBecomeFallbackBalances(t *testing.T) {
	p := newTestProvider(t)
	defer func() {
		for len(p.events) > 0 {
			p.pools.ReturnEventInst(<-p.events)
		}
	}()
	p.handleUserDataMessage([]byte(`{"e":"outboundAccountPosition","u":1700000000100,"B":[{"a":"MISSING","l":"1"},{"a":"BAD","l":"invalid","f":"3"},{"a":"ZERO","l":"0","f":"0.0"}]}`))
	if len(p.events) != 1 {
		t.Errorf("fabricated a balance for an incomplete currency: %v", p.balances)
	}
	for len(p.events) > 0 {
		evt := <-p.events
		if evt.Symbol == "ZERO" {
			payload := evt.Payload.(schema.BalanceUpdatePayload)
			if payload.Total != "0" || payload.Available != "0" || payload.Timestamp.UnixMilli() != 1700000000100 {
				t.Error("wrong zero", payload)
			}
		}
		p.pools.ReturnEventInst(evt)
	}
	for _, raw := range []string{
		`{"balances":[{"asset":"BTC","free":"1","locked":"0"}]}`,
		`{"updateTime":1700000000110,"balances":[{"asset":"BTC","free":"1","locked":"bad"}]}`,
	} {
		p.client.Transport = httpfixture.Transport(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Host != "api.binance.com" || r.URL.Path != "/api/v3/account" {
				t.Error("wrong signed host")
			}
			fmt.Fprint(w, raw)
		})

		err := p.publishBalanceSnapshot(t.Context())

		if err == nil || len(p.events) > 0 {
			t.Error("accepted unavailable REST account data", err)
		}
	}
}
