package spot_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/app/lambda/core"
	"github.com/coachpo/meltica/internal/app/ledger"
	"github.com/coachpo/meltica/internal/app/risk"
	"github.com/coachpo/meltica/internal/app/spending"
	execution "github.com/coachpo/meltica/internal/app/spot"
	"github.com/coachpo/meltica/internal/app/transfer"
	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/outboxstore"
	"github.com/coachpo/meltica/internal/domain/providerstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/spot"
	"github.com/coachpo/meltica/internal/domain/strategystore"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/infra/pool"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestMain(m *testing.M) { os.Exit(testpostgres.Run(m)) }

type venue struct {
	duringLookup                   func()
	onResponse                     func(schema.ExecReportPayload)
	account                        string
	session                        uint64
	stream                         uint64
	before                         func()
	cash                           decimal.Decimal
	valuation                      decimal.Decimal
	report                         schema.ExecReportPayload
	known                          bool
	readOnly                       bool
	reads, writes, issued, lookups int
	onSend                         error
	stale                          bool
}

func (v *venue) ExecutionSession() uint64     { return v.session }
func (v *venue) Current(s schema.Signal) bool { return s.Stream == v.stream }
func (v *venue) AccountOwner(context.Context) (string, error) {
	return funds.OwnerKey("binance", v.account), nil
}
func (v *venue) Identify(ctx context.Context) (spot.Account, error) {
	if v.readOnly {
		return spot.Account{}, spot.ErrAccount
	}
	owner, _ := v.AccountOwner(ctx)
	return spot.Account{Owner: owner, Wallet: funds.Spot}, nil
}
func (v *venue) LookupSpot(context.Context, orderstore.Reservation) (schema.ExecReportPayload, error) {
	v.lookups++
	if v.duringLookup != nil {
		v.duringLookup()
	}
	if !v.known {
		return schema.ExecReportPayload{}, spot.ErrUnresolved
	}
	return v.report, nil
}
func (v *venue) Assess(_ context.Context, _ spot.Account, r schema.OrderRequest) (spot.Assessment, error) {
	v.reads++
	price := v.valuation
	if r.Price != nil {
		price = decimal.RequireFromString(*r.Price)
	}
	now := time.Now()
	if v.stale {
		now = now.Add(-time.Hour)
	}
	return spot.Assessment{Required: price.Mul(decimal.RequireFromString(r.Quantity)), Asset: "USDT", Available: v.cash, Valuation: price, BalanceAt: now, QuoteAt: time.Now()}, nil
}
func (v *venue) Dispatch(_ context.Context, r schema.OrderRequest, confirm func() error, bind func(string) error) error {
	if v.before != nil {
		v.before()
	}
	if err := confirm(); err != nil {
		return err
	}
	v.writes++
	v.report = schema.ExecReportPayload{ExchangeOrderID: fmt.Sprint(41 + v.writes), ClientOrderID: r.ClientOrderID, Side: r.Side, OrderType: r.OrderType, Quantity: r.Quantity, State: schema.ExecReportStateACK, FilledQuantity: "0", Timestamp: time.Now()}
	if r.Price != nil {
		v.report.Price = *r.Price
	}
	if v.onSend != nil {
		return v.onSend
	}
	if v.onResponse != nil {
		v.onResponse(v.report)
	}
	return bind(v.report.ExchangeOrderID)
}

func (v *venue) Inspect(context.Context) (funds.Account, error) {
	return funds.Account{UID: v.account, Profile: funds.Profile{Venue: "binance", Mode: "separate", TransferPermission: funds.Granted, Routes: []funds.Route{{From: "spot", To: "funding"}, {From: "funding", To: "spot"}}}}, nil
}
func (v *venue) Available(context.Context, string, string) (funds.Allowance, error) {
	return funds.Allowance{Available: v.cash.String(), Basis: "free"}, nil
}
func (v *venue) Issue(context.Context, funds.Terms) funds.Outcome {
	v.issued++
	return funds.Outcome{State: funds.Unknown, VenueID: "1234"}
}
func (v *venue) Lookup(context.Context, funds.Record) (funds.Outcome, error) {
	return funds.Outcome{State: funds.Succeeded, VenueID: "1234"}, nil
}

type faultStore struct {
	noReceipt                               bool
	lostInsert                              bool
	noBegin, loseRejection, failedRejection bool
	orderstore.Store
	lose, failRaise, rollback bool
}

func (s *faultStore) WithTransaction(ctx context.Context, fn func(context.Context, orderstore.Tx) error) error {
	if s.noBegin {
		return errors.New("transaction could not begin")
	}
	if s.rollback {
		return s.Store.WithTransaction(ctx, func(ctx context.Context, tx orderstore.Tx) error {
			if err := fn(ctx, tx); err != nil {
				return err
			}
			return errors.New("rolling back")
		})
	}
	if err := s.Store.WithTransaction(ctx, fn); err != nil {
		return err
	}
	if s.lose {
		s.lose = false
		return errors.New("commit acknowledgement lost")
	}
	return nil
}
func (s *faultStore) CreateOrder(ctx context.Context, o orderstore.Order) error {
	if err := s.Store.CreateOrder(ctx, o); err != nil {
		return err
	}
	if s.lostInsert {
		return errors.New("pending insert reply lost")
	}
	return nil
}

func (s *faultStore) UpdateOrder(ctx context.Context, u orderstore.OrderUpdate) error {
	if s.failedRejection {
		return errors.New("compensation not committed")
	}
	if err := s.Store.UpdateOrder(ctx, u); err != nil {
		return err
	}
	if s.loseRejection {
		return errors.New("unknown compensation outcome")
	}
	return nil
}
func (s *faultStore) BindReceipt(ctx context.Context, key orderstore.Key, owner, external string) error {
	if s.noReceipt {
		return errors.New("receipt not saved")
	}
	return s.Store.BindReceipt(ctx, key, owner, external)
}
func (s *faultStore) RaiseReservation(ctx context.Context, id, owner, price string) error {
	if s.failRaise {
		return errors.New("not durable")
	}
	return s.Store.RaiseReservation(ctx, id, owner, price)
}

type fixture struct {
	origin string
	*venue
	db     *pgxpool.Pool
	store  *faultStore
	trades *execution.Coordinator
	funds  *transfer.Service
	pm     *pool.PoolManager
}

