// Package lab coordinates virtual trading. Its dependencies expose a public
// archive, a read-only revision resolver and a simulation-only repository.
// No real order router or private credentials can be supplied.
package lab

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	json "github.com/goccy/go-json"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/app/lambda/strategies"
	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/simulation"
)

// Resolver freezes the active revision once, before queueing.
type Resolver func(string) (js.ModuleResolution, error)

// Service exposes backtests and paper sessions over a shared virtual book.
type Service struct {
	archive    *archive.Archive
	repository simulation.Repository
	resolve    Resolver
	mu         sync.RWMutex
	active     map[string]*run
}

// New builds the local laboratory without a provider catalog.
func New(a *archive.Archive, repo simulation.Repository, resolve Resolver) *Service {
	s := new(Service)
	s.archive, s.repository, s.resolve, s.active = a, repo, resolve, make(map[string]*run)
	return s
}

// Limits bound the in-memory trace, not the size of the on-disk archive.
const (
	maxEvents = 250000
	maxLogs   = 200
)

type run struct {
	mu           sync.Mutex
	meta         simulation.Report
	engine       *simulation.Engine
	vm           *js.Sandbox
	inputs       hash.Hash
	logger       runLog
	data         *archive.Archive
	refs         references
	now          func() time.Time
	lastID       int64
	quietThrough int64
	live         context.Context
	paperEnd     int64 // Exclusive; the live feed has ended even if the final value is pending.
	gapOpen      bool
}

type runLog struct {
	mu    sync.Mutex
	lines []string
	count int
}

func (l *runLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.count++
	if len(l.lines) < maxLogs {
		l.lines = append(l.lines, strings.TrimSuffix(string(p), "\n"))
	}
	return len(p), nil
}

func validateMode(mode string, request simulation.Request) error {
	w := request.Window
	if w.Key == "" || request.Config == nil || request.Selector == "" {
		return fmt.Errorf("market, selector and config required")
	}
	if _, present := request.Config["dry_run"]; present {
		return fmt.Errorf("dry_run is not a simulation parameter")
	}
	if schema.ContainsSecrets(request.Config) {
		return fmt.Errorf("remove credential fields from simulation config")
	}
	if w.Feed != market.Trades && w.Feed != market.Aggregates && w.Feed != market.Bars {
		return fmt.Errorf("select trade data or closed candles")
	}
	switch mode {
	case "backtest":
		if err := w.Validate(); err != nil {
			return fmt.Errorf("backtest range: %w", err)
		}
	case "paper":
		if w.Feed == market.Bars || w.From != 0 || w.To != 0 {
			return fmt.Errorf("paper sessions require live trades, without a historical range")
		}
	default:
		return fmt.Errorf("unknown simulation mode")
	}
	return nil
}

// Scenario holds validated inputs. Each start owns a separate isolated book.
type Scenario struct {
	mode     string
	window   market.Window
	register func(id string) archive.Work
}

// Start publishes the live snapshot before exposing its ID. It waits for
// registration, not for script initialization, I/O or simulation completion.
func (s *Scenario) Start(jobs *archive.Jobs, launchID string) (archive.Job, error) {
	job, err := jobs.Start(s.mode, s.window, launchID, s.register)
	if err != nil {
		return job, fmt.Errorf("start simulation: %w", err)
	}
	return job, nil
}

// ErrListingChanged prevents a reviewed simulation from silently using different terms.
var ErrListingChanged = errors.New("instrument terms changed; reload and review them again")

