package risk

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"time"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/riskstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Control failures are distinct from a venue rejection or ordinary risk limit.
var (
	ErrProjectionPending  = errors.New("risk: waiting for a confirmed order projection")
	ErrGateStorage        = errors.New("risk: order gate storage unavailable; restart and verify the gate")
	ErrGateChanged        = errors.New("risk: order gate changed; review its current state")
	ErrInvalidResume      = errors.New("risk: no latched halt to reset")
	ErrReservationChanged = errors.New("risk: reservation or controls changed before dispatch")
)

type gate struct {
	interrupted                 bool
	lastDenial                  *Denial
	journal                     riskstore.Journal
	failureCount                int
	latch, killReason, revision string
	cooldownUntil               time.Time
	unavailable                 bool
	pending                     map[string]riskstore.Projection
	generation                  uint64
}

// Denial is an operator-safe summary of the last rejected signal in this
// process. Unknown venue responses remain orders, not negative decisions.
type Denial struct {
	OriginID string `json:"originId"`
	At       int64  `json:"at"`
	Instance string `json:"instance"`
	Provider string `json:"provider"`
	Symbol   string `json:"symbol"`
	Category string `json:"category"`
	Reason   string `json:"reason"`
}

// NoteDenial is diagnostic only and never increments the breach count.
func (m *Manager) NoteDenial(origin string, payload schema.RiskControlPayload) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastDenial = &Denial{OriginID: origin, At: payload.Timestamp.UnixMilli(), Instance: payload.StrategyID, Provider: payload.Provider, Symbol: payload.Symbol, Category: payload.BreachType, Reason: payload.Reason}
}

// State describes the effective gateway admission gate. It is not a
// statement about whether every provider or account can accept orders.
type State struct {
	LastDenial         *Denial    `json:"lastDenial,omitempty"`
	Reservations       int        `json:"reservations"`
	Unconfirmed        int        `json:"unconfirmed"`
	PendingProjections int        `json:"pendingProjections"`
	Halted             bool       `json:"halted"`
	CircuitBreakerOpen bool       `json:"circuitBreakerOpen"`
	BreachCount        int        `json:"breachCount"`
	CooldownUntil      *time.Time `json:"cooldownUntil,omitempty"`
	Cause              string     `json:"cause"`
	Revision           string     `json:"revision"`
}

// Open restores the only trading gate before live account projection starts.
func Open(ctx context.Context, limits Limits, journal riskstore.Journal) (*Manager, error) {
	saved, err := journal.Open(ctx)
	if err != nil {
		return nil, fmt.Errorf("open risk journal: %w", err)
	}
	m := NewManager(limits)
	m.journal, m.revision = journal, saved.Revision
	m.failureCount, m.cooldownUntil, m.latch = saved.Breaches, saved.Cooldown, saved.Latch
	m.killReason = saved.Latch
	m.interrupted = saved.Interrupted
	maps.Copy(m.pending, saved.Pending)
	return m, nil
}

// Close marks only a successfully drained, synchronized session clean.
func (m *Manager) Close(ctx context.Context, clean bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.journal == nil {
		return nil
	}
	err := m.journal.Close(ctx, clean && !m.unavailable && !m.interrupted && len(m.pending) == 0)
	failed := m.unavailable
	m.unavailable = true
	if failed {
		return errors.Join(ErrGateStorage, err)
	}
	if err != nil {
		return fmt.Errorf("close risk gate: %w", err)
	}
	return nil
}

func (m *Manager) checkpoint() riskstore.Checkpoint {
	return riskstore.Checkpoint{Interrupted: m.interrupted, Pending: maps.Clone(m.pending), Latch: m.latch, Breaches: m.failureCount, Cooldown: m.cooldownUntil, Revision: m.revision}
}

// This is called by state-changing operations only. A single execution
// can cause more than one breach; persist their final combined outcome.
func (m *Manager) commitGateLocked(previous riskstore.Checkpoint) {
	if reflect.DeepEqual(previous, m.checkpoint()) || m.unavailable {
		return
	}
	if previous.Latch != m.latch || !previous.Cooldown.Equal(m.cooldownUntil) {
		m.generation++
	}
	m.revision = uuid.NewString()
	if m.journal == nil {
		return
	}
	// The submitting request may have ended. A lost checkpoint must not
	// reopen the gate, including after an unclean process restart.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := m.journal.Save(ctx, m.checkpoint()); err != nil {
		m.unavailable = true
	}
}

