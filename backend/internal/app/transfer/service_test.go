package transfer

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/app/spending"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/funds"
)

type testWallet struct {
	uid        string
	available  string
	permission string
	mode       string
	sends      int
	checks     int
	outcome    funds.Outcome
	onRead     func()
	onLookup   func()
	onIssue    func()
}

func (w *testWallet) Inspect(context.Context) (funds.Account, error) {
	return funds.Account{UID: w.uid, Profile: funds.Profile{Venue: "binance", Mode: w.mode, TransferPermission: w.permission, SpotPermission: funds.Denied, Routes: []funds.Route{{From: "spot", To: "um"}}}}, nil
}
func (w *testWallet) Available(context.Context, string, string) (funds.Allowance, error) {
	if w.onRead != nil {
		w.onRead()
	}
	return funds.Allowance{Available: w.available, Basis: "free"}, nil
}
func (w *testWallet) Issue(context.Context, funds.Terms) funds.Outcome {
	if w.onIssue != nil {
		w.onIssue()
	}
	w.sends++
	return w.outcome
}
func (w *testWallet) Lookup(_ context.Context, r funds.Record) (funds.Outcome, error) {
	w.checks++
	if w.onLookup != nil {
		w.onLookup()
	}
	if r.VenueID == "" {
		return funds.Outcome{}, funds.ErrUnconfirmed
	}
	return funds.Outcome{State: funds.Succeeded, VenueID: r.VenueID}, nil
}

type testJournal struct {
	pending    bool
	row        funds.Record
	afterClaim func()
	fault      string
	updates    int
}

func (j *testJournal) UnsettledDebit(context.Context, string, string, string, string, []string) (bool, error) {
	return j.pending, nil
}

func (j *testJournal) ClaimWithWriter(ctx context.Context, r funds.Record, check func(context.Context) error) (bool, error) {
	if err := check(ctx); err != nil {
		return false, err
	}
	if j.fault == "claim" {
		return false, errors.New("no commit")
	}
	if j.row.ID == r.ID {
		return false, nil
	}
	j.row = r
	if j.afterClaim != nil {
		j.afterClaim()
	}
	if j.fault == "lost claim" {
		return false, errors.New("connection dropped after commit")
	}
	return true, nil
}
func (j *testJournal) Get(_ context.Context, id string) (funds.Record, error) {
	if j.row.ID != id {
		return funds.Record{}, funds.ErrMissing
	}
	return j.row, nil
}
func (j *testJournal) Update(_ context.Context, r funds.Record) (bool, error) {
	if r.Code == "dispatch_unconfirmed" {
		if j.row.Version != r.Version {
			return false, nil
		}
		j.row = r
		j.row.Version++
		if j.fault == "lost arm" {
			return false, errors.New("arm reply lost")
		}
		return true, nil
	}
	j.updates++
	if j.fault == "lost write" || j.fault == "retry" && j.updates == 1 {
		return false, errors.New("journal offline")
	}
	if j.row.Version != r.Version {
		return false, nil
	}
	j.row = r
	j.row.Version++
	if j.fault == "lost ack" {
		return false, errors.New("connection dropped after commit")
	}
	return true, nil
}
func (j *testJournal) List(context.Context, funds.Filter) ([]funds.Record, error) {
	return []funds.Record{j.row}, nil
}

func (j *testJournal) Unresolved(_ context.Context, names []string) ([]funds.Record, error) {
	if j.row.ID == "" || j.row.Terminal() || !slices.Contains(names, j.row.Provider) {
		return nil, nil
	}
	return []funds.Record{j.row}, nil
}

type fixture struct {
	testWallet
	testJournal
	c     Connection
	now   time.Time
	s     *Service
	input funds.Intent
}

func allowTestWrite() (func(), error) { return func() {}, nil }
func fixtureFor(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{input: funds.Intent{Route: funds.Route{From: "spot", To: "um"}, Provider: "desk", Asset: "BTC", Amount: "1.000000000000000001"}, testWallet: testWallet{uid: "1234567", mode: "separate", permission: funds.Granted, available: "2.00", outcome: funds.Outcome{State: funds.Pending, VenueID: "9223372036854775806"}}, now: time.UnixMilli(1700000000000)}
	f.c = Connection{Client: &f.testWallet, Binding: "key-one", Dependents: []funds.Dependency{{ID: "watch", OriginID: "owner-a", Running: true}}}
	f.s = New(spending.New(&f.testJournal, func() []string { return nil }, func(ctx context.Context) error { return ctx.Err() }), func(string) (Connection, error) { c := f.c; c.Dependents = slices.Clone(f.c.Dependents); return c, nil }, allowTestWrite)
	f.s.now = func() time.Time { return f.now }
	return f
}
func (f *fixture) approve(t *testing.T) funds.Confirmation {
	t.Helper()
	v, err := f.s.Preview(t.Context(), f.input)
	if err != nil {
		t.Fatal(err)
	}
	if f.sends != 0 || f.row.ID != "" {
		t.Fatal("preview was not read only")
	}
	return funds.Confirmation{Review: v, Confirm: true}
}

