package console_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/coachpo/meltica/internal/app/dispatcher"
	"github.com/coachpo/meltica/internal/app/provider"
	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/spot"
	"github.com/coachpo/meltica/internal/infra/adapters"
	"github.com/coachpo/meltica/internal/infra/pool"
)

// Copy only static metadata. The delivered registry cannot construct a
// real trading venue, even when a test edits or imports a provider.
func closedRegistry() *provider.Registry {
	templates, closed := provider.NewRegistry(), provider.NewRegistry()
	adapters.RegisterAll(templates)
	for _, meta := range templates.AdapterMetadataSnapshot() {
		closed.RegisterWithMetadata(meta.Identifier, func(_ context.Context, _ *pool.PoolManager, cfg map[string]any) (provider.Instance, error) {
			f := feed{name: cfg["provider_name"].(string), catalog: fixtureCatalog()}
			if settings, ok := cfg["config"].(map[string]any); ok && meta.Identifier == "okx" && settings["api_key"] != nil {
				return closedReports{feed: f}, nil
			}
			return f, nil
		}, meta)
		switch meta.Identifier {
		case "okx":
			closed.RegisterWallet("okx", []string{"api_key", "api_secret", "passphrase"}, func(map[string]string) funds.Client { return wallet{} })
		case "binance":
			closed.RegisterWallet("binance", []string{"api_key", "api_secret"}, func(map[string]string) funds.Client { return disabledWallet{} })
		}
	}
	return closed
}

type feed struct {
	name    string
	catalog provider.InstrumentCatalog
}

func (f feed) Name() string                          { return f.name }
func (feed) Start(context.Context) error             { return nil }
func (feed) Events() <-chan *schema.Event            { return nil }
func (feed) Errors() <-chan error                    { return nil }
func (feed) SubscribeRoute(dispatcher.Route) error   { return nil }
func (feed) UnsubscribeRoute(dispatcher.Route) error { return nil }
func (f feed) Catalog() provider.InstrumentCatalog   { return f.catalog }

func fixtureCatalog() provider.InstrumentCatalog {
	var result []schema.Instrument
	for _, asset := range []string{"BTC", "ETH"} {
		result = append(result, schema.Instrument{Symbol: asset + "-USDT", Type: schema.InstrumentTypeSpot, BaseCurrency: asset, QuoteCurrency: "USDT", Venue: "FIXTURE", PriceIncrement: "0.1", QuantityIncrement: "0.001"})
	}
	return provider.NewInstrumentCatalog(result)
}

// The closed account can confirm a seeded order. It cannot authorize or
// dispatch an order, even if an instance requests live mode in a test.
type closedReports struct{ feed }

func (closedReports) ExecutionSession() uint64   { return 0 }
func (closedReports) Current(schema.Signal) bool { return false }
func (closedReports) AccountOwner(context.Context) (string, error) {
	return funds.OwnerKey("okx", "1234567"), nil
}
func (closedReports) Identify(context.Context) (spot.Account, error) {
	return spot.Account{}, spot.ErrPrivate
}
func (closedReports) Assess(context.Context, spot.Account, schema.OrderRequest) (spot.Assessment, error) {
	return spot.Assessment{}, spot.ErrPrivate
}
func (closedReports) Dispatch(context.Context, schema.OrderRequest, func() error, func(string) error) error {
	return spot.ErrPrivate
}
func (closedReports) LookupSpot(_ context.Context, row orderstore.Reservation) (schema.ExecReportPayload, error) {
	if row.ClientOrderID != "checked-fixture" {
		return schema.ExecReportPayload{}, spot.ErrUnresolved
	}
	return schema.ExecReportPayload{ExchangeOrderID: "172", ClientOrderID: row.ClientOrderID, Side: schema.TradeSideBuy, OrderType: schema.OrderTypeMarket, Quantity: "1", FilledQuantity: "0", State: schema.ExecReportStateACK, Timestamp: time.Now()}, nil
}

// Binance credential validation is available to the editor. No transfer
// or signed account protocol is implemented by this test connection.
type disabledWallet struct{}