func setup(t *testing.T) *fixture {
	t.Helper()
	db := testpostgres.New(t)
	ctx := t.Context()
	for _, p := range []string{"main", "alias"} {
		if err := postgres.NewContextStore(db, context.Context.Err).SaveProvider(ctx, providerstore.Snapshot{Name: p, Adapter: "binance"}); err != nil {
			t.Fatal(err)
		}
	}
	origin := uuid.NewString()
	if err := postgres.NewContextStore(db, context.Context.Err).Save(ctx, strategystore.Snapshot{OriginID: origin, ID: "bot", Strategy: strategystore.Strategy{Identifier: "noop"}}); err != nil {
		t.Fatal(err)
	}
	pm := pool.NewPoolManager()
	if err := pm.RegisterPool("OrderRequest", 4, 4, func() any { return new(schema.OrderRequest) }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := pm.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	v := &venue{account: "121212", session: 2, stream: 1, cash: decimal.NewFromInt(100), valuation: decimal.NewFromInt(60)}
	var trades *execution.Coordinator
	lanes := spending.New(postgres.NewTransferStore(db), func() []string { return trades.Ledger.Risk.PendingIDs() }, func(ctx context.Context) error { return trades.Ledger.Risk.VerifyWriter(ctx) })
	s := &faultStore{Store: postgres.NewOrderStore(db, context.Context.Err)}
	trades = &execution.Coordinator{Accounts: lanes, Ledger: &ledger.Ledger{Risk: risk.NewManager(risk.Limits{OrderBurst: 100, OrderThrottle: 50, MaxNotionalValue: decimal.NewFromInt(100)}), Orders: s}, Resolve: func(string) spot.Venue { return v }}
	wallet := transfer.New(lanes, func(name string) (transfer.Connection, error) {
		return transfer.Connection{Client: v, Binding: name}, nil
	}, func() (func(), error) { return func() {}, nil })
	return &fixture{origin: origin, db: db, venue: v, pm: pm, store: s, trades: trades, funds: wallet}
}
func (f *fixture) submit(t *testing.T, name, price string) error {
	t.Helper()
	m := f.trades.Ledger.Risk
	sig := schema.Signal{Provider: name, At: time.Now(), Feed: schema.EventTypeTrade, Private: f.session, Stream: f.stream, Symbol: "BTC-USDT"}
	m.ObserveMarketPrice(schema.MarketKey{Provider: name, Symbol: sig.Symbol}, decimal.NewFromInt(40), sig)
	cfg := core.Config{OriginID: f.origin, Providers: []string{name}, ProviderSymbols: map[string][]string{name: {sig.Symbol}}}
	bot := core.NewBaseLambda("bot", cfg, nil, f.trades, f.pm, nil, m, f.store)
	if price == "" {
		return bot.SubmitMarketOrder(t.Context(), sig, name, sig.Symbol, schema.TradeSideBuy, "1")
	}
	return bot.SubmitOrder(t.Context(), sig, name, sig.Symbol, schema.TradeSideBuy, "1", &price)
}

func TestUnknownOrderAndTransferBlockOnlyMatchingDebits(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	outbound := funds.Intent{Route: funds.Route{From: funds.Spot, To: funds.Funding}, Provider: "alias", Amount: "20", Asset: "USDT"}
	approve := func(i funds.Intent) funds.Confirmation {
		t.Helper()
		r, err := f.funds.Preview(ctx, i)
		if err != nil {
			t.Fatal(err)
		}
		return funds.Confirmation{Review: r, Confirm: true}
	}
	stale := approve(outbound)
	f.onSend = schema.ErrOrderOutcomeUnknown
	if err := f.submit(t, "main", ""); !errors.Is(err, schema.ErrOrderOutcomeUnknown) || f.writes != 1 {
		t.Fatal(err, f.writes)
	}
	open, err := f.store.OpenOrders(ctx, nil)
	if err != nil || len(open) != 1 || open[0].Price != "60" || open[0].Owner != funds.OwnerKey("binance", f.account) {
		t.Fatal(open, err)
	}
	if _, err := f.funds.Submit(ctx, stale); !errors.Is(err, funds.ErrReserved) || f.issued != 0 {
		t.Fatal("unreviewed debit", err)
	}
	if _, err := f.funds.Preview(ctx, outbound); !errors.Is(err, funds.ErrReserved) {
		t.Fatal(err)
	}
	other := outbound
	other.Asset = "BTC"
	approve(other)
	other = outbound
	other.From, other.To = funds.Funding, funds.Spot
	approve(other)
	f.account = "212121"
	approve(outbound)
	f.account = "121212"
	// A restart must use 60 from the latest executable valuation, not 40
	// from the original market signal.
	restored, err := risk.Open(ctx, f.trades.Ledger.Risk.Limits(), postgres.NewRiskJournal(f.db))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := restored.Close(ctx, true); err != nil {
			t.Error(err)
		}
	}()
	f.trades.Ledger.Risk = restored
	if err := f.trades.Ledger.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.submit(t, "alias", "45"); err == nil || !strings.Contains(err.Error(), "projected notional") || f.writes != 1 {
		t.Fatal("storage lost higher valuation", err)
	}
	if err := f.submit(t, "alias", "40"); !errors.Is(err, spot.ErrUnresolved) || f.writes != 1 || f.reads != 1 {
		t.Fatal("unverified account reused", err)
	}
	f.known = true
	f.report.ClientOrderID = "different"
	result, err := f.trades.Reconcile(ctx, "alias", f.venue)
	if err != nil || result.Unresolved != 1 || len(result.Orders) != 1 {
		t.Fatal(result, err)
	}
	f.report.ClientOrderID = open[0].ClientOrderID
	result, err = f.trades.Reconcile(ctx, "main", f.venue)
	if err != nil || result.Unresolved != 0 || result.Orders[0].State != "ACK" {
		t.Fatal(result, err)
	}
	if err := f.store.UpdateOrder(ctx, orderstore.OrderUpdate{ID: uuid.MustParse(open[0].ClientOrderID).String(), State: "REJECTED", OnlyPending: true}); err == nil {
		t.Fatal("overwrote a confirmed order")
	}
	f.cash = decimal.NewFromInt(40)
	next := approve(outbound)
	competing := approve(outbound)
	rec, err := f.funds.Submit(ctx, next)
	if err != nil || f.issued != 1 || rec.State != funds.Unknown {
		t.Fatal(rec, err)
	}
	if replay, err := f.funds.Submit(ctx, next); err != nil || replay.ID != rec.ID || f.issued != 1 {
		t.Fatal("replayed funds write", err)
	}
	if _, err := f.funds.Submit(ctx, competing); !errors.Is(err, funds.ErrReserved) || f.issued != 1 {
		t.Fatal("competing transfer", err)
	}
	approve(other)
	if err := f.submit(t, "alias", "40"); !errors.Is(err, spot.ErrDebit) || f.writes != 1 {
		t.Fatal("pending transfer reused", err)
	}
	if final, err := f.funds.Check(ctx, rec.ID, "exchange"); err != nil || !final.Terminal() {
		t.Fatal(final, err)
	}
	approve(outbound)
	f.onSend = nil
	if err := f.submit(t, "alias", "40"); err != nil || f.writes != 2 {
		t.Fatal("held amount counted a second time", err)
	}
}

func TestHaltedReconciliationRecoversLostFinalCommitWithoutRetry(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	if err := f.submit(t, "main", "10"); err != nil {
		t.Fatal(err)
	}
	f.known, f.readOnly, f.store.lose = true, true, true
	f.report.State, f.report.FilledQuantity, f.report.AvgFillPrice = schema.ExecReportStateFILLED, "1", "10"
	if _, err := f.trades.Ledger.Risk.HaltOrders(); err != nil {
		t.Fatal(err)
	}
	r, err := f.trades.Reconcile(ctx, "alias", f.venue)
	if err != nil || r.Unresolved != 1 || len(f.trades.Ledger.Risk.PendingIDs()) != 1 {
		t.Fatal("lost commit not blocked", r, err)
	}
	r, err = f.trades.Reconcile(ctx, "main", f.venue)
	if err != nil || len(r.Orders) != 1 || r.Orders[0].State != "FILLED" || r.Unresolved != 0 || f.writes != 1 || f.lookups != 1 {
		t.Fatal("missing recovery", r, err)
	}
	fills, err := f.store.ListExecutions(ctx, orderstore.ExecutionQuery{StrategyInstance: "bot"})
	if err != nil || len(fills) != 1 || fills[0].Quantity != "1" {
		t.Fatal(fills, err)
	}
	_, state := f.trades.Ledger.Risk.Snapshot()
	if !state.Halted {
		t.Fatal("reconciliation resumed trading")
	}
	if _, err := f.trades.Ledger.Risk.ResumeOrders(state.Revision); err != nil {
		t.Fatal(err)
	}
}