func TestReviewInvalidationAndExplicitApproval(t *testing.T) {
	for label, mutate := range map[string]func(*fixture, *funds.Confirmation){
		"unchecked":    func(_ *fixture, c *funds.Confirmation) { c.Confirm = false },
		"tampered":     func(_ *fixture, c *funds.Confirmation) { c.Review.Amount = "1.000000000000000002" },
		"proof":        func(_ *fixture, c *funds.Confirmation) { c.Review.Proof += "a" },
		"credentials":  func(f *fixture, _ *funds.Confirmation) { f.c.Binding = "new" },
		"uid":          func(f *fixture, _ *funds.Confirmation) { f.uid = "9994567" },
		"margin":       func(f *fixture, _ *funds.Confirmation) { f.mode = "portfolio" },
		"permission":   func(f *fixture, _ *funds.Confirmation) { f.permission = funds.Denied },
		"balance":      func(f *fixture, _ *funds.Confirmation) { f.available = "1.01" },
		"insufficient": func(f *fixture, _ *funds.Confirmation) { f.available = "1.000000000000000000" },
		"time":         func(f *fixture, _ *funds.Confirmation) { f.now = f.now.Add(2 * time.Minute) },
		"new origin":   func(f *fixture, _ *funds.Confirmation) { f.c.Dependents[0].OriginID = "owner-b" },
		"dependent":    func(f *fixture, _ *funds.Confirmation) { f.c.Dependents[0].Running = false },
	} {
		t.Run(label, func(t *testing.T) {
			f := fixtureFor(t)
			c := f.approve(t)
			mutate(f, &c)
			if _, err := f.s.Submit(t.Context(), c); err == nil || f.sends != 0 {
				t.Fatal("submitted unreviewed terms", err)
			}
		})
	}
}

func TestTransferClaimIsAnAtMostOnceBarrier(t *testing.T) {
	for _, fault := range []string{"claim", "lost claim", "lost write", "retry", "lost ack", "rotated", "scope", "replaced", "lost arm", "timeout", ""} {
		t.Run(fault, func(t *testing.T) {
			f := fixtureFor(t)
			c := f.approve(t)
			f.fault = fault
			f.afterClaim = func() {
				switch fault {
				case "rotated":
					f.c.Binding = "key-two"
				case "scope":
					f.c.Dependents[0].Running = false
				case "replaced":
					f.c.Dependents[0].OriginID = "owner-c"
				case "timeout":
					f.now = f.now.Add(time.Minute * 3)
				}
			}
			r, err := f.s.Submit(t.Context(), c)
			switch fault {
			case "claim", "lost claim":
				if !errors.Is(err, funds.ErrStorage) || f.sends != 0 {
					t.Fatal(err, r, f.sends)
				}
				if fault == "claim" {
					return
				}
			case "rotated", "scope", "replaced", "lost arm", "timeout":
				if err != nil || r.Code != "not_sent" || r.State != "failed" || f.sends != 0 {
					t.Fatal("sent stale approval", r, err)
				}
			case "lost write":
				if err != nil || r.State != "unknown" || r.Code != "result_not_persisted" || r.VenueID != f.outcome.VenueID {
					t.Fatal("lost the receipt", r, err)
				}
			default:
				if err != nil || r.VenueID != f.outcome.VenueID || r.State != "pending" || f.sends != 1 {
					t.Fatal("receipt mismatch", r, err)
				}
			}
			sends := f.sends
			restarted := New(spending.New(&f.testJournal, func() []string { return nil }, func(ctx context.Context) error { return ctx.Err() }), f.s.resolve, allowTestWrite)
			if result, err := restarted.Submit(t.Context(), c); err != nil || f.sends != sends || !reflect.DeepEqual(f.row, result) {
				t.Fatal("job repeated", result, err)
			}
			c.Review.Asset = "ETH"
			if _, err := restarted.Submit(t.Context(), c); !errors.Is(err, funds.ErrConflict) {
				t.Fatal(err)
			}
		})
	}
}

