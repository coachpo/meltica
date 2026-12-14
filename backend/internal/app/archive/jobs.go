package archive

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/google/uuid"
)

// Job is a local task status. Discovery, observation and simulation never
// imply permission to place an order on an exchange.
type Job struct {
	FeedState string        `json:"feedState,omitempty"`
	LaunchID  string        `json:"launchId,omitempty"`
	ID        string        `json:"id"`
	Kind      string        `json:"kind"`
	Window    market.Window `json:"window"`
	Started   int64         `json:"started"`
	Updated   int64         `json:"updated"`
	Finished  int64         `json:"finished,omitempty"`
	Report
}

// Work runs under the lifetime of the gateway, outside HTTP request locks.
type Work func(ctx context.Context, notify Progress) (Report, error)

// Background adapts a worker with no separate resource to publish.
func Background(work Work) func(string) Work {
	return func(string) Work { return work }
}

// An admission is reserved before registration so duplicate work cannot
// start. It becomes visible only once its own detail endpoint is ready.
type admission struct {
	Job
	ready bool
}

// Jobs owns the gateway's public-data workers and cancellation handles.
type Jobs struct {
	mu       sync.Mutex
	ctx      context.Context
	entries  map[string]admission
	active   map[string]context.CancelFunc
	finished []string
	wg       sync.WaitGroup
	closed   bool
}

// NewJobs binds task lifetimes to the gateway.
func NewJobs(ctx context.Context) *Jobs {
	jobs := new(Jobs)
	jobs.ctx, jobs.entries, jobs.active = ctx, make(map[string]admission), make(map[string]context.CancelFunc)
	return jobs
}

// Start rejects duplicate recorders and overlapping tasks of the same kind
// on a series. A retry after interruption uses the durable coverage ledger.
// A nonempty launch ID is public correlation data and cannot be reused
// while an active or recent task still bears it. It is not a durable key.
// Registration runs once, without the queue lock, before the job is public.
func (j *Jobs) Start(kind string, w market.Window, launchID string, register func(id string) Work) (Job, error) {
	var job Job
	visible := make(chan struct{})
	j.mu.Lock()
	if err := j.check(kind, w, launchID); err != nil {
		j.mu.Unlock()
		return job, err
	}
	job.ID, job.Kind, job.Window, job.LaunchID = uuid.NewString(), kind, w, launchID
	job.Started = time.Now().UnixMilli()
	job.Updated, job.State = job.Started, "queued"
	ctx, stop := context.WithCancel(j.ctx)
	id := job.ID
	j.entries[id], j.active[id] = admission{Job: job, ready: false}, stop
	j.wg.Go(func() {
		defer stop()
		work := register(id)
		j.mu.Lock()
		j.entries[id] = admission{Job: job, ready: true}
		j.mu.Unlock()
		close(visible)
		j.execute(ctx, id, work)
	})
	j.mu.Unlock()
	<-visible
	return job, nil
}

func (j *Jobs) check(kind string, w market.Window, launchID string) error {
	if j.closed || j.ctx.Err() != nil {
		return fmt.Errorf("gateway is stopping")
	}
	if launchID != "" {
		for _, task := range j.entries {
			if task.LaunchID == launchID {
				return errors.New("launch id already in use; check the original task")
			}
		}
	}
	for id := range j.active {
		if current := j.entries[id]; current.Kind == kind && current.Window.Series == w.Series {
			if !current.ready {
				return errors.New("job is starting for this series")
			}
			return fmt.Errorf("job %s is already active for this series", id)
		}
	}
	return nil
}

func (j *Jobs) execute(ctx context.Context, id string, work Work) {
	update := func(r Report, done bool) {
		j.mu.Lock()
		defer j.mu.Unlock()
		current := j.entries[id]
		current.Report, current.Updated = r, time.Now().UnixMilli()
		if done {
			// A backtest Latest can point into an entire page of observations.
			// Keep the receipt, not the page, for the remaining history slots.
			if r.Latest != nil {
				last := *r.Latest
				current.Latest = &last
			}
			current.Finished = current.Updated
			delete(j.active, id)
			j.finished = append(j.finished, id)
			if len(j.finished) > 64 {
				delete(j.entries, j.finished[0])
				j.finished = j.finished[1:]
			}
		}
		j.entries[id] = current
	}
	r, err := work(ctx, func(r Report) { update(r, false) })
	switch {
	case errors.Is(err, context.Canceled):
		// A deliberately stopped simulation can carry a durable explanation
		// (notably an unsettled expiry). Discard stale transport diagnostics.
		if r.State != "stopped" {
			r.Message = ""
		}
		r.State = "stopped"
	case err != nil:
		r.State, r.Message = "failed", err.Error()
	case r.State != "partial" && r.State != "expired" && r.State != "halted" && r.State != "save_unverified":
		r.State = "complete"
	}
	update(r, true)
}

// List returns recent tasks newest-first, including the last observed point.
func (j *Jobs) List() []Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]Job, 0, len(j.entries))
	for _, entry := range j.entries {
		if entry.ready {
			out = append(out, entry.Job)
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Started == out[b].Started {
			return out[a].ID < out[b].ID
		}
		return out[a].Started > out[b].Started
	})
	return out
}

// ErrSaving means the worker is persisting its final result, not trading.
var ErrSaving = errors.New("simulation is saving its result and can no longer be stopped")

// Stop requests cancellation. A finished status is published after cleanup.
// The final save is deliberately independent of the worker context.
func (j *Jobs) Stop(id string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	cancel, ok := j.active[id]
	if !ok {
		return errors.New("active task not found")
	}
	if j.entries[id].State == "saving" {
		return ErrSaving
	}
	cancel()
	return nil
}

// Close prevents new jobs and joins workers before their database closes.
func (j *Jobs) Close() {
	j.mu.Lock()
	j.closed = true
	for _, cancel := range j.active {
		cancel()
	}
	j.mu.Unlock()
	j.wg.Wait()
}