func (m *Manager) activeLocked(now time.Time) error {
	switch {
	case m.unavailable:
		return ErrGateStorage
	case m.latch != "":
		return ErrKillSwitchEngaged
	case len(m.pending) > 0:
		return ErrProjectionPending
	case now.Before(m.cooldownUntil):
		return ErrCircuitBreakerOpen
	default:
		return nil
	}
}

func (m *Manager) active() error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.activeLocked(time.Now())
}

func (m *Manager) stateLocked() State {
	now := time.Now()
	var s State
	if m.lastDenial != nil {
		d := *m.lastDenial
		s.LastDenial = &d
	}
	s.Reservations, s.PendingProjections = len(m.orders), len(m.pending)
	for _, o := range m.orders {
		if !o.confirmed {
			s.Unconfirmed++
		}
	}
	s.Cause, s.Revision, s.BreachCount = "active", m.revision, m.failureCount
	switch {
	case m.unavailable:
		s.Halted, s.Cause = true, "unavailable"
	case m.latch != "":
		s.Halted, s.Cause = true, m.latch
	case len(m.pending) > 0:
		s.Halted, s.Cause = true, "projecting"
	case now.Before(m.cooldownUntil):
		until := m.cooldownUntil.UTC()
		s.Halted, s.CircuitBreakerOpen, s.Cause, s.CooldownUntil = true, true, "cooldown", &until
	case !m.cooldownUntil.IsZero():
		s.BreachCount = 0
	}
	return s
}

// Snapshot reads configured limits and the effective halt together. Query
// traffic never changes the next breach decision.
func (m *Manager) Snapshot() (schema.RiskConfig, State) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.limits.Config(), m.stateLocked()
}

// KillSwitchStatus includes temporary and fail-closed storage stops.
func (m *Manager) KillSwitchStatus() (bool, string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.unavailable {
		return true, ErrGateStorage.Error()
	}
	if m.activeLocked(time.Now()) == nil {
		return false, ""
	}
	return true, m.killReason
}

// HaltOrders latches a gateway-wide stop. Already dispatched orders,
// execution reports and reconciliation continue independently.
func (m *Manager) HaltOrders() (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	before := m.checkpoint()
	// A repeated halt is a fresh operator intent and supersedes any
	// concurrently reviewed resume, even when the gate is already latched.
	before.Revision = ""
	if m.latch == "" {
		if !m.cooldownUntil.IsZero() && !time.Now().Before(m.cooldownUntil) {
			m.failureCount = 0
		}
		m.latch, m.killReason, m.cooldownUntil = "manual", "manual", time.Time{}
	}
	m.commitGateLocked(before)
	if m.unavailable {
		return m.stateLocked(), ErrGateStorage
	}
	return m.stateLocked(), nil
}

// ResumeOrders resets exactly the reviewed latch and its breach count.
// Changing limits or observing an elapsed timer cannot clear a latch.
func (m *Manager) ResumeOrders(revision string) (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unavailable {
		return m.stateLocked(), ErrGateStorage
	}
	if revision != m.revision {
		return m.stateLocked(), ErrGateChanged
	}
	if m.latch == "" || m.interrupted || len(m.pending) > 0 {
		return m.stateLocked(), ErrInvalidResume
	}
	before := m.checkpoint()
	m.latch, m.killReason, m.failureCount, m.cooldownUntil = "", "", 0, time.Time{}
	m.commitGateLocked(before)
	if m.unavailable {
		return m.stateLocked(), ErrGateStorage
	}
	return m.stateLocked(), nil
}

// BeforeDispatch fences the gap between a risk reservation and release to
// the provider. A stop followed by a resume still invalidates work in flight.
func (m *Manager) BeforeDispatch(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.checkDispatchLocked(ctx, id)
}

func (m *Manager) checkDispatchLocked(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("dispatch canceled: %w", err)
	}
	if err := m.activeLocked(time.Now()); err != nil {
		return err
	}
	o := m.orders[id]
	if o == nil || o.generation != m.generation {
		return ErrReservationChanged
	}
	if m.journal != nil {
		if err := m.verifyWriterLocked(ctx); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("dispatch canceled: %w", err)
	}
	return ageBound("signal", time.Now(), o.signal.At, m.limits.PreTrade.MaxSignalAge)
}

// VerifyWriter checks that this process still owns the durable account
// projection. An operator halt is a trading decision, not a transfer ban.
func (m *Manager) VerifyWriter(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.verifyWriterLocked(ctx)
}

