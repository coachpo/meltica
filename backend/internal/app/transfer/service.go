// Package transfer coordinates explicit, two-step operator transfers. It is
// independent of strategy execution, automatic retries and event replay.
package transfer

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"time"

	"github.com/coachpo/meltica/internal/app/spending"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/funds"
	json "github.com/goccy/go-json"
	"github.com/google/uuid"
)

// Connection is one immutable server-side key and dependency snapshot.
type Connection struct {
	Client     funds.Client
	Binding    string
	Dependents []funds.Dependency
}

// Resolver takes an in-memory wallet snapshot inside BeginWrite. It may
// construct a client but must not take the same lock again or contact a venue.
type Resolver func(string) (Connection, error)

// Service owns review seals. A restart invalidates unsigned work in progress
// but preserves the idempotency of every submitted confirmation.
type Service struct {
	journal    *spending.Accounts
	resolve    Resolver
	beginWrite contextstore.BeginWrite
	key        [32]byte
	now        func() time.Time
}

// New binds a process-local preview key to the durable transfer journal.
func New(journal *spending.Accounts, resolve Resolver, beginWrite contextstore.BeginWrite) *Service {
	s := new(Service)
	s.journal, s.resolve, s.now, s.beginWrite = journal, resolve, time.Now, beginWrite
	_, _ = rand.Read(s.key[:])
	return s
}

type account struct {
	Connection
	profile funds.Profile
	owner   string
}

func fingerprint(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func (s *Service) connection(name string) (Connection, error) {
	unlock, err := s.beginWrite()
	if err != nil {
		return Connection{}, err
	}
	defer unlock()
	return s.resolve(name)
}

func (s *Service) inspect(ctx context.Context, name string) (account, error) {
	var a account
	c, err := s.connection(name)
	if err != nil {
		return a, err
	}
	info, err := c.Client.Inspect(ctx)
	if err != nil {
		return a, funds.ErrUnavailable
	}
	if info.UID == "" || info.Venue == "" || c.Binding == "" {
		return a, funds.ErrUnavailable
	}
	a.owner = funds.OwnerKey(info.Venue, info.UID)
	a.Connection, a.profile = c, info.Profile
	a.profile.Provider = name
	a.profile.Account = a.owner[:12]
	if len(info.UID) > 4 {
		a.profile.Account = "••••" + info.UID[len(info.UID)-4:] + " / " + a.profile.Account
	}
	a.profile.Dependents = append([]funds.Dependency{}, c.Dependents...)
	a.profile.Routes = append([]funds.Route{}, info.Routes...)
	return a, nil
}

// Inspect reads exchange-reported mode and permissions, not public catalog
// availability. Transfer eligibility remains subject to venue validation.
func (s *Service) Inspect(ctx context.Context, name string) (funds.Profile, error) {
	a, err := s.inspect(ctx, name)
	return a.profile, err
}

func (s *Service) validate(ctx context.Context, i funds.Intent) (account, funds.Allowance, error) {
	var empty funds.Allowance
	a, err := s.inspect(ctx, i.Provider)
	if err != nil {
		return a, empty, err
	}
	if a.profile.TransferPermission != funds.Granted && a.profile.TransferPermission != funds.Conditional {
		return a, empty, funds.ErrPermission
	}
	if !slices.Contains(a.profile.Routes, i.Route) {
		return a, empty, funds.ErrRoute
	}
	allowed, err := a.Client.Available(ctx, i.From, i.Asset)
	if err != nil {
		return a, empty, funds.ErrBalance
	}
	n, ok := funds.Amount(allowed.Available)
	if !ok {
		return a, empty, funds.ErrBalance
	}
	requested, _ := funds.Amount(i.Amount)
	if n.LessThan(requested) {
		return a, empty, funds.ErrInsufficient
	}
	return a, allowed, nil
}

func (s *Service) seal(t funds.Terms, a account) string {
	mac := hmac.New(sha256.New, s.key[:])
	// Owner and key binding are fixed-length server digests, never browser
	// inputs. JSON encodes only strings, booleans, integers and dependencies.
	_, _ = mac.Write([]byte(a.owner))
	_, _ = mac.Write([]byte(a.Binding))
	_ = json.NewEncoder(mac).Encode(t)
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Service) debit(ctx context.Context, owner string, i funds.Intent) error {
	blocked, err := s.journal.Blocked(ctx, owner, i.From, i.Asset)
	if err != nil {
		return funds.ErrStorage
	}
	if blocked {
		return funds.ErrReserved
	}
	return nil
}

// Preview binds an amount, both wallets, account, provider key, affected
// strategies and the balance observed at review. It never submits funds.
func (s *Service) Preview(ctx context.Context, i funds.Intent) (funds.Review, error) {
	var out funds.Review
	if !i.Valid() {
		return out, funds.ErrInvalid
	}
	a, allowed, err := s.validate(ctx, i)
	if err != nil {
		return out, err
	}
	if err := s.debit(ctx, a.owner, i); err != nil {
		return out, err
	}
	out.ID, out.Intent, out.Allowance = uuid.NewString(), i, allowed
	out.Account, out.Venue, out.Mode = a.profile.Account, a.profile.Venue, a.profile.Mode
	out.Dependents = a.profile.Dependents
	now := s.now()
	out.Checked, out.Expires = now.UnixMilli(), now.Add(2*time.Minute).UnixMilli()
	out.Proof = s.seal(out.Terms, a)
	return out, nil
}

func validID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.Version() == 4 && parsed.String() == id
}