func (disabledWallet) Inspect(context.Context) (funds.Account, error) {
	return funds.Account{}, funds.ErrPermission
}
func (disabledWallet) Available(context.Context, string, string) (funds.Allowance, error) {
	return funds.Allowance{}, funds.ErrPermission
}
func (disabledWallet) Issue(context.Context, funds.Terms) funds.Outcome {
	return funds.Outcome{State: funds.Failed}
}
func (disabledWallet) Lookup(context.Context, funds.Record) (funds.Outcome, error) {
	return funds.Outcome{}, funds.ErrPermission
}

type wallet struct{}

func (wallet) Inspect(context.Context) (funds.Account, error) {
	return funds.Account{UID: "1234567", Profile: funds.Profile{Venue: "okx", Mode: "spot", SpotPermission: funds.Conditional, TransferPermission: funds.Conditional,
		Wallets: []string{funds.Funding, funds.Trading}, Routes: []funds.Route{{From: funds.Funding, To: funds.Trading}, {From: funds.Trading, To: funds.Funding}}}}, nil
}
func (wallet) Available(context.Context, string, string) (funds.Allowance, error) {
	return funds.Allowance{Available: "2.500000000000000001", Basis: "availBal"}, nil
}
func (wallet) Issue(_ context.Context, t funds.Terms) funds.Outcome {
	return funds.Outcome{State: funds.Pending, VenueID: "fixture-" + t.ID}
}
func (wallet) Lookup(_ context.Context, r funds.Record) (funds.Outcome, error) {
	return funds.Outcome{State: funds.Succeeded, VenueID: "fixture-" + r.ID}, nil
}

// Artificial X-Y feed solely for control-plane regression tests. It has
// no transport implementation and cannot be mistaken for public evidence.
type tape struct{}

func (tape) FundingSchedule(context.Context, market.Instrument) (market.FundingSchedule, error) {
	return market.FundingSchedule{}, fmt.Errorf("no funding feed in fixture")
}
func (tape) Families(context.Context, market.Scope) ([]string, error) { return []string{}, nil }
func (tape) Quote(_ context.Context, i market.Instrument) (market.Quote, error) {
	now := time.Now().UnixMilli()
	return market.Quote{Key: i.Key, Time: now, Received: now, Bid: "99", Ask: "101", BidSize: "5", AskSize: "2"}, nil
}
func (tape) Discover(_ context.Context, s market.Scope) ([]market.Instrument, error) {
	if s.Venue != "okx" || s.Segment != "SPOT" && s.Segment != "MARGIN" {
		return nil, fmt.Errorf("fixture supports only OKX SPOT and MARGIN")
	}
	model := "quotes"
	if s.Segment == "SPOT" {
		model = "spot"
	}
	return []market.Instrument{{Scope: s, Key: s.Identity("X-Y"), NativeID: "X-Y", Category: strings.ToLower(s.Segment), Base: "X", Quote: "Y", State: "live", Model: model, Feeds: []string{market.Trades, market.Bars}, Tick: "0.01", Step: "0.01", Minimum: "0.01"}}, nil
}

func (tape) History(_ context.Context, _ market.Instrument, w market.Window, emit func(market.Batch) error) error {
	if w.Feed != market.Bars || w.To-w.From > market.Minute*1440 {
		return fmt.Errorf("fixture requires at most one day of closed bars")
	}
	var rows []market.Point
	for at := w.From; at < w.To; at += market.Minute {
		price := strconv.FormatInt(100+at/market.Minute%10, 10)
		rows = append(rows, market.Point{Time: at, Sequence: at, Price: price, Open: price, High: price, Low: price, Quantity: "4", Received: at + market.Minute, Origin: "fixture"})
	}
	return emit(market.Batch{Series: w.Series, Points: rows, Covered: []market.Span{w.Span}})
}

func (tape) Stream(ctx context.Context, _ market.Instrument, _ string, connected func(), emit func(market.Point) error) error {
	connected()
	timer := time.NewTicker(400 * time.Millisecond)
	defer timer.Stop()
	seq := time.Now().UnixMilli()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case now := <-timer.C:
			seq++
			n := now.UnixMilli()
			if err := emit(market.Point{Time: n, Sequence: seq, Received: n, Quantity: "4", Price: "100", Side: "buy", Origin: "fixture"}); err != nil {
				return err
			}
		}
	}
}