func TestRecheckInsideAdapterAndNumericPersistence(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	m := f.trades.Ledger.Risk
	for _, b := range []string{"stream", "private", "halt", "policy", "valuation", "funds", "unverified", "price", "balance"} {
		f.stream, f.session = 1, 2
		f.store.failRaise = b == "valuation"
		f.stale = b == "balance"
		f.readOnly = b == "unverified"
		f.cash = decimal.NewFromInt(100)
		limits := m.Limits()
		limits.PreTrade.MaxBalanceAge = time.Minute
		limits.PriceBandPercent = 1
		m.UpdateLimits(limits)
		if b == "funds" {
			f.cash = decimal.RequireFromString("39.999999999999999999")
		}
		f.before = func() {
			switch b {
			case "stream":
				f.stream = 3
			case "private":
				f.session = 4
			case "halt":
				s, _ := m.HaltOrders()
				_, _ = m.ResumeOrders(s.Revision)
			case "policy":
				limits.MaxConcurrentOrders++
				m.UpdateLimits(limits)
			case "price":
				m.ObserveMarketPrice(schema.MarketKey{Provider: "main", Symbol: "BTC-USDT"}, decimal.NewFromInt(70), schema.Signal{At: time.Now()})
			}
		}
		px := "40"
		if b == "valuation" {
			px = ""
		}
		if err := f.submit(t, "main", px); err == nil || f.writes != 0 {
			t.Fatalf("%s leaked a write: %v", b, err)
		}
		if rows, err := f.store.OpenOrders(ctx, nil); err != nil || len(rows) != 0 {
			t.Fatal("local rejection still open", b, rows, err)
		}
	}
	tiny := "0.00000000000000001"
	id := uuid.New()
	rec := orderstore.Order{OriginID: f.origin, ID: id.String(), ClientOrderID: fmt.Sprintf("%x", id[:]), Provider: "main", StrategyInstance: "bot", Symbol: "Q-R", Quantity: tiny, Price: &tiny, Type: "Limit", Side: "Buy", State: "PENDING"}
	if err := f.store.CreateOrder(ctx, rec); err != nil {
		t.Fatal(err)
	}
	rows, err := f.store.OpenOrders(ctx, nil)
	if err != nil || len(rows) != 1 || rows[0].Price != tiny || rows[0].Quantity != tiny {
		t.Fatal("lost precision", rows, err)
	}
}