// Get reads local evidence only. A 404 is not a reason to retry a write
// with a new identifier after a client-side timeout.
func (s *Service) Get(ctx context.Context, id string) (funds.Record, error) {
	if !validID(id) {
		return funds.Record{}, funds.ErrInvalid
	}
	r, err := s.journal.Get(ctx, id)
	if errors.Is(err, funds.ErrMissing) {
		return r, funds.ErrMissing
	}
	if err != nil {
		return r, funds.ErrStorage
	}
	return r, nil
}

// List reads the local journal without any venue requests.
func (s *Service) List(ctx context.Context, filter funds.Filter) ([]funds.Record, error) {
	items, err := s.journal.List(ctx, filter)
	if err != nil {
		return nil, funds.ErrStorage
	}
	return items, nil
}

func (s *Service) replay(ctx context.Context, id, claim string) (funds.Record, error) {
	r, err := s.Get(ctx, id)
	if err != nil {
		return r, err
	}
	if r.Claim != claim {
		return funds.Record{}, funds.ErrConflict
	}
	return r, nil
}

// A duplicate can arrive before another request commits its claim. A
// balance change caused by the winner must not turn its pending transfer
// into an apparent rejection on the second tab.
func (s *Service) beforeClaim(ctx context.Context, id, claim string, failure error) (funds.Record, error) {
	r, err := s.replay(ctx, id, claim)
	if errors.Is(err, funds.ErrMissing) {
		return funds.Record{}, failure
	}
	return r, err
}