func TestTransferStatusDoesNotFollowProviderReassignmentOrLoseFinality(t *testing.T) {
	f := fixtureFor(t)
	c := f.approve(t)
	r, err := f.s.Submit(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	f.uid = "9994567"
	if _, err := f.s.Check(t.Context(), r.ID, "exchange"); !errors.Is(err, funds.ErrChanged) || f.checks != 0 {
		t.Fatal(err)
	}
	f.uid = "1234567"
	// Another status request persisted pending between our read and write.
	f.row.Version++
	result, err := f.s.update(t.Context(), r, funds.Outcome{State: funds.Succeeded, VenueID: r.VenueID})
	if err != nil || result.State != funds.Succeeded || f.row.State != funds.Succeeded {
		t.Fatal("terminal receipt lost", err, result)
	}
	if got, err := f.s.Check(t.Context(), r.ID, "exchange"); err != nil || !got.Terminal() || f.sends != 1 || f.checks != 0 {
		t.Fatal("post-terminal access", err)
	}
}

func TestInFlightDuplicateUsesPersistedConfirmationEvenIfBalanceMoved(t *testing.T) {
	f := fixtureFor(t)
	confirmation := f.approve(t)
	f.onRead = func() {
		f.onRead = nil
		if _, err := f.s.Submit(t.Context(), confirmation); err != nil {
			t.Fatal(err)
		}
		f.available = "0"
	}
	r, err := f.s.Submit(t.Context(), confirmation)
	if err != nil || r.ID != confirmation.Review.ID || r.State != funds.Pending || f.sends != 1 {
		t.Fatal("mistook a confirmed request for an unsuccessful attempt", err)
	}
}

func TestProjectionFailureDuringClaimBlocksOutboundTransfer(t *testing.T) {
	f := fixtureFor(t)
	c := f.approve(t)
	f.afterClaim = func() { f.pending = true }
	row, err := f.s.Submit(t.Context(), c)
	if err != nil || row.State != funds.Failed || row.Code != "not_sent" || f.sends != 0 {
		t.Fatal(row, err, f.sends)
	}
}

func TestUnsentClaimIsRecoveredLocallyWithoutGuessingFromMissingReceipt(t *testing.T) {
	f := fixtureFor(t)
	c := f.approve(t)
	f.fault = "lost claim"
	if _, err := f.s.Submit(t.Context(), c); !errors.Is(err, funds.ErrStorage) || f.sends != 0 {
		t.Fatal(err, f.sends)
	}
	recovered := New(f.s.journal, func(string) (Connection, error) {
		t.Fatal("looked up a definitely unsent transfer")
		return Connection{}, funds.ErrUnavailable
	}, allowTestWrite)
	r, err := recovered.Check(t.Context(), c.Review.ID, "local")
	if err != nil || r.Code != "not_sent" || r.State != funds.Failed || f.row.State != funds.Failed || f.sends != 0 || f.checks != 0 {
		t.Fatal(r, err)
	}
	if replay, err := recovered.Submit(t.Context(), c); err != nil || replay.State != funds.Failed || f.sends != 0 {
		t.Fatal("replayed local failure", replay, err)
	}
}

func TestNoVenueIDDoesNotProveLocalRejection(t *testing.T) {
	f := fixtureFor(t)
	f.outcome = funds.Outcome{State: funds.Unknown}
	c := f.approve(t)
	r, err := f.s.Submit(t.Context(), c)
	if err != nil || r.State != funds.Unknown || f.sends != 1 {
		t.Fatal(err, r)
	}
	if _, err := f.s.Check(t.Context(), r.ID, "exchange"); !errors.Is(err, funds.ErrUnconfirmed) || f.row.State != funds.Unknown || f.sends != 1 {
		t.Fatal(err, f.row)
	}
}

func TestLookupChecksForChangedCredentialsAfterInspection(t *testing.T) {
	f := fixtureFor(t)
	c := f.approve(t)
	r, err := f.s.Submit(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	resolves := 0
	f.s.resolve = func(string) (Connection, error) {
		resolves++
		if resolves > 1 {
			f.c.Binding = "rotated"
		}
		return f.c, nil
	}
	if _, err := f.s.Check(t.Context(), r.ID, "exchange"); !errors.Is(err, funds.ErrChanged) || f.checks != 0 || f.row.State != funds.Pending {
		t.Fatal("used stale credentials", err, f.checks)
	}
}

func TestLocalRecoveryOnlyReadsArmedClaims(t *testing.T) {
	f := fixtureFor(t)
	c := f.approve(t)
	report, err := f.s.Submit(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	f.s.resolve = func(string) (Connection, error) {
		t.Fatal("local lookup contacted exchange")
		return Connection{}, funds.ErrUnavailable
	}
	row, err := f.s.Check(t.Context(), report.ID, "local")
	if err != nil || row.State != funds.Pending || f.checks != 0 || f.sends != 1 {
		t.Fatal("stale local lookup touched armed request", row, err)
	}
	if _, err := f.s.Check(t.Context(), report.ID, ""); !errors.Is(err, funds.ErrInvalid) {
		t.Fatal(err)
	}
}

func TestTransferWritesRecheckTheControlBoundary(t *testing.T) {
	t.Run("preflight", func(t *testing.T) {
		f := fixtureFor(t)
		c := f.approve(t)
		f.s.beginWrite = func() (func(), error) { return nil, contextstore.ErrUnverified }
		if _, err := f.s.Submit(t.Context(), c); !errors.Is(err, contextstore.ErrUnverified) || f.sends != 0 || f.row.ID != "" {
			t.Error("frozen request acquired a hold or reached its venue", err)
		}
	})
	t.Run("existing dispatch", func(t *testing.T) {
		f := fixtureFor(t)
		c := f.approve(t)
		frozen := false
		active := false
		f.s.beginWrite = func() (func(), error) {
			if frozen {
				return nil, contextstore.ErrUnverified
			}
			active = true
			return func() { active = false }, nil
		}
		f.onIssue = func() {
			if active {
				t.Fatal("commit window held over venue dispatch")
			}
			frozen = true
		}
		row, err := f.s.Submit(t.Context(), c)
		if err != nil || row.State != funds.Pending || f.row.VenueID != f.outcome.VenueID || f.sends != 1 {
			t.Fatal("lost the receipt for an already admitted request", err)
		}
	})
	t.Run("lookup", func(t *testing.T) {
		f := fixtureFor(t)
		c := f.approve(t)
		row, err := f.s.Submit(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		f.onLookup = func() { f.s.beginWrite = func() (func(), error) { return nil, contextstore.ErrUnverified } }
		if _, err := f.s.Check(t.Context(), row.ID, "exchange"); !errors.Is(err, contextstore.ErrUnverified) || f.row.State != funds.Pending || f.checks != 1 || f.sends != 1 {
			t.Error("an exchange lookup released a hold after freezing", err, f.row.State)
		}
	})
}

func TestTransferRechecksConfigurationAfterPendingSample(t *testing.T) {
	f := fixtureFor(t)
	confirmation := f.approve(t)
	resolved, frozen := false, false
	f.s.resolve = func(string) (Connection, error) {
		if frozen {
			return Connection{}, contextstore.ErrUnverified
		}
		if f.row.Code == "dispatch_unconfirmed" {
			resolved = true
		}
		return f.c, nil
	}
	// The order gate can block while returning the same list of pending
	// updates. An unrelated configuration commit can be lost meanwhile.
	f.s.journal = spending.New(&f.testJournal, func() []string {
		if resolved {
			frozen = true
		}
		return nil
	}, func(ctx context.Context) error { return ctx.Err() })
	row, err := f.s.Submit(t.Context(), confirmation)
	if err != nil || !frozen || f.sends != 0 || row.Code != "not_sent" || row.State != funds.Failed {
		t.Fatalf("dispatched after freeze: %d calls, state %q %q, err=%v", f.sends, row.State, row.Code, err)
	}
}

func TestTransferRechecksPendingAfterLastBinding(t *testing.T) {
	f := fixtureFor(t)
	confirmation := f.approve(t)
	observations := 0
	f.s.resolve = func(string) (Connection, error) {
		if f.row.Code == "dispatch_unconfirmed" {
			observations++
			if observations == 2 {
				f.pending = true
			}
		}
		return f.c, nil
	}
	f.s.journal = spending.New(&f.testJournal, func() []string {
		if f.pending {
			return []string{"same-wallet-debit"}
		}
		return nil
	}, func(ctx context.Context) error { return ctx.Err() })
	row, err := f.s.Submit(t.Context(), confirmation)
	if err != nil || !f.pending || f.sends != 0 || row.Code != "not_sent" || row.State != funds.Failed {
		t.Fatalf("unchecked debit after binding: %d calls, state %q %q, err=%v", f.sends, row.State, row.Code, err)
	}
}

func TestTransferRechecksBindingBeforeClaim(t *testing.T) {
	f := fixtureFor(t)
	confirmation := f.approve(t)
	reads := 0
	f.onRead = func() {
		reads++
		if reads == 2 {
			f.c.Binding = "other-account"
		}
	}
	_, err := f.s.Submit(t.Context(), confirmation)
	if !errors.Is(err, funds.ErrChanged) || reads != 2 || f.row.ID != "" || f.updates != 0 || f.sends != 0 {
		t.Fatalf("claimed an old binding: reads=%d held=%t updates=%d issued=%d err=%v", reads, f.row.ID != "", f.updates, f.sends, err)
	}
}