// Prepare validates immutable inputs and returns a worker for the selected mode.
func (s *Service) Prepare(ctx context.Context, mode string, request simulation.Request, observedAt int64) (*Scenario, error) {
	if err := validateMode(mode, request); err != nil {
		return nil, err
	}
	item, err := s.archive.Store.Instrument(ctx, request.Window.Key)
	if err != nil {
		return nil, fmt.Errorf("read market: %w", err)
	}
	if observedAt != item.Observed {
		return nil, ErrListingChanged
	}
	if !item.Supports(request.Window.Feed) {
		return nil, fmt.Errorf("market does not provide this feed")
	}
	if mode == "paper" && !item.Live(time.Now().UnixMilli()) {
		return nil, fmt.Errorf("current listing is not trading")
	}
	request.Config = schema.CloneMap(request.Config)
	item = item.Clone()
	newBook, err := simulation.Prepare(item, request.Parameters)
	if err != nil {
		return nil, fmt.Errorf("book: %w", err)
	}
	selected, err := s.resolve(request.Selector)
	if err != nil {
		return nil, fmt.Errorf("strategy selector: %w", err)
	}
	module := selected.Module
	if request.Contract != 0 && int32(request.Contract) != module.Contract {
		return nil, js.ErrContractChanged
	}
	request.Contract = schema.ScriptContract(module.Contract)
	if err := strategies.ValidateSettings(module.Metadata, module.Contract, request.Config); err != nil {
		return nil, fmt.Errorf("simulation configuration: %w", err)
	}
	events := module.Metadata.Events
	if !slices.Contains(events, schema.EventTypeTrade) && !slices.Contains(events, schema.EventTypeTicker) &&
		(request.Window.Feed != market.Bars || !slices.Contains(events, schema.EventTypeKlineSummary)) {
		return nil, fmt.Errorf("strategy has no handlers for this feed")
	}
	for _, setting := range module.Metadata.Config {
		if setting.Required {
			if value, present := request.Config[setting.Name]; !present || value == nil {
				return nil, fmt.Errorf("required setting %s missing", setting.Name)
			}
		}
	}
	return &Scenario{mode: mode, window: request.Window, register: func(id string) archive.Work {
		r := new(run)
		r.engine, r.inputs, r.data, r.now = newBook(), sha256.New(), s.archive, time.Now
		r.meta.Instrument, r.meta.Request, r.meta.ModelVersion = item, request, simulation.Version
		r.meta.Gaps = []market.Span{}
		h := &r.meta.Header
		h.Mode, h.Key, h.Feed, h.ID = mode, item.Key, request.Window.Feed, id
		h.Started, h.State = time.Now().UnixMilli(), "starting"
		h.Strategy, h.Tag, h.Hash = selected.Name, selected.Tag, selected.Hash
		s.mu.Lock()
		s.active[id] = r
		s.mu.Unlock()
		return func(ctx context.Context, notify archive.Progress) (archive.Report, error) {
			defer func() { s.mu.Lock(); delete(s.active, id); s.mu.Unlock() }()
			result, runErr := r.execute(ctx, module, notify)
			// Publish the non-cancellable phase before taking the final
			// snapshot. Persistence cannot be interrupted by a stop request.
			if notify != nil {
				saving := result
				saving.State, saving.Message = "saving", ""
				notify(saving)
			}
			report := r.finish(result, runErr)
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if err := s.repository.Save(saveCtx, report); err != nil {
				if errors.Is(err, simulation.ErrSaveUnverified) {
					result.State, result.Message = "save_unverified", simulation.ErrSaveUnverified.Error()
					return result, nil
				}
				return result, fmt.Errorf("could not save simulation %s", id)
			}
			result.State = report.Header.State
			result.Message = report.Message
			return result, runErr
		}
	}}, nil
}

func (r *run) execute(ctx context.Context, module *js.Module, notify archive.Progress) (archive.Report, error) {
	var empty archive.Report
	request := r.meta.Request
	start := request.Window.From
	if r.meta.Header.Mode == "paper" {
		start = r.meta.Header.Started
	}
	vm, err := js.NewSandbox(ctx, module, request.Config, r.meta.Instrument, r.engine, start, int64(request.Seed), log.New(&r.logger, "", 0))
	if err != nil {
		return empty, fmt.Errorf("start virtual strategy: %w", err)
	}
	r.mu.Lock()
	r.vm = vm
	r.meta.Header.State = "running"
	r.mu.Unlock()
	defer vm.Close()
	if r.meta.Header.Mode == "paper" {
		return r.paper(ctx, notify)
	}
	return r.backtest(ctx, notify)
}

func (r *run) finish(result archive.Report, err error) simulation.Report {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := &r.meta.Header
	h.Finished = r.now().UnixMilli()
	if h.Mode == "paper" && r.paperEnd == 0 {
		r.paperEnd = h.Finished + 1
	}
	wasSettling := h.State == "settling"
	h.State = "complete"
	switch {
	case errors.Is(err, context.Canceled):
		h.State = "stopped"
		if wasSettling {
			r.meta.Message = "Trading ended before the final settlement value was confirmed. This simulation is unsettled."
		}
	case err != nil:
		h.State = "failed"
		r.meta.Message = err.Error()
	case len(result.Gaps) > 0 || len(r.meta.Gaps) > 0 || r.meta.Message != "":
		h.State = "partial"
	}
	if len(result.Gaps) > 0 && len(r.meta.Gaps) == 0 {
		r.meta.Gaps = result.Gaps
	}
	end := h.Last
	if h.Mode == "backtest" && err == nil && r.engine.Halted() == "" {
		end = r.meta.Request.Window.To
	} else if h.Mode == "paper" {
		end = h.Finished
	}
	if r.vm != nil {
		end = max(end, r.vm.Time())
	}
	r.engine.CancelAll(end, "session_end")
	report := r.snapshotLocked()
	// The final header belongs to the immutable stored report. A GET
	// concurrent with Save must not treat a failed or pending commit as final.
	h.Finished, h.State = 0, "saving"
	return report
}