// Submit issues at most one network write for the reviewed request ID.
// Claiming before the write intentionally prefers an uncertain status to
// accidentally repeating a transfer after a disconnect or process crash.
func (s *Service) Submit(ctx context.Context, c funds.Confirmation) (funds.Record, error) {
	var empty funds.Record
	v := c.Review
	if !c.Confirm || !validID(v.ID) || !v.Valid() || len(v.Proof) != 64 {
		return empty, funds.ErrInvalid
	}
	body, err := json.Marshal(v)
	if err != nil {
		return empty, funds.ErrInvalid
	}
	claim := fingerprint(string(body))
	if saved, err := s.replay(ctx, v.ID, claim); !errors.Is(err, funds.ErrMissing) {
		return saved, err
	}
	if s.now().UnixMilli() >= v.Expires {
		return s.beforeClaim(ctx, v.ID, claim, funds.ErrChanged)
	}
	a, currentBalance, err := s.validate(ctx, v.Intent)
	if err != nil {
		return s.beforeClaim(ctx, v.ID, claim, err)
	}
	if !hmac.Equal([]byte(s.seal(v.Terms, a)), []byte(v.Proof)) ||
		v.Mode != a.profile.Mode || v.Venue != a.profile.Venue || v.Account != a.profile.Account ||
		currentBalance.Basis != v.Basis || !funds.SameAmount(currentBalance.Available, v.Available) {
		return s.beforeClaim(ctx, v.ID, claim, funds.ErrChanged)
	}
	release, err := s.journal.Acquire(ctx, a.owner)
	if err != nil {
		return s.beforeClaim(ctx, v.ID, claim, err)
	}
	defer release()
	if saved, err := s.replay(ctx, v.ID, claim); !errors.Is(err, funds.ErrMissing) {
		return saved, err
	}
	if err := s.debit(ctx, a.owner, v.Intent); err != nil {
		return empty, err
	}
	// Key aliases share a trading balance. A preview or the first validation
	// may predate a concurrent order, so only the read in this lane is final.
	checked, allowance, err := s.validate(ctx, v.Intent)
	if err != nil {
		return s.beforeClaim(ctx, v.ID, claim, err)
	}
	if checked.owner != a.owner || checked.Binding != a.Binding || checked.profile.Mode != v.Mode || !slices.Equal(checked.Dependents, v.Dependents) || allowance.Basis != v.Basis || !funds.SameAmount(allowance.Available, v.Available) {
		return s.beforeClaim(ctx, v.ID, claim, funds.ErrChanged)
	}
	now := s.now().UnixMilli()
	if !slices.Equal(a.Dependents, v.Dependents) || now >= v.Expires {
		return s.beforeClaim(ctx, v.ID, claim, funds.ErrChanged)
	}
	if ctx.Err() != nil {
		return s.beforeClaim(ctx, v.ID, claim, funds.ErrUnavailable)
	}
	r := funds.Record{Terms: v.Terms, Outcome: funds.Outcome{State: funds.Unknown, VenueID: "", Code: "awaiting_dispatch"}, Requested: now, Updated: now, Owner: a.owner, Claim: claim, Version: 1}
	// Recheck after the account lane and private reads. Claim and arm are
	// local decisions. Recording the outcome of an admitted operation must
	// still be possible if the gateway freezes after it leaves this window.
	unlock, err := s.beginWrite()
	if err != nil {
		return empty, err
	}
	// The last allowance read was outside the control lock. A completed
	// replacement must not leave a new hold linked to its former account.
	bound, bindErr := s.resolve(v.Provider)
	if bindErr != nil || bound.Binding != a.Binding || !slices.Equal(bound.Dependents, v.Dependents) {
		unlock()
		return s.beforeClaim(ctx, v.ID, claim, funds.ErrChanged)
	}
	claimed, err := s.journal.Claim(ctx, r)
	if err != nil || !claimed {
		unlock()
		if err != nil {
			return empty, funds.ErrStorage
		}
		return s.replay(ctx, v.ID, claim)
	}
	// Only the winning submitter can arm this claim. A crash or lost
	// response before that point leaves durable proof that nothing was
	// sent. A concurrent local check can instead seal that version failed.
	armed := r
	armed.Code, armed.Updated = "dispatch_unconfirmed", s.now().UnixMilli()
	written, armErr := s.journal.Update(ctx, armed)
	unlock()
	if armErr == nil && !written {
		return s.replay(ctx, v.ID, claim)
	}
	if armErr == nil {
		armed.Version++
		r = armed
	}
	var result funds.Outcome
	if armErr != nil || !s.authorizeDispatch(ctx, r, a, v) {
		result.State, result.Code = funds.Failed, "not_sent"
	} else {
		result = a.Client.Issue(ctx, v.Terms)
	}
	// Do not lose a receipt just because the requesting tab disappeared.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	final, err := s.update(save, r, result)
	if err != nil {
		r.Code, r.VenueID = "result_not_persisted", result.VenueID
		return r, nil
	}
	return final, nil
}