func TestUnconfirmedFillAfterAckGuardsBothOrdersAndMatchingTransfers(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	if err := f.submit(t, "main", "40"); err != nil {
		t.Fatal(err)
	}
	f.known = true
	check := func(expected int) {
		t.Helper()
		rows, err := f.trades.Reconcile(ctx, "alias", f.venue)
		if err != nil || len(rows.Orders) != 1 || rows.Unresolved != expected {
			t.Fatal(rows, err)
		}
	}
	check(0)
	intent := funds.Intent{Route: funds.Route{From: funds.Spot, To: funds.Funding}, Provider: "alias", Amount: "1", Asset: "USDT"}
	allowed, err := f.funds.Preview(ctx, intent)
	if err != nil {
		t.Fatal(err)
	}
	f.report.State, f.report.FilledQuantity, f.report.AvgFillPrice = schema.ExecReportStatePARTIAL, "0.5", "40"
	f.store.rollback = true
	check(1)
	f.store.rollback = false
	f.report.State, f.report.FilledQuantity, f.report.AvgFillPrice = schema.ExecReportStateCANCELLED, "0", ""
	check(1)
	if _, err := f.funds.Submit(ctx, funds.Confirmation{Review: allowed, Confirm: true}); !errors.Is(err, funds.ErrReserved) || f.issued != 0 {
		t.Fatal("unconfirmed projection funded another debit", err)
	}
	other := intent
	other.Asset = "BTC"
	if _, err := f.funds.Preview(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := f.submit(t, "main", "40"); !errors.Is(err, risk.ErrProjectionPending) || f.writes != 1 {
		t.Fatal(err)
	}
	f.report.FilledQuantity, f.report.AvgFillPrice = "0.5", "40"
	check(0)
	if _, err := f.funds.Preview(ctx, intent); err != nil {
		t.Fatal(err)
	}
	fills, err := f.store.ListExecutions(ctx, orderstore.ExecutionQuery{StrategyInstance: "bot"})
	if err != nil || len(fills) != 1 || fills[0].Quantity != "0.5" {
		t.Fatal("unconfirmed fill lost", err, fills)
	}
}

func TestUnconfirmedLookupPersistsWhenTransactionCannotStart(t *testing.T) {
	ctx := t.Context()
	f := setup(t)
	limits := f.trades.Ledger.Risk.Limits()
	open := func() {
		m, err := risk.Open(ctx, limits, postgres.NewRiskJournal(f.db))
		if err != nil {
			t.Fatal(err)
		}
		f.trades.Ledger.Risk = m
		if err := f.trades.Ledger.Restore(ctx); err != nil {
			t.Fatal(err)
		}
	}
	open()
	if err := f.submit(t, "main", "40"); err != nil {
		t.Fatal(err)
	}
	f.known = true
	read := func(issues int) {
		t.Helper()
		rows, err := f.trades.Reconcile(ctx, "alias", f.venue)
		if err != nil || len(rows.Orders) != 1 || rows.Unresolved != issues {
			t.Fatal(err, rows)
		}
	}
	read(0)
	f.report.State, f.report.FilledQuantity, f.report.AvgFillPrice = schema.ExecReportStatePARTIAL, "0.5", "40"
	f.store.noBegin = true
	read(1)
	if err := f.trades.Ledger.Risk.Close(ctx, true); err != nil {
		t.Fatal(err)
	}
	f.store.noBegin = false
	open()
	m := f.trades.Ledger.Risk
	if _, s := m.Snapshot(); s.PendingProjections != 1 || s.Cause != "interrupted" {
		t.Fatal("lost hold on restart", s)
	}
	intent := funds.Intent{Route: funds.Route{From: funds.Spot, To: funds.Funding}, Provider: "alias", Amount: "1", Asset: "USDT"}
	if _, err := f.funds.Preview(ctx, intent); !errors.Is(err, funds.ErrReserved) {
		t.Fatal("reused held balance", err)
	}
	f.report.State, f.report.FilledQuantity, f.report.AvgFillPrice = schema.ExecReportStateACK, "0", ""
	read(1)
	f.report.State = schema.ExecReportStateCANCELLED
	read(1)
	f.report.FilledQuantity, f.report.AvgFillPrice = "0.5", "40"
	read(0)
	if _, s := m.Snapshot(); s.PendingProjections != 0 || s.Reservations != 0 || !s.Halted {
		t.Fatal(s)
	}
	if _, err := f.funds.Preview(ctx, intent); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(ctx, true); err != nil {
		t.Fatal(err)
	}
}

func TestLostLocalRejectionCommitAndStaleRESTSnapshot(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	m := f.trades.Ledger.Risk
	limits := m.Limits()
	limits.KillSwitchEnabled = true
	limits.MaxRiskBreaches = 1
	m.UpdateLimits(limits)
	f.store.loseRejection = true
	f.before = func() { f.stream++ }
	if err := f.submit(t, "main", "40"); err == nil || f.writes != 0 {
		t.Fatal(err)
	}
	if len(m.PendingIDs()) != 1 {
		t.Fatal("no recovery for local rejection")
	}
	r, err := f.trades.Reconcile(ctx, "alias", f.venue)
	if err != nil || r.Unresolved != 0 || len(r.Orders) != 1 || r.Orders[0].State != "REJECTED" {
		t.Fatal(r, err)
	}
	if _, s := m.Snapshot(); s.Halted || s.BreachCount != 0 || s.Reservations != 0 {
		t.Fatal(s)
	}
	f.before = nil
	if err := f.submit(t, "main", "40"); err != nil {
		t.Fatal(err)
	}
	original := f.report
	filled := original
	filled.State, filled.FilledQuantity, filled.AvgFillPrice = schema.ExecReportStateFILLED, "1", "40"
	key := orderstore.Key{ClientOrderID: original.ClientOrderID, Provider: "main", Symbol: "BTC-USDT"}
	if state, err := f.trades.Ledger.BeginLookup(key).Confirm(ctx, filled); err != nil || state != "FILLED" {
		t.Fatal(state, err)
	}
	if state, err := f.trades.Ledger.BeginLookup(key).Confirm(ctx, original); err != nil || state != "FILLED" {
		t.Fatal("older observation masked final state", state, err)
	}
}

func TestUnsentCompensationSurvivesRestartWithoutVenueWrite(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	start := func() {
		m, err := risk.Open(ctx, f.trades.Ledger.Risk.Limits(), postgres.NewRiskJournal(f.db))
		if err != nil {
			t.Fatal(err)
		}
		f.trades.Ledger.Risk = m
		if err := f.trades.Ledger.Restore(ctx); err != nil {
			t.Fatal(err)
		}
	}
	start()
	f.store.failedRejection = true
	f.before = func() { f.stream++ }
	if err := f.submit(t, "main", "40"); err == nil || f.writes != 0 {
		t.Fatal(err)
	}
	if err := f.trades.Ledger.Risk.Close(ctx, true); err != nil {
		t.Fatal(err)
	}
	start()
	f.store.failedRejection = false
	result, err := f.trades.Reconcile(ctx, "alias", f.venue)
	if err != nil || len(result.Orders) != 1 || result.Orders[0].State != "REJECTED" || result.Unresolved != 0 || f.writes != 0 || f.lookups != 0 {
		t.Fatal(result, err)
	}
	if _, s := f.trades.Ledger.Risk.Snapshot(); s.PendingProjections != 0 || s.Reservations != 0 || !s.Halted || s.BreachCount != 0 {
		t.Fatal(s)
	}
	if err := f.trades.Ledger.Risk.Close(ctx, true); err != nil {
		t.Fatal(err)
	}
}

func TestUncleanSessionProtectsPreviouslyAcknowledgedDebitAndLateReport(t *testing.T) {
	for _, ack := range []bool{false, true} {
		t.Run(fmt.Sprintf("projectedBeforeRestart=%t", ack), func(t *testing.T) { verifyInterruptedSession(t, ack) })
	}
}

func verifyInterruptedSession(t *testing.T, ack bool) {
	f := setup(t)
	ctx := t.Context()
	start := func() {
		m, err := risk.Open(ctx, f.trades.Ledger.Risk.Limits(), postgres.NewRiskJournal(f.db))
		if err != nil {
			t.Fatal(err)
		}
		f.trades.Ledger.Risk = m
		if err := f.trades.Ledger.Restore(ctx); err != nil {
			t.Fatal(err)
		}
	}
	start()
	if err := f.submit(t, "main", "40"); err != nil {
		t.Fatal(err)
	}
	f.known = true
	read := func(expected int) {
		t.Helper()
		rows, err := f.trades.Reconcile(ctx, "main", f.venue)
		if err != nil || len(rows.Orders) != 1 || rows.Unresolved != expected {
			t.Fatal(rows, err)
		}
	}
	if ack {
		read(0)
	}
	if err := f.trades.Ledger.Risk.Close(ctx, false); err != nil {
		t.Fatal(err)
	}
	start()
	debit := funds.Intent{Route: funds.Route{From: funds.Spot, To: funds.Funding}, Provider: "alias", Amount: "1", Asset: "USDT"}
	if _, err := f.funds.Preview(ctx, debit); !errors.Is(err, funds.ErrReserved) {
		t.Fatal("dirty restart restored old ACK as spendable", err)
	}
	if err := f.trades.Ledger.Apply(ctx, &schema.Event{Replayed: true, Type: schema.EventTypeExecReport, Provider: "main", Symbol: "BTC-USDT", Payload: f.report}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.funds.Preview(ctx, debit); !errors.Is(err, funds.ErrReserved) {
		t.Fatal("replayed ACK bypassed lookup", err)
	}
	read(0)
	if _, err := f.funds.Preview(ctx, debit); err != nil {
		t.Fatal(err)
	}
	receipt := f.report
	receipt.State, receipt.FilledQuantity, receipt.AvgFillPrice = schema.ExecReportStatePARTIAL, "0.5", "40"
	f.store.noBegin = true
	if err := f.trades.Ledger.Apply(ctx, &schema.Event{Type: schema.EventTypeExecReport, Provider: "main", Symbol: "BTC-USDT", Payload: receipt}); err == nil {
		t.Fatal("suppressed failure")
	}
	f.store.noBegin = false
	read(1)
	f.report.State = schema.ExecReportStateCANCELLED
	read(1)
	f.report.FilledQuantity, f.report.AvgFillPrice = "0.5", "40"
	read(0)
	if err := f.trades.Ledger.Risk.Close(ctx, true); err != nil {
		t.Fatal(err)
	}
}

func TestInitialInsertLostReplyIsRecoverableAfterRetirement(t *testing.T) {
	for _, lose := range []bool{false, true} {
		t.Run(fmt.Sprintf("lostCompensation=%t", lose), func(t *testing.T) { verifyRetiredInsert(t, lose) })
	}
}

func verifyRetiredInsert(t *testing.T, lose bool) {
	f := setup(t)
	ctx := t.Context()
	f.store.lostInsert = true
	if err := f.submit(t, "main", "40"); err == nil || f.writes != 0 {
		t.Fatal(err, f.writes)
	}
	if err := postgres.NewContextStore(f.db, context.Context.Err).Delete(ctx, "bot"); err != nil {
		t.Fatal(err)
	}
	if err := f.trades.Ledger.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	if lose {
		f.store.lose = true
		first, err := f.trades.Reconcile(ctx, "alias", f.venue)
		if err != nil || first.Unresolved != 1 || f.lookups != 0 || f.writes != 0 {
			t.Fatal(first, err)
		}
		if _, s := f.trades.Ledger.Risk.Snapshot(); s.Reservations != 1 || s.PendingProjections != 1 {
			t.Fatal(s)
		}
	}
	result, err := f.trades.Reconcile(ctx, "alias", f.venue)
	if err != nil || len(result.Orders) != 1 || result.Orders[0].State != "REJECTED" || result.Unresolved != 0 || f.lookups != 0 || f.writes != 0 {
		t.Fatal(result, err)
	}
	if _, s := f.trades.Ledger.Risk.Snapshot(); s.Reservations != 0 || s.BreachCount != 0 {
		t.Fatal(s)
	}
}

func TestSpotReceiptBindsExchangeIdentityBeforeFirstReport(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	if err := f.submit(t, "main", "40"); err != nil {
		t.Fatal(err)
	}
	open, err := f.store.OpenOrders(ctx, nil)
	if err != nil || len(open) != 1 || open[0].State != "PENDING" || open[0].ExternalReference != "42" {
		t.Errorf("receipt identity missing or marked filled: %+v %v", open, err)
	}
	if _, s := f.trades.Ledger.Risk.Snapshot(); s.Unconfirmed != 1 {
		t.Fatal("receipt promoted to an account acknowledgement", s)
	}
	wrong := f.report
	wrong.ExchangeOrderID, wrong.State = "43", schema.ExecReportStateCANCELLED
	evt := &schema.Event{Type: schema.EventTypeExecReport, Provider: "main", Symbol: "BTC-USDT", Payload: wrong}
	if err := f.trades.Ledger.Apply(ctx, evt); err == nil || evt.ConsumerID != "" {
		t.Fatal("wrong terminal released the original reservation")
	}
	if _, s := f.trades.Ledger.Risk.Snapshot(); s.Reservations != 1 || s.PendingProjections != 1 {
		t.Fatal(s)
	}
	f.known = true
	if status, err := f.trades.Reconcile(ctx, "main", f.venue); err != nil || len(status.Orders) != 1 || status.Unresolved != 0 || status.Orders[0].State != "ACK" || f.writes != 1 {
		t.Fatal(status, err)
	}
}

func TestSpotReceiptSurvivesFailedBindingAndRestart(t *testing.T) {
	ctx := t.Context()
	f := setup(t)
	l := f.trades.Ledger
	start := func() {
		gate, err := risk.Open(ctx, l.Risk.Limits(), postgres.NewRiskJournal(f.db))
		if err != nil {
			t.Fatal(err)
		}
		l.Risk = gate
		if err := l.Restore(ctx); err != nil {
			t.Fatal(err)
		}
	}
	start()
	f.store.noReceipt = true
	if err := f.submit(t, "main", "40"); !errors.Is(err, schema.ErrOrderOutcomeUnknown) || f.writes != 1 {
		t.Fatalf("incorrect submission outcome %v (%d writes)", err, f.writes)
	}
	if err := l.Risk.Close(ctx, true); err != nil {
		t.Fatal(err)
	}
	start()
	defer func() {
		if err := l.Risk.Close(ctx, true); err != nil {
			t.Error(err)
		}
	}()
	f.known = true
	original := f.report
	f.report.ExchangeOrderID, f.report.State = "43", schema.ExecReportStateCANCELLED
	evt := &schema.Event{Type: schema.EventTypeExecReport, Provider: "main", Symbol: "BTC-USDT", Payload: f.report}
	if err := l.Apply(ctx, evt); err == nil || evt.ConsumerID != "" {
		t.Fatal("wrong ID released reserved amount")
	}
	if r, err := f.trades.Reconcile(ctx, "main", f.venue); err != nil || r.Unresolved != 1 {
		t.Fatal("wrong REST lookup", r, err)
	}
	if _, s := l.Risk.Snapshot(); s.PendingProjections != 1 || s.Reservations != 1 {
		t.Fatal("lost hold", s)
	}
	f.report = original
	if r, err := f.trades.Reconcile(ctx, "main", f.venue); err != nil || r.Unresolved != 0 || f.writes != 1 {
		t.Fatal("lookup failed or order resubmitted", r, err)
	}
	open, err := f.store.OpenOrders(ctx, nil)
	if err != nil || len(open) != 1 || open[0].ExternalReference != "42" || open[0].State != "ACK" {
		t.Fatal("receipt not repaired", open, err)
	}
}

func TestSpotEarlyFillOutlivesDispatcherTimeout(t *testing.T) {
	f := setup(t)
	l := f.trades.Ledger
	ctx := t.Context()
	f.onResponse = func(report schema.ExecReportPayload) {
		early, cancel := context.WithCancel(ctx)
		cancel()
		report.State, report.FilledQuantity, report.AvgFillPrice = schema.ExecReportStatePARTIAL, "0.25", "30"
		if err := l.Apply(early, &schema.Event{Type: schema.EventTypeExecReport, Provider: "main", Symbol: "BTC-USDT", Payload: report}); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		report.State, report.FilledQuantity, report.AvgFillPrice = schema.ExecReportStatePARTIAL, "0.5", "40"
		err := l.Apply(early, &schema.Event{Type: schema.EventTypeExecReport, Provider: "main", Symbol: "BTC-USDT", Payload: report})
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	if err := f.submit(t, "main", "40"); err != nil {
		t.Fatal(err)
	}
	f.known = true
	f.report.State = schema.ExecReportStateCANCELLED
	for _, pair := range [][2]string{{"0", ""}, {"0.5", "10"}} {
		f.report.FilledQuantity, f.report.AvgFillPrice = pair[0], pair[1]
		if r, err := f.trades.Reconcile(ctx, "main", f.venue); err != nil || r.Unresolved != 1 {
			t.Fatal("unobserved fill released", pair, r, err)
		}
	}
	if _, s := l.Risk.Snapshot(); s.PendingProjections != 1 || s.Reservations != 1 {
		t.Fatal("lost early hold", s)
	}
	bad := f.report
	bad.State, bad.FilledQuantity, bad.AvgFillPrice = schema.ExecReportStateFILLED, "1", "30"
	bad.Matches = []schema.MatchedFill{{Price: "30", Quantity: "0.5", TradeID: "1"}, {Price: "30", Quantity: "0.5", TradeID: "2"}}
	conflict := &schema.Event{Type: schema.EventTypeExecReport, Provider: "main", Symbol: "BTC-USDT", Payload: bad}
	if err := l.Apply(ctx, conflict); err == nil || conflict.ConsumerID != "" {
		t.Fatal("contradictory prefix replaced the pending fill")
	}
	bad.Matches = []schema.MatchedFill{{Price: "40", Quantity: "0.5", TradeID: "1"}, {Price: "40", Quantity: "0.5", TradeID: "2"}}
	bad.AvgFillPrice = "40"
	conflict.Payload = bad
	if err := l.Apply(ctx, conflict); err == nil || conflict.ConsumerID != "" {
		t.Fatal("missing earlier pending boundary")
	}
	f.report.FilledQuantity, f.report.AvgFillPrice = "0.5", "40"
	if r, err := f.trades.Reconcile(ctx, "main", f.venue); err != nil || r.Unresolved != 0 || f.writes != 1 {
		t.Fatal("matching cancel not processed", r, err)
	}
	fills, err := f.store.ListExecutions(ctx, orderstore.ExecutionQuery{StrategyInstance: "bot"})
	if err != nil || len(fills) != 1 || fills[0].Quantity != "0.5" || fills[0].Price != "40" {
		t.Fatal("missing verified partial", fills, err)
	}
}

func TestSpotConflictingPricesCannotReplaceEstablishedFill(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	l := f.trades.Ledger
	if err := f.submit(t, "main", "40"); err != nil {
		t.Fatal(err)
	}
	apply := func(r schema.ExecReportPayload) error {
		return l.Apply(ctx, &schema.Event{Type: schema.EventTypeExecReport, Provider: "main", Symbol: "BTC-USDT", Payload: r})
	}
	f.report.State, f.report.FilledQuantity, f.report.AvgFillPrice = schema.ExecReportStatePARTIAL, "0.5", "40"
	f.store.lose = true
	if err := apply(f.report); err == nil {
		t.Fatal("did not lose commit reply")
	}
	full := f.report
	full.State, full.FilledQuantity, full.AvgFillPrice = schema.ExecReportStateFILLED, "1", "10"
	full.Matches = []schema.MatchedFill{{Price: "10", Quantity: "0.5", TradeID: "1"}, {Price: "10", Quantity: "0.5", TradeID: "2"}}
	if err := apply(full); err == nil {
		t.Fatal("contradictory total value accepted")
	}
	bad := f.report
	bad.State, bad.AvgFillPrice = schema.ExecReportStateCANCELLED, "10"
	if err := apply(bad); err == nil {
		t.Fatal("rewrote committed average")
	}
	f.known = true
	if r, err := f.trades.Reconcile(ctx, "main", f.venue); err != nil || r.Unresolved != 0 || len(r.Orders) != 1 || r.Orders[0].State != "PARTIAL" {
		t.Fatal("incorrect terminal blocked original lookup", r, err)
	}
	open, err := f.store.OpenOrders(ctx, nil)
	if err != nil || len(open) != 1 || open[0].Filled != "0.5" || open[0].Average != "40" {
		t.Fatal(open, err)
	}
}

func (f *fixture) project(ctx context.Context, r schema.ExecReportPayload) error {
	return f.trades.Ledger.Apply(ctx, &schema.Event{Type: schema.EventTypeExecReport, Provider: "main", Symbol: "BTC-USDT", Payload: r})
}

func TestAccountVenueIdentityCannotBeReusedAcrossClientIDs(t *testing.T) {
	for _, offline := range []bool{false, true} {
		t.Run(fmt.Sprintf("projection-offline=%t", offline), func(t *testing.T) { checkVenueIdentity(t, offline) })
	}
}

func checkVenueIdentity(t *testing.T, offline bool) {
	f := setup(t)
	ctx := t.Context()
	l := f.trades.Ledger
	restart := func() {
		gate, err := risk.Open(ctx, l.Risk.Limits(), postgres.NewRiskJournal(f.db))
		if err != nil {
			t.Fatal(err)
		}
		l.Risk = gate
		if err := l.Restore(ctx); err != nil {
			t.Fatal(err)
		}
	}
	restart()
	defer func() {
		if err := l.Risk.Close(ctx, true); err != nil {
			t.Error(err)
		}
	}()
	if err := f.submit(t, "main", "40"); err != nil {
		t.Fatal(err)
	}
	f.known = true
	original := f.report
	f.onSend = schema.ErrOrderOutcomeUnknown
	if err := f.submit(t, "alias", "40"); !errors.Is(err, schema.ErrOrderOutcomeUnknown) {
		t.Fatal(err)
	}
	falseCancel := f.report
	falseCancel.ExchangeOrderID = original.ExchangeOrderID
	falseCancel.State = schema.ExecReportStateCANCELLED
	event := &schema.Event{Type: schema.EventTypeExecReport, Provider: "alias", Symbol: "BTC-USDT", Payload: falseCancel}
	if offline {
		f.store.noBegin = true
		if err := l.Apply(ctx, event); err == nil {
			t.Fatal("BEGIN failure hidden")
		}
		f.store.noBegin = false
		if err := l.Risk.Close(ctx, true); err != nil {
			t.Fatal(err)
		}
		restart()
	}
	if err := f.trades.Ledger.Apply(ctx, event); !errors.Is(err, outboxstore.ErrQuarantine) || event.ConsumerID != "" {
		t.Fatal("reused external identity", err)
	}
	rows, err := f.store.OpenOrders(ctx, nil)
	if err != nil || len(rows) != 2 || rows[0].ExternalReference != "42" || rows[1].ExternalReference != "" {
		t.Fatal("crossed account history", rows, err)
	}
	if _, s := f.trades.Ledger.Risk.Snapshot(); s.Reservations != 2 || (!offline && s.PendingProjections != 1) || (offline && s.PendingProjections != 2) {
		t.Fatal("lost unknown debit", s)
	}
	event.Payload = f.report
	if err := f.trades.Ledger.Apply(ctx, event); err != nil {
		t.Fatal(err)
	}
	rows, err = f.store.OpenOrders(ctx, nil)
	if err != nil || len(rows) != 2 || rows[0].ExternalReference != "42" || rows[1].ExternalReference != "43" {
		t.Fatalf("incorrect ownership: %+v %v", rows, err)
	}
}

func TestFailedFullReceiptProtectsAllTradeBoundaries(t *testing.T) {
	f := setup(t)
	if err := f.submit(t, "main", "40"); err != nil {
		t.Fatal(err)
	}
	full := f.report
	full.State, full.FilledQuantity, full.AvgFillPrice = schema.ExecReportStateFILLED, "1", "30"
	full.Matches = []schema.MatchedFill{{Price: "20", Quantity: "0.5", TradeID: "1"}, {Price: "40", Quantity: "0.5", TradeID: "2"}}
	f.store.rollback = true
	if err := f.project(t.Context(), full); err == nil {
		t.Fatal("rollback lost")
	}
	f.store.rollback = false
	altered := full
	altered.Matches = []schema.MatchedFill{{Price: "30", Quantity: "0.5", TradeID: "1"}, {Price: "30", Quantity: "0.5", TradeID: "2"}}
	if err := f.project(t.Context(), altered); !errors.Is(err, outboxstore.ErrQuarantine) {
		t.Fatal("averages hid contradictory fills", err)
	}
	if _, s := f.trades.Ledger.Risk.Snapshot(); s.Reservations != 1 || s.PendingProjections != 1 {
		t.Fatal(s)
	}
	if err := f.project(t.Context(), full); err != nil {
		t.Fatal(err)
	}
	rows, err := f.store.ListExecutions(t.Context(), orderstore.ExecutionQuery{StrategyInstance: "bot"})
	if err != nil || len(rows) != 2 || rows[0].Price != "40" || rows[1].Price != "20" {
		t.Fatal(rows, err)
	}
}

func TestLookupCannotClearANewerConflict(t *testing.T) {
	f := setup(t)
	if err := f.submit(t, "main", "40"); err != nil {
		t.Fatal(err)
	}
	f.known = true
	read := func(expected int) {
		t.Helper()
		r, err := f.trades.Reconcile(t.Context(), "main", f.venue)
		if err != nil || r.Unresolved != expected || len(r.Orders) != 1 {
			t.Fatal("lookup", r, err)
		}
	}
	read(0)
	f.duringLookup = func() {
		bad := f.report
		bad.State, bad.ExchangeOrderID = schema.ExecReportStateCANCELLED, "43"
		if err := f.project(t.Context(), bad); !errors.Is(err, outboxstore.ErrQuarantine) {
			t.Fatal("bad identity", err)
		}
	}
	read(1)
	read(1)
	intent := funds.Intent{Route: funds.Route{From: funds.Spot, To: funds.Funding}, Provider: "alias", Amount: "1", Asset: "USDT"}
	if _, err := f.funds.Preview(t.Context(), intent); !errors.Is(err, funds.ErrReserved) {
		t.Fatal("stale lookup released debit", err)
	}
	f.duringLookup = nil
	read(0)
	if _, err := f.funds.Preview(t.Context(), intent); err != nil {
		t.Fatal(err)
	}
}

func TestProjectionFailureCannotRewriteKnownPrices(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprintf("prior-committed=%v", committed), func(t *testing.T) {
			f := setup(t)
			if err := f.submit(t, "main", "40"); err != nil {
				t.Fatal(err)
			}
			r := f.report
			r.State, r.FilledQuantity, r.AvgFillPrice = schema.ExecReportStatePARTIAL, "0.5", "10"
			f.store.rollback = !committed
			if err := f.project(t.Context(), r); (err == nil) != committed {
				t.Fatal(err)
			}
			f.store.rollback = false
			bad := r
			if !committed {
				bad.FilledQuantity = "0.25"
			}
			bad.AvgFillPrice = "30"
			f.store.noBegin = committed
			if err := f.project(t.Context(), bad); err == nil {
				t.Fatal("backwards cumulative value was persisted")
			}
			f.store.noBegin = false
			f.report, f.known = r, true
			f.report.State = schema.ExecReportStateCANCELLED
			result, err := f.trades.Reconcile(t.Context(), "main", f.venue)
			if err != nil || result.Unresolved != 0 || len(result.Orders) != 1 || result.Orders[0].State != "CANCELLED" {
				t.Fatal("failed to restore valid fill", result, err)
			}
		})
	}
}

func TestUnboundFillWaitsForProofAndReplaysFeesOnce(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	f.onSend = schema.ErrOrderOutcomeUnknown
	if err := f.submit(t, "main", "40"); !errors.Is(err, schema.ErrOrderOutcomeUnknown) {
		t.Fatal(err)
	}
	f.store.noBegin = true
	if err := f.project(ctx, f.report); err == nil {
		t.Fatal("BEGIN failure hidden")
	}
	f.store.noBegin = false
	receipt := f.report
	receipt.State, receipt.FilledQuantity, receipt.AvgFillPrice = schema.ExecReportStateFILLED, "1", "40"
	receipt.CommissionAmount, receipt.CommissionAsset, receipt.LastQuantity = "0.01", "USDT", "1"
	if err := f.project(ctx, receipt); !errors.Is(err, ledger.ErrAwaitingIdentity) || errors.Is(err, outboxstore.ErrQuarantine) {
		t.Fatal("a valid unbound fill must remain replayable", err)
	}
	f.known = true
	if r, err := f.trades.Reconcile(ctx, "main", f.venue); err != nil || r.Unresolved != 1 {
		t.Fatal("older ACK cleared a pending fill", r, err)
	}
	if _, s := f.trades.Ledger.Risk.Snapshot(); s.PendingProjections != 1 || s.Reservations != 1 {
		t.Fatal("lost hold", s)
	}
	f.report.State, f.report.FilledQuantity, f.report.AvgFillPrice = receipt.State, receipt.FilledQuantity, receipt.AvgFillPrice
	if r, err := f.trades.Reconcile(ctx, "main", f.venue); err != nil || r.Unresolved != 0 || len(r.Orders) != 1 || r.Orders[0].State != "FILLED" {
		t.Fatal("failed authorized lookup", r, err)
	}
	for range 2 {
		event := &schema.Event{Type: schema.EventTypeExecReport, Provider: "main", Symbol: "BTC-USDT", Payload: receipt, Replayed: true}
		if err := f.trades.Ledger.Apply(ctx, event); err != nil || event.ConsumerID != "" {
			t.Fatal("late fee replayed a trade", err)
		}
	}
	rows, err := f.store.ListExecutions(ctx, orderstore.ExecutionQuery{StrategyInstance: "bot"})
	if err != nil || len(rows) != 1 || rows[0].Quantity != "1" || rows[0].Fee == nil || *rows[0].Fee != "0.01" || rows[0].FeeAsset == nil || *rows[0].FeeAsset != "USDT" || f.writes != 1 {
		t.Fatal("missing or duplicate fee", rows, err)
	}
}

func TestInvalidCommissionAndLastQuantityNeverRetryOrSettle(t *testing.T) {
	f := setup(t)
	if err := f.submit(t, "main", "40"); err != nil {
		t.Fatal(err)
	}
	for _, item := range [][3]string{{"bad", "BTC", "0.5"}, {"0.1", "", "0.5"}, {"0.1", "BTC", "bad"}, {"0.1", "BTC", "0.8"}, {"0.1", "BTC", "0"}} {
		bad := f.report
		bad.State, bad.FilledQuantity, bad.AvgFillPrice = schema.ExecReportStatePARTIAL, "0.5", "10"
		bad.CommissionAmount, bad.CommissionAsset, bad.LastQuantity = item[0], item[1], item[2]
		if err := f.project(t.Context(), bad); !errors.Is(err, outboxstore.ErrQuarantine) {
			t.Errorf("retriable or accepted invalid fill %v: %v", item, err)
		}
	}
	f.known = true
	f.report.CommissionAmount = "0.0000"
	f.report.LastQuantity = "0"
	read, err := f.trades.Reconcile(t.Context(), "main", f.venue)
	if err != nil || read.Unresolved != 0 || len(read.Orders) != 1 || read.Orders[0].State != "ACK" {
		t.Fatal(read, err)
	}
}

func TestUnavailableTransactionCannotPoisonVerifiedPrefixes(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%v", restart), func(t *testing.T) {
			ctx := t.Context()
			f := setup(t)
			l := f.trades.Ledger
			if err := f.submit(t, "main", "40"); err != nil {
				t.Fatal(err)
			}
			partial := f.report
			partial.State = schema.ExecReportStatePARTIAL
			f.store.noBegin = true
			for _, step := range [][2]string{{"0.25", "30"}, {"0.5", "35"}} {
				partial.FilledQuantity, partial.AvgFillPrice = step[0], step[1]
				if err := f.project(ctx, partial); err == nil {
					t.Fatal("BEGIN failure hidden")
				}
			}
			f.store.noBegin = false
			f.report, f.known = partial, true
			if r, err := f.trades.Reconcile(ctx, "main", f.venue); err != nil || r.Unresolved != 0 || len(r.Orders) != 1 || r.Orders[0].State != "PARTIAL" {
				t.Fatal(r, err)
			}
			if restart {
				l.Risk = risk.NewManager(l.Risk.Limits())
				if err := l.Restore(ctx); err != nil {
					t.Fatal(err)
				}
			}
			full := partial
			full.State, full.FilledQuantity, full.AvgFillPrice = schema.ExecReportStateFILLED, "1", "37.5"
			full.Matches = []schema.MatchedFill{{Price: "32", Quantity: "0.25", TradeID: "1"}, {Price: "38", Quantity: "0.25", TradeID: "2"}, {Price: "40", Quantity: "0.5", TradeID: "3"}}
			f.store.noBegin = true
			if err := f.project(ctx, full); err == nil {
				t.Fatal("second BEGIN failure hidden")
			}
			f.store.noBegin = false
			if err := f.project(ctx, full); !errors.Is(err, outboxstore.ErrQuarantine) {
				t.Fatal("altered earlier fills accepted", err)
			}
			if _, s := l.Risk.Snapshot(); s.PendingProjections != 1 || s.Reservations != 1 {
				t.Fatal("lost hold", s)
			}
			full.Matches[0].Price, full.Matches[1].Price = "30", "40"
			if err := f.project(ctx, full); err != nil {
				t.Fatal("original evidence lost after BEGIN failure", err)
			}
			rows, err := f.store.ListExecutions(ctx, orderstore.ExecutionQuery{StrategyInstance: "bot"})
			if err != nil || len(rows) != 3 {
				t.Fatal(rows, err)
			}
			want := map[string][2]string{"0.25": {"0.25", "30"}, "0.5": {"0.25", "40"}, "1": {"0.5", "40"}}
			for _, row := range rows {
				if want[row.ExecutionID] != [2]string{row.Quantity, row.Price} {
					t.Fatal("wrong execution boundary", row)
				}
				delete(want, row.ExecutionID)
			}
			if len(want) != 0 {
				t.Fatal("missing executions", want)
			}
			if _, s := l.Risk.Snapshot(); s.PendingProjections != 0 || s.Reservations != 0 {
				t.Fatal("unrecoverable hold", s)
			}
		})
	}
}

