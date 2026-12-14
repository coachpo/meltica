package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/outboxstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	json "github.com/goccy/go-json"
)

// Time the original store, including acquisition, SQL and result decoding.
// Outbox calls for reports and order denials can overlap the market stream.
type flowOutbox struct {
	outboxstore.Store
	mu            sync.Mutex
	enqueue, mark []time.Duration
}

func (s *flowOutbox) Enqueue(ctx context.Context, events ...outboxstore.Event) ([]int64, error) {
	start := time.Now()
	record, err := s.Store.Enqueue(ctx, events...)
	took := time.Since(start)
	s.mu.Lock()
	s.enqueue = append(s.enqueue, took)
	s.mu.Unlock()
	return record, err
}
func (s *flowOutbox) MarkDelivered(ctx context.Context, ids ...int64) error {
	start := time.Now()
	err := s.Store.MarkDelivered(ctx, ids...)
	took := time.Since(start)
	s.mu.Lock()
	s.mark = append(s.mark, took)
	s.mu.Unlock()
	return err
}
func (s *flowOutbox) summary(data map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data["enqueue"], data["mark"] = percentiles(s.enqueue), percentiles(s.mark)
	var d time.Duration
	for _, xs := range [][]time.Duration{s.enqueue, s.mark} {
		for _, v := range xs {
			d += v
		}
	}
	data["outboxMs"] = d.Milliseconds()
}

// Measure around the real Publish, which includes the durable handoff.
// The dispatcher histogram ends before that call and cannot replace this.
type flowBus struct {
	eventbus.Bus
	probe                           *flowProbe
	queues                          []*eventbus.Subscription
	done, reports, fanout, failures atomic.Int64
}

func (bus *flowBus) Subscribe(ctx context.Context, typ schema.EventType) (eventbus.SubscriptionID, *eventbus.Subscription, error) {
	id, ch, err := bus.Bus.Subscribe(ctx, typ)
	if typ == schema.EventTypeTrade && err == nil {
		bus.queues = append(bus.queues, ch)
	}
	return id, ch, err
}
func (bus *flowBus) backlog() int {
	n := 0
	for _, ch := range bus.queues {
		n = max(n, ch.Pending())
	}
	return n
}
func (bus *flowBus) Publish(ctx context.Context, e *schema.Event) error {
	kind, seq, at := e.Type, e.SeqProvider, e.IngestTS
	now := time.Now()
	err := bus.Bus.Publish(ctx, e)
	if kind == schema.EventTypeTrade && errors.Is(err, eventbus.ErrFanout) {
		bus.fanout.Add(1)
	} else if err != nil {
		bus.failures.Add(1)
	}
	if kind == schema.EventTypeTrade {
		p := bus.probe
		if seq <= uint64(len(p.released)) {
			p.ingress = append(p.ingress, now.Sub(at))
			p.durable = append(p.durable, time.Since(now))
			p.subPeak = max(p.subPeak, bus.backlog())
		}
		bus.done.Add(1)
	} else if kind == schema.EventTypeExecReport {
		bus.probe.reports = append(bus.probe.reports, time.Since(at))
		bus.reports.Add(1)
	}
	return err
}

func (bus *flowBus) PublishTrades(ctx context.Context, events []*schema.Event) []error {
	now := time.Now()
	for _, e := range events {
		bus.probe.ingress = append(bus.probe.ingress, now.Sub(e.IngestTS))
	}
	results := bus.Bus.(eventbus.TradePublisher).PublishTrades(ctx, events)
	elapsed := time.Since(now)
	for _, err := range results {
		if errors.Is(err, eventbus.ErrFanout) {
			bus.fanout.Add(1)
		} else if err != nil {
			bus.failures.Add(1)
		}
		bus.probe.durable = append(bus.probe.durable, elapsed)
	}
	bus.probe.subPeak = max(bus.probe.subPeak, bus.backlog())
	bus.done.Add(int64(len(events)))
	return results
}