func (r *run) snapshotLocked() simulation.Report {
	report := r.meta
	report.Instrument = report.Instrument.Clone()
	report.Request.Config = schema.CloneMap(report.Request.Config)
	report.InputHash = fmt.Sprintf("sha256:%x", r.inputs.Sum(nil))
	report.Gaps = r.gapsLocked()
	report.References = append([]market.Point{}, report.References...)
	r.logger.mu.Lock()
	report.Logs = append([]string{}, r.logger.lines...)
	report.LogCount = r.logger.count
	r.logger.mu.Unlock()
	report.Result = r.engine.Snapshot()
	report.Header = r.headerLocked()
	return report
}

func (r *run) headerLocked() simulation.Header {
	h := r.meta.Header
	b := r.engine.Balance()
	h.Equity, h.PNL = b.Equity, b.PNL
	h.Currency = r.meta.Instrument.Settle
	if h.Currency == "" {
		h.Currency = r.meta.Instrument.Quote
	}
	h.Orders, h.Fills = r.engine.Counts()
	h.Drawdown = r.engine.MaxDrawdown()
	h.State = r.stateLocked()
	return h
}

// Tasks distinguishes public feed progress from simulation readiness. A run
// is registered before its job becomes visible and remains registered until
// after saving is published. Capture both identities together so completing
// a slow save cannot turn an old "streaming" receipt into a trading state.
func (s *Service) Tasks(queue *archive.Jobs) []archive.Job {
	s.mu.RLock()
	jobs := queue.List()
	runs := maps.Clone(s.active)
	s.mu.RUnlock()
	for n := range jobs {
		job := &jobs[n]
		r := runs[job.ID]
		if r == nil || job.Finished != 0 || job.State == "saving" {
			continue
		}
		r.mu.Lock()
		job.State, job.FeedState = r.stateLocked(), r.meta.Header.FeedState
		r.mu.Unlock()
	}
	return jobs
}

func (r *run) stateLocked() string {
	h := r.meta.Header
	if h.Finished == 0 && h.Mode == "paper" && h.State == "running" {
		switch {
		case h.Last == 0:
			h.State = "waiting"
		case r.live == nil || r.live.Err() != nil:
			h.State = "suspended"
		case r.now().UnixMilli()-h.Last > r.meta.Request.Parameters.MaxAge:
			h.State = "stale"
		}
	}
	if halted := r.engine.Halted(); halted != "" && halted != "settled" && h.State != "failed" && h.State != "saving" {
		h.State = "halted"
	}
	return h.State
}

// Export returns the immutable, gzipped JSON document of a finished run.
// A running book has no immutable document yet; use Get for a live snapshot.
func (s *Service) Export(ctx context.Context, id string) ([]byte, error) {
	s.mu.RLock()
	active := s.active[id] != nil
	s.mu.RUnlock()
	if active {
		return nil, nil
	}
	body, err := s.repository.Gzip(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read simulation export: %w", err)
	}
	return body, nil
}

// Get returns an isolated live snapshot or a persisted final report.
func (s *Service) Get(ctx context.Context, id string) (simulation.Report, error) {
	s.mu.RLock()
	r := s.active[id]
	s.mu.RUnlock()
	if r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.snapshotLocked(), nil
	}
	report, err := s.repository.Load(ctx, id)
	if err != nil {
		return report, fmt.Errorf("load simulation: %w", err)
	}
	return report, nil
}

// List snapshots the in-flight identities before reading persisted summaries.
// A run can finish during that read. The store excludes those same IDs so the
// handoff can neither lose a result nor count one twice.
func (s *Service) List(ctx context.Context, search simulation.Search) (simulation.Index, error) {
	s.mu.RLock()
	runs := slices.Collect(maps.Values(s.active))
	s.mu.RUnlock()
	active := make([]simulation.Header, 0, len(runs))
	for _, r := range runs {
		r.mu.Lock()
		h := r.headerLocked()
		r.mu.Unlock()
		active = append(active, h)
	}
	page, err := s.repository.List(ctx, search, active)
	if err != nil {
		return simulation.Index{}, fmt.Errorf("simulation list: %w", err)
	}
	return page, nil
}

// Hash only input facts, not local download times, UI settings or job IDs.
func (r *run) hashPoint(feed string, p market.Point) error {
	p.Received = 0
	raw, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("encode simulation observation: %w", err)
	}
	_, _ = fmt.Fprintf(r.inputs, "%s\x00%s\n", feed, raw)
	return nil
}