func TestUnknownOrderRequiresLookupBeforeTrustingAnOfflineCandidate(t *testing.T) {
	for _, replayFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("replay-first=%v", replayFirst), func(t *testing.T) {
			ctx := t.Context()
			f := setup(t)
			f.onSend = schema.ErrOrderOutcomeUnknown
			if err := f.submit(t, "main", "40"); !errors.Is(err, schema.ErrOrderOutcomeUnknown) {
				t.Fatal(err)
			}
			wrong := f.report
			wrong.ExchangeOrderID, wrong.State = "43", schema.ExecReportStateCANCELLED
			f.store.noBegin = true
			if err := f.project(ctx, wrong); err == nil {
				t.Fatal("BEGIN failure hidden")
			}
			f.store.noBegin = false
			if replayFirst {
				if err := f.project(ctx, wrong); !errors.Is(err, ledger.ErrAwaitingIdentity) || errors.Is(err, outboxstore.ErrQuarantine) {
					t.Fatal("cannot trust or discard a provisional identity", err)
				}
				if _, s := f.trades.Ledger.Risk.Snapshot(); s.PendingProjections != 1 || s.Reservations != 1 {
					t.Fatal("lost unknown debit", s)
				}
			}
			f.known = true
			r, err := f.trades.Reconcile(ctx, "main", f.venue)
			if err != nil || r.Unresolved != 0 || len(r.Orders) != 1 || r.Orders[0].State != "ACK" || f.writes != 1 {
				t.Fatal("authenticated identity rejected", r, err)
			}
			late := &schema.Event{Type: schema.EventTypeExecReport, Provider: "main", Symbol: "BTC-USDT", Payload: wrong, Replayed: true}
			if err := f.trades.Ledger.Apply(ctx, late); !errors.Is(err, outboxstore.ErrQuarantine) || late.ConsumerID != "" {
				t.Fatal("replay after verified lookup accepted", err)
			}
			if _, state := f.trades.Ledger.Risk.Snapshot(); state.PendingProjections != 0 || state.Reservations != 1 {
				t.Fatal("disproved candidate replay reactivated a global block", state)
			}
			if err := f.project(ctx, wrong); !errors.Is(err, outboxstore.ErrQuarantine) {
				t.Fatal("fresh conflict accepted", err)
			}
			if _, state := f.trades.Ledger.Risk.Snapshot(); state.PendingProjections != 1 {
				t.Fatal("new conflict ignored", state)
			}
			rows, err := f.store.OpenOrders(ctx, nil)
			if err != nil || len(rows) != 1 || rows[0].ExternalReference != "42" || rows[0].State != "ACK" {
				t.Fatal(rows, err)
			}
		})
	}
}

