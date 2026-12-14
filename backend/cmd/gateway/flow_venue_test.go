package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/riskstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/spot"
	"github.com/coachpo/meltica/internal/infra/adapters/shared"
	json "github.com/goccy/go-json"
	"github.com/shopspring/decimal"
)

const flowSymbol = "BTC-USDT"

// Observe the real, synchronous checkpoint. Entering Save is an upper
// bound on the time the gate was latched, not the instant the lock was taken.
type flowJournal struct {
	riskstore.Journal
	entered, saving, saved atomic.Int64
}

func (j *flowJournal) Save(ctx context.Context, s riskstore.Checkpoint) error {
	if s.Latch == "manual" {
		j.saving.Store(time.Now().UnixNano())
		defer func() { j.saved.Store(time.Now().UnixNano()) }()
	}
	return j.Journal.Save(ctx, s)
}

type flowVenue struct {
	pub                                    *shared.Publisher
	events                                 chan *schema.Event
	server                                 *httptest.Server
	token                                  string
	journal                                *flowJournal
	halt                                   bool
	checks, sent, bound, lookup            []time.Duration
	handler, latch, save, response, denied []time.Duration
	err                                    error
}

func (*flowVenue) Name() string                   { return "isolated" }
func (*flowVenue) Start(context.Context) error    { return nil }
func (v *flowVenue) Events() <-chan *schema.Event { return v.events }
func (*flowVenue) Errors() <-chan error           { return nil }
func (*flowVenue) Catalog() provider.InstrumentCatalog {
	return provider.NewInstrumentCatalog([]schema.Instrument{{Symbol: flowSymbol, Type: schema.InstrumentTypeSpot, BaseCurrency: "BTC", QuoteCurrency: "USDT", Venue: "FIXTURE", PriceIncrement: "0.01", QuantityIncrement: "0.001"}})
}
func (v *flowVenue) SubscribeRoute(r dispatcher.Route) error {
	if r.Type == schema.RouteTypeTrade {
		v.pub.Streams.Connect(true, schema.EventTypeTrade)
		v.pub.Streams.Select(schema.EventTypeTrade, []string{flowSymbol}, true)
		v.pub.Streams.Account(true)
	}
	return nil
}
func (v *flowVenue) UnsubscribeRoute(r dispatcher.Route) error {
	if r.Type == schema.RouteTypeTrade {
		v.pub.Streams.Connect(false, schema.EventTypeTrade)
		v.pub.Streams.Account(false)
	}
	return nil
}
func (v *flowVenue) ExecutionSession() uint64          { return v.pub.Streams.Private() }
func (v *flowVenue) Current(signal schema.Signal) bool { return v.pub.Streams.Current(signal) }
func (*flowVenue) AccountOwner(context.Context) (string, error) {
	return funds.OwnerKey("probe", "closed"), nil
}
func (v *flowVenue) Identify(ctx context.Context) (spot.Account, error) {
	owner, err := v.AccountOwner(ctx)
	return spot.Account{Owner: owner, Wallet: "spot"}, err
}
func (v *flowVenue) Assess(_ context.Context, _ spot.Account, req schema.OrderRequest) (spot.Assessment, error) {
	if req.Symbol != flowSymbol || req.Provider != v.Name() || req.OrderType != schema.OrderTypeLimit || req.Price == nil ||
		req.Side != schema.TradeSideBuy || req.Quantity != "0.001" {
		return spot.Assessment{}, spot.ErrRules
	}
	price, err := decimal.NewFromString(*req.Price)
	if err != nil || !price.IsPositive() {
		return spot.Assessment{}, spot.ErrRules
	}
	v.checks = append(v.checks, time.Since(req.Timestamp))
	return spot.Assessment{Asset: "USDT", Required: price.Shift(-3), Available: decimal.NewFromInt(100000), BalanceAt: time.Now()}, nil
}

// Every accepted order expires without a fill. A lookup can race the
// in-process account stream; both must refer to the same terminal order.
func terminal(id, price string) schema.ExecReportPayload {
	return schema.ExecReportPayload{ClientOrderID: id, ExchangeOrderID: "closed-" + id, State: schema.ExecReportStateEXPIRED, Side: schema.TradeSideBuy, OrderType: schema.OrderTypeLimit, Price: price, Quantity: "0.001", FilledQuantity: "0", Timestamp: time.Now()}
}
func (v *flowVenue) LookupSpot(_ context.Context, row orderstore.Reservation) (schema.ExecReportPayload, error) {
	return terminal(row.ClientOrderID, row.Price), nil
}
func (v *flowVenue) Dispatch(ctx context.Context, req schema.OrderRequest, confirm func() error, bind func(string) error) error {
	if v.halt {
		if err := v.stopAndCheck(ctx, confirm); err != nil {
			v.err = err
			return err
		}
		return risk.ErrKillSwitchEngaged
	}
	if err := confirm(); err != nil {
		return err
	}
	now := time.Now()
	v.sent = append(v.sent, now.Sub(req.Signal.At))
	v.lookup = append(v.lookup, now.Sub(req.Timestamp))
	receipt := terminal(req.ClientOrderID, *req.Price)
	if err := bind(receipt.ExchangeOrderID); err != nil {
		return err
	}
	v.bound = append(v.bound, time.Since(now))
	v.pub.PublishExecReport(ctx, req.Symbol, receipt)
	return nil
}

func (v *flowVenue) call(ctx context.Context, method, path, revision string, input, output any) error {
	var body bytes.Buffer
	if input != nil {
		if err := json.NewEncoder(&body).Encode(input); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, v.server.URL+path, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+v.token)
	req.Header.Set("Content-Type", "application/json")
	if revision != "" {
		req.Header.Set("X-Meltica-Revision", revision)
	}
	res, err := v.server.Client().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", path, res.Status)
	}
	return json.NewDecoder(res.Body).Decode(output)
}

// This only runs with the closed venue. An armed request must fail the
// final check, then a separate review of both versions prepares the next trial.
func (v *flowVenue) stopAndCheck(ctx context.Context, confirm func() error) error {
	var halted, active risk.State
	start := time.Now()
	if err := v.call(ctx, "POST", "/risk/halt", "", map[string]bool{"confirm": true}, &halted); err != nil {
		return err
	}
	if !halted.Halted || halted.Cause != "manual" || halted.Revision == "" {
		return fmt.Errorf("unconfirmed stop")
	}
	v.response = append(v.response, time.Since(start))
	if err := confirm(); !errors.Is(err, risk.ErrKillSwitchEngaged) {
		return fmt.Errorf("expected a halted dispatch, got %v", err)
	}
	v.denied = append(v.denied, time.Since(start))
	j := v.journal
	v.handler = append(v.handler, time.Duration(j.entered.Load()-start.UnixNano()))
	v.latch = append(v.latch, time.Duration(j.saving.Load()-start.UnixNano()))
	v.save = append(v.save, time.Duration(j.saved.Load()-j.saving.Load()))
	var control struct{ Revision string }
	if err := v.call(ctx, "GET", "/control/revision", "", nil, &control); err != nil {
		return err
	}
	input := map[string]any{"confirm": true, "revision": halted.Revision}
	if err := v.call(ctx, "POST", "/risk/resume", control.Revision, input, &active); err != nil {
		return err
	}
	if active.Halted || active.Revision == "" || active.Revision == halted.Revision {
		return fmt.Errorf("unconfirmed resume")
	}
	return nil
}