type flowProbe struct {
	released                                      []time.Time
	offered, ingress, durable, scheduled, reports []time.Duration
	callback                                      [][]time.Duration
	latest                                        []int
	peak, subPeak                                 int
	complete                                      chan struct{}
	violation                                     string
}

func newFlowProbe(n, slots int) *flowProbe {
	f := &flowProbe{
		released: make([]time.Time, n), offered: make([]time.Duration, n), scheduled: make([]time.Duration, 0, n),
		ingress: make([]time.Duration, 0, n), durable: make([]time.Duration, 0, n),
		callback: make([][]time.Duration, slots), latest: make([]int, slots), complete: make(chan struct{}, slots),
	}
	for i := range f.callback {
		f.callback[i] = make([]time.Duration, 0, n)
	}
	return f
}

// log.Logger serializes writes; keep the observation in memory. There is
// no file output or blocking I/O in a callback.
func (f *flowProbe) Write(line []byte) (int, error) {
	at := time.Now()
	row := strings.TrimSpace(string(line))
	prefix, rest, _ := strings.Cut(row, " ")
	switch prefix {
	case "end":
		f.complete <- struct{}{}
	case "seen":
		k, s, _ := strings.Cut(rest, " ")
		slot, err := strconv.Atoi(k)
		id, e := strconv.Atoi(s)
		if err != nil || e != nil || slot < 0 || slot >= len(f.latest) || id < 1 || id > len(f.released) || id <= f.latest[slot] {
			f.violation = row
			break
		}
		latency := at.Sub(f.released[id-1])
		f.callback[slot] = append(f.callback[slot], latency)
		if slot == 0 {
			// Pair by provider sequence before taking percentiles. The producer
			// may already be late before attempting to borrow a pooled event.
			f.scheduled = append(f.scheduled, latency+f.offered[id-1])
		}
		f.latest[slot] = id
	}
	return len(line), nil
}

type flowMemory struct {
	ElapsedMS, HeapKiB, InUseKiB, RSSKiB int64
	Goroutines, Queued                   int
}

func (f *flowRig) memory(start time.Time) flowMemory {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	out := flowMemory{ElapsedMS: time.Since(start).Milliseconds(), HeapKiB: int64(m.HeapAlloc / 1024), InUseKiB: int64(m.HeapInuse / 1024), Goroutines: runtime.NumGoroutine(), Queued: len(f.venue.events) + f.bus.backlog()}
	if data, err := os.ReadFile("/proc/self/status"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "VmRSS:") {
				_, _ = fmt.Sscanf(line, "VmRSS: %d", &out.RSSKiB)
				break
			}
		}
	}
	return out
}

func (f *flowRig) observe(start time.Time) func() []flowMemory {
	done := make(chan struct{})
	result := make(chan []flowMemory, 1)
	first := f.memory(start)
	go func() {
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		peak := first
		snapshots := []flowMemory{first}
		for {
			select {
			case <-done:
				result <- append(snapshots, f.memory(start), peak)
				return
			case <-ticker.C:
				s := f.memory(start)
				peak.RSSKiB = max(peak.RSSKiB, s.RSSKiB)
				peak.HeapKiB = max(peak.HeapKiB, s.HeapKiB)
				peak.InUseKiB = max(peak.InUseKiB, s.InUseKiB)
				peak.Goroutines = max(peak.Goroutines, s.Goroutines)
				peak.Queued = max(peak.Queued, s.Queued)
				if s.ElapsedMS-snapshots[len(snapshots)-1].ElapsedMS >= 30000 {
					snapshots = append(snapshots, s)
				}
			}
		}
	}()
	return func() []flowMemory { close(done); return <-result }
}

type flowTimes struct {
	N                  int
	P50, P95, P99, Max int64
}

func percentiles(samples []time.Duration) flowTimes {
	n := len(samples)
	if n == 0 {
		return flowTimes{}
	}
	slices.Sort(samples)
	at := func(k int) int64 { return samples[(n*k-1)/100].Microseconds() }
	return flowTimes{n, at(50), at(95), at(99), at(100)}
}