func TestUnboundCumulativeFillsRetainTheirOwnTradeFees(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%v", restart), func(t *testing.T) {
			ctx := t.Context()
			f := setup(t)
			l := f.trades.Ledger
			open := func() {
				gate, err := risk.Open(ctx, l.Risk.Limits(), postgres.NewRiskJournal(f.db))
				if err != nil {
					t.Fatal(err)
				}
				l.Risk = gate
				if err := l.Restore(ctx); err != nil {
					t.Fatal(err)
				}
			}
			open()
			defer func() {
				if err := l.Risk.Close(ctx, true); err != nil {
					t.Error(err)
				}
			}()
			f.onSend = schema.ErrOrderOutcomeUnknown
			if err := f.submit(t, "main", "40"); !errors.Is(err, schema.ErrOrderOutcomeUnknown) {
				t.Fatal(err)
			}
			f.store.noBegin = true
			if err := f.project(ctx, f.report); err == nil {
				t.Fatal("BEGIN failure hidden")
			}
			f.store.noBegin = false
			first, second := f.report, f.report
			first.State, first.FilledQuantity, first.AvgFillPrice = schema.ExecReportStatePARTIAL, "0.4", "10"
			first.CommissionAmount, first.CommissionAsset, first.LastQuantity = "0.01", "BTC", "0.4"
			second.Timestamp = first.Timestamp.Add(time.Second)
			second.State, second.FilledQuantity, second.AvgFillPrice = schema.ExecReportStateFILLED, "1", "16"
			second.CommissionAmount, second.CommissionAsset, second.LastQuantity = "0.02", "USDT", "0.6"
			for _, r := range []schema.ExecReportPayload{second, first} {
				if err := f.project(ctx, r); !errors.Is(err, ledger.ErrAwaitingIdentity) {
					t.Fatal(err)
				}
			}
			if restart {
				if err := l.Risk.Close(ctx, true); err != nil {
					t.Fatal(err)
				}
				open()
			}
			f.known = true
			f.report.State, f.report.FilledQuantity, f.report.AvgFillPrice = second.State, second.FilledQuantity, second.AvgFillPrice
			f.report.Timestamp = second.Timestamp.Add(time.Second)
			r, err := f.trades.Reconcile(ctx, "main", f.venue)
			if err != nil || r.Unresolved != 0 || len(r.Orders) != 1 || r.Orders[0].State != "FILLED" {
				t.Fatal(r, err)
			}
			for _, receipt := range []schema.ExecReportPayload{second, first, first, second} {
				event := &schema.Event{Type: schema.EventTypeExecReport, Provider: "main", Symbol: "BTC-USDT", Payload: receipt, Replayed: true}
				if err := l.Apply(ctx, event); err != nil || event.ConsumerID != "" {
					t.Fatal("delayed fee fired a callback", err)
				}
			}
			rows, err := f.store.ListExecutions(ctx, orderstore.ExecutionQuery{StrategyInstance: "bot"})
			if err != nil || len(rows) != 2 || f.writes != 1 {
				t.Fatal("lost individual fee boundaries", rows, err)
			}
			for i, want := range []schema.ExecReportPayload{second, first} {
				got := rows[i]
				if got.ExecutionID != want.FilledQuantity || got.Quantity != want.LastQuantity || got.Price != []string{"20", "10"}[i] || got.TradedAt != want.Timestamp.UnixMilli() || got.Fee == nil || *got.Fee != want.CommissionAmount || got.FeeAsset == nil || *got.FeeAsset != want.CommissionAsset {
					t.Fatal("fee applied to wrong match", got)
				}
			}
			exposure, err := f.store.LoadExposure(ctx)
			if err != nil || !funds.SameAmount(exposure.Positions["BTC-USDT"], "1") || len(exposure.Open) != 0 {
				t.Fatal(exposure, err)
			}
		})
	}
}