func (m *Manager) verifyWriterLocked(ctx context.Context) error {
	if m.unavailable || m.interrupted || m.journal == nil {
		return ErrGateStorage
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("verify writer: %w", err)
	}
	probe, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := m.journal.Verify(probe, m.revision); err != nil {
		m.unavailable = true
		return ErrGateStorage
	}
	return nil
}

// Generation is captured before waiting for a pool slot or a rate token.
func (m *Manager) Generation() uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.generation
}

// RememberReceipt keeps a placement ID separate from acknowledgement.
// When its row update failed, save the ID with the projection barrier so
// that another order's report cannot impersonate it after a restart.
func (m *Manager) RememberReceipt(id, external string, saved bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if order := m.orders[id]; order != nil {
		order.external = external
	}
	if saved {
		return
	}
	defer m.commitGateLocked(m.checkpoint())
	if len(m.pending) == 0 {
		m.generation++
	}
	pending := m.pending[id]
	pending.Receipt = external
	pending.NeedsLookup = true
	m.pending[id] = pending
}

// PendingReceipt is required in addition to the stored order ID until
// the receipt has been confirmed or projected.
func (m *Manager) PendingReceipt(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.pending[id].Receipt
}

// CandidateID is the unverified ID of a report seen before storage was
// available. It must not be used as the target of an authenticated lookup.
func (m *Manager) CandidateID(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.pending[id].Candidate
}

// ResolveCandidate discards evidence derived from an ID proven to
// identify another order. Only an authenticated lookup may replace it;
// the debit remains held until projection commits.
func (m *Manager) ResolveCandidate(id, candidate, verified string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.pending[id]
	o := m.orders[id]
	if o == nil || o.external != "" || p.Receipt != "" || p.Candidate != candidate {
		return
	}
	defer m.commitGateLocked(m.checkpoint())
	var blocked riskstore.Projection
	blocked.NeedsLookup, blocked.LocalRejection = true, p.LocalRejection
	blocked.Disproved = candidate
	blocked.Receipt, o.external = verified, verified
	m.pending[id] = blocked
}

// LookupFence changes whenever another report requires verification.
// A private read started earlier cannot vouch for a later conflict.
func (m *Manager) LookupFence(id string) uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if o := m.orders[id]; o != nil {
		return o.conflicts
	}
	return 0
}

// RequireLookup retains an unverified order without accepting the
// conflicting report as proof of a fill or a terminal state.
func (m *Manager) RequireLookup(key orderstore.Key) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o := m.orders[key.ClientOrderID]
	if o == nil || o.symbol != key.Symbol || o.provider != key.Provider {
		return
	}
	defer m.commitGateLocked(m.checkpoint())
	if len(m.pending) == 0 {
		m.generation++
	}
	o.conflicts++
	pending := m.pending[key.ClientOrderID]
	pending.NeedsLookup = true
	m.pending[key.ClientOrderID] = pending
}