func (p *flowProbe) report(b *testing.B, r *flowRig, elapsed time.Duration, mem []flowMemory) {
	b.Helper()
	v := r.venue
	total := len(p.released)
	count := make([]int, len(p.callback))
	for i, x := range p.callback {
		count[i] = len(x)
	}
	data := map[string]any{
		"offered": total, "callbacks": count, "lastSeq": p.latest, "elapsedMs": elapsed.Milliseconds(), "fanoutErrors": r.bus.fanout.Load(), "otherErrors": r.bus.failures.Load(), "peakIngress": p.peak, "peakSubscription": p.subPeak,
		"process": mem[:len(mem)-1], "peak": mem[len(mem)-1], "dbWaits": r.db.Stat().EmptyAcquireCount() - r.waits,
		"receipt":          percentiles(p.reports),
		"offeredToPrimary": percentiles(p.scheduled), "schedule": percentiles(p.offered), "dispatcher": percentiles(p.ingress), "publish": percentiles(p.durable),
		"primary": percentiles(p.callback[0]), "last": percentiles(p.callback[len(p.callback)-1]),
		"toAssess": percentiles(v.checks), "toConfirm": percentiles(v.lookup), "dispatch": percentiles(v.sent), "bind": percentiles(v.bound),
	}
	if len(count) > 1 {
		data["peer"] = percentiles(p.callback[1])
	}
	if v.halt {
		data["handler"], data["latch"], data["save"], data["response"], data["deny"] = percentiles(v.handler), percentiles(v.latch), percentiles(v.save), percentiles(v.response), percentiles(v.denied)
	}
	for _, load := range r.load {
		if load.err != nil || load.overlapped == 0 {
			b.Errorf("%s overlap=%d: %v", load.name, load.overlapped, load.err)
		}
		data[load.name] = percentiles(load.latency)
		data[load.name+"Active"] = load.overlapped
	}
	r.outbox.summary(data)
	log, err := json.Marshal(data)
	if err != nil {
		b.Fatal(err)
	}
	b.Logf("FLOW-us %s", log)
	b.ReportMetric(float64(total)/elapsed.Seconds(), "drained/s")
	b.ReportMetric(float64(data["primary"].(flowTimes).P99), "primary-p99-us")
	if p.violation != "" || r.bus.failures.Load() != 0 || v.err != nil {
		b.Fatalf("observation %q, handoff failures %d, venue %v", p.violation, r.bus.failures.Load(), v.err)
	}
	for slot, n := range count {
		if p.latest[slot] != total {
			b.Errorf("slot %d: latest sequence %d, want %d", slot, p.latest[slot], total)
		}
		if n != total {
			b.Errorf("slot %d: %d/%d observations", slot, n, total)
		}
	}
	expected := (total-1)/((total/b.N+2)/3) + 1
	if len(v.sent)+len(v.denied) != expected || len(v.bound) != len(v.sent) || v.halt && len(v.sent) != 0 {
		b.Errorf("expected %d checks, got %d dispatched %d bound %d denied", expected, len(v.sent), len(v.bound), len(v.denied))
	}
	_, state := r.gate.Snapshot()
	if state.Halted || state.Reservations != 0 || state.PendingProjections != 0 {
		b.Errorf("incomplete terminal projection: %+v", state)
	}
	var orders, expired, rejected, undelivered int
	if err := r.db.QueryRow(b.Context(), `SELECT count(*), count(*) FILTER(WHERE state='EXPIRED'),count(*) FILTER(WHERE state='REJECTED'),(SELECT count(*) FROM events_outbox WHERE NOT delivered) FROM orders`).Scan(&orders, &expired, &rejected, &undelivered); err != nil {
		b.Fatal(err)
	}
	if orders != expected || expired != len(v.sent) || rejected != len(v.denied) || undelivered != 0 {
		b.Errorf("orders %d expired %d rejected %d undelivered %d", orders, expired, rejected, undelivered)
	}
}