// authorizeDispatch binds the last account and dependency checks and the
// order journal's final pending sample to the same control generation. The
// window covers local evidence only, never the venue call.
func (s *Service) authorizeDispatch(ctx context.Context, r funds.Record, a account, v funds.Review) bool {
	unlock, err := s.beginWrite()
	if err != nil {
		return false
	}
	defer unlock()
	valid := func() bool { return ctx.Err() == nil && s.now().UnixMilli() < v.Expires }
	unchanged := func() bool {
		current, err := s.resolve(v.Provider)
		return err == nil && current.Binding == a.Binding && slices.Equal(current.Dependents, v.Dependents) && valid()
	}
	// Reject an already superseded approval before probing storage. A VM
	// can stop independently during the probe; sample its state again before
	// comparing the final pending IDs, not after them.
	return unchanged() && s.journal.Authorize(ctx, r, unchanged) && valid()
}

func (s *Service) update(ctx context.Context, r funds.Record, out funds.Outcome) (funds.Record, error) {
	// Only retry the local journal. A read after a lost commit reply may
	// already contain the result, or a concurrent check may have advanced it.
	for attempt := 0; attempt < 3; attempt++ {
		if r.Outcome == out || r.Terminal() || r.State == funds.Pending && out.State == funds.Unknown {
			return r, nil
		}
		if r.VenueID != "" && out.VenueID != r.VenueID {
			return funds.Record{}, funds.ErrUnconfirmed
		}
		next := r
		next.Outcome, next.Updated = out, s.now().UnixMilli()
		written, err := s.journal.Update(ctx, next)
		if err == nil && written {
			next.Version++
			return next, nil
		}
		current, err := s.Get(ctx, r.ID)
		if err != nil || current.Claim != r.Claim || current.Owner != r.Owner {
			return funds.Record{}, funds.ErrStorage
		}
		r = current
	}
	if r.Outcome == out || r.Terminal() {
		return r, nil
	}
	return funds.Record{}, funds.ErrStorage
}

// Check reconciles an unsent local claim or performs a read-only venue
// lookup. Neither path can issue a transfer or switch the original account.
func (s *Service) Check(ctx context.Context, id, scope string) (funds.Record, error) {
	if scope != "local" && scope != "exchange" {
		return funds.Record{}, funds.ErrInvalid
	}
	r, err := s.Get(ctx, id)
	if err != nil || r.Terminal() {
		return r, err
	}
	release, err := s.journal.Acquire(ctx, r.Owner)
	if err != nil {
		return funds.Record{}, funds.ErrUnavailable
	}
	defer release()
	r, err = s.Get(ctx, id)
	if err != nil || r.Terminal() {
		return r, err
	}
	unsent := r.State == funds.Unknown && r.Code == "awaiting_dispatch" && r.VenueID == ""
	if (scope == "local") != unsent {
		// The journal advanced after the operator chose the action.
		// Do not turn a local check into a signed venue request.
		return r, nil
	}
	if unsent {
		// Never retry a failed CAS on a newer (possibly armed) version.
		unlock, err := s.beginWrite()
		if err != nil {
			return funds.Record{}, err
		}
		row := r
		row.State, row.Code, row.Updated = funds.Failed, "not_sent", s.now().UnixMilli()
		_, writeErr := s.journal.Update(ctx, row)
		unlock()
		if writeErr != nil {
			return funds.Record{}, funds.ErrStorage
		}
		return s.Get(ctx, r.ID)
	}
	a, err := s.inspect(ctx, r.Provider)
	if err != nil {
		return funds.Record{}, err
	}
	current, err := s.connection(r.Provider)
	if errors.Is(err, contextstore.ErrUnverified) {
		return funds.Record{}, err
	}
	if err != nil || current.Binding != a.Binding || a.owner != r.Owner || a.profile.Venue != r.Venue {
		return funds.Record{}, funds.ErrChanged
	}
	out, err := a.Client.Lookup(ctx, r)
	if err != nil || out.VenueID == "" || r.VenueID != "" && out.VenueID != r.VenueID {
		return funds.Record{}, funds.ErrUnconfirmed
	}
	unlock, err := s.beginWrite()
	if err != nil {
		return funds.Record{}, err
	}
	defer unlock()
	return s.update(ctx, r, out)
}