// ProjectionPending blocks new orders while a durable execution event's
// transaction result is not known. A clean restart cannot erase the gap.
func (m *Manager) ProjectionPending(key orderstore.Key, report schema.ExecReportPayload, validated bool) {
	clientID := report.ClientOrderID
	m.mu.Lock()
	defer m.mu.Unlock()
	o, exists := m.orders[clientID]
	if !exists || o.provider != key.Provider || o.symbol != key.Symbol {
		return
	}
	o.conflicts++
	if !validated {
		// A failed BEGIN or row lock can precede database validation. The
		// live reservation still supplies the original, immutable terms.
		var terms orderstore.Progress
		terms.Quantity, terms.Side, terms.ExternalReference = o.quantity.String(), string(o.side), o.external
		terms.Type = string(schema.OrderTypeMarket)
		if !o.market {
			terms.Type = string(schema.OrderTypeLimit)
			if o.limitPx.IsPositive() {
				terms.Price = o.limitPx.String()
			}
		}
		validated = terms.Accepts(report)
		if qty, ok := funds.Amount(report.FilledQuantity); ok && qty.LessThan(o.filled) {
			validated = false
		}
	}
	defer m.commitGateLocked(m.checkpoint())
	if len(m.pending) == 0 {
		m.generation++
	}
	want := m.pending[clientID]
	// Even when BEGIN fails, a previously committed price is not up for
	// revision. Validate every covered prefix before accepting a new bound.
	if o.filled.IsPositive() {
		want.Quantity = decimal.Max(want.Quantity, o.filled)
		next := make(map[string]string, len(want.Boundaries)+len(o.boundaries))
		maps.Copy(next, want.Boundaries)
		maps.Copy(next, o.boundaries)
		want.Boundaries = next
	}
	if validated && (want.Receipt == "" || want.Receipt == report.ExchangeOrderID) && (want.Candidate == "" || want.Candidate == report.ExchangeOrderID) {
		boundaries, agrees := orderstore.MergeFills(want.Boundaries, report)
		n, ok := funds.Amount(report.FilledQuantity)
		if agrees && (!ok || !report.State.Terminal() || !n.LessThan(want.Quantity)) {
			want.Boundaries = boundaries
			if last, present := funds.Amount(report.LastQuantity); present && last.IsPositive() {
				if _, known := want.TradeEnds[n.String()]; !known {
					ends := make(map[string]time.Time, len(want.TradeEnds)+1)
					maps.Copy(ends, want.TradeEnds)
					ends[n.String()] = report.Timestamp
					want.TradeEnds = ends
				}
			}
			want.Quantity = decimal.Max(want.Quantity, n)
			want.Terminal = want.Terminal || report.State.Terminal()
			if o.external == "" {
				want.Candidate = report.ExchangeOrderID
			}
		} else {
			want.NeedsLookup = true
		}
	} else {
		want.NeedsLookup = true
	}
	m.pending[clientID] = want
}

// LocalRejectionPending is reserved for definite rejection, never a
// transport timeout. Replay can then finish only the local state change.
func (m *Manager) LocalRejectionPending(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	order := m.orders[id]
	if order == nil || order.confirmed {
		return
	}
	defer m.commitGateLocked(m.checkpoint())
	if len(m.pending) == 0 {
		m.generation++
	}
	item := m.pending[id]
	item.LocalRejection = true
	m.pending[id] = item
}

// IsLocalRejection requires both durable evidence of a definite rejection
// and no observed acceptance, fill or conflicting terminal result.
func (m *Manager) IsLocalRejection(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	item := m.pending[id]
	o := m.orders[id]
	return o != nil && !o.confirmed && item.LocalRejection && !item.Terminal && !item.Quantity.IsPositive()
}

// TerminalCoversPending checks a validated fill lower bound even if
// committing that fill failed. Untrusted mismatched reports never raise it.
func (m *Manager) TerminalCoversPending(id, filled, average string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p := m.pending[id]
	if !p.Quantity.IsPositive() {
		return true
	}
	n, ok := funds.Amount(filled)
	if !ok || n.LessThan(p.Quantity) {
		return false
	}
	var cumulative schema.ExecReportPayload
	cumulative.FilledQuantity, cumulative.AvgFillPrice = filled, average
	_, consistent := orderstore.MergeFills(p.Boundaries, cumulative)
	return consistent
}

// PendingEvidence returns an independent snapshot of a projection so
// the transaction can reconcile its prices, trade times and identity.
func (m *Manager) PendingEvidence(id string) riskstore.Projection {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := m.pending[id]
	result.Boundaries = maps.Clone(result.Boundaries)
	result.TradeEnds = maps.Clone(result.TradeEnds)
	return result
}

func recordBoundary(p *riskstore.Projection, size decimal.Decimal, average string) {
	p.Quantity = decimal.Max(p.Quantity, size)
	if average == "" {
		return
	}
	// Checkpoints own immutable snapshots, including nested evidence.
	next := make(map[string]string, len(p.Boundaries)+1)
	maps.Copy(next, p.Boundaries)
	next[size.String()] = average
	p.Boundaries = next
}

// PendingIDs includes projections whose database rows may already be
// terminal after a lost COMMIT response. Never rely on open orders alone.
func (m *Manager) PendingIDs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.pending))
	for k := range m.pending {
		ids = append(ids, k)
	}
	return ids
}

// Interrupt latches a failure to hand off accepted account messages.
// This notification is synchronous, not subject to log channel capacity.
func (m *Manager) Interrupt() {
	m.mu.Lock()
	defer m.mu.Unlock()
	before := m.checkpoint()
	before.Revision = ""
	if m.latch == "" {
		m.latch, m.killReason, m.cooldownUntil = "interrupted", "account handoff interrupted", time.Time{}
	}
	m.commitGateLocked(before)
}
