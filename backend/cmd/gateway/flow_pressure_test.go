package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/app/lab"
	"github.com/coachpo/meltica/internal/app/lambda/js"
	lr "github.com/coachpo/meltica/internal/app/lambda/runtime"
	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/simulation"
)

// A fixed schedule, not "as fast as possible". If a background operation
// overruns, finish it and account for the tail instead of dropping samples.
type flowLoad struct {
	name       string
	every      time.Duration
	run        func(context.Context, int) error
	latency    []time.Duration
	overlapped int
	err        error
}

func (r *flowRig) startLoad(ctx context.Context, start time.Time, periods int) func() {
	var wg sync.WaitGroup
	until := time.Duration(periods) * time.Second
	for _, load := range r.load {
		wg.Go(func() {
			for next := time.Duration(0); next < until; next += load.every {
				if wait := time.Until(start.Add(next)); wait > 0 {
					select {
					case <-ctx.Done():
						load.err = ctx.Err()
						return
					case <-time.After(wait):
					}
				}
				t := time.Now()
				if t.Sub(start) < until {
					load.overlapped++
				}
				if err := load.run(ctx, len(load.latency)); err != nil {
					load.err = err
					return
				}
				load.latency = append(load.latency, time.Since(t))
			}
		})
	}
	return wg.Wait
}

// The recording, queries, exports and simulations use the same PostgreSQL
// pool as the real-time path. No network market client is installed.
func (r *flowRig) prepareLoad(b *testing.B, sample market.Slice, data *archive.Archive, simulator *lab.Service, jobs *archive.Jobs, manager *lr.Manager) {
	b.Helper()
	ctx := b.Context()
	script, err := os.ReadFile("../../../scripts/fixtures/limit-once.js")
	if err != nil {
		b.Fatal(err)
	}
	loaded, err := manager.UpsertStrategy(ctx, script, js.Upload{})
	if err != nil {
		b.Fatal(err)
	}
	if err := manager.RefreshJavaScriptStrategies(ctx); err != nil {
		b.Fatal(err)
	}
	// The instrument terms are fixed for the test. The sample supplies only
	// timestamps, prices, quantities and sequence evidence.
	scope := market.Scope{Venue: market.Binance, Segment: "SPOT"}
	native := "BTCUSDT"
	if sample.Feed == market.Trades {
		scope.Venue, native = market.OKX, "BTC-USDT"
	}
	item := market.Instrument{Scope: scope, NativeID: native, Key: scope.Identity(native), Base: "BTC", Quote: "USDT", Model: "spot", Category: "spot", State: "live", Tick: "0.01", Minimum: "0.00001", Step: "0.00001", OrderTypes: []string{"LIMIT"}, Feeds: []string{market.Bars, sample.Feed}}
	if sample.Key != "synthetic" && sample.Key != item.Key {
		b.Fatalf("unsupported spot fixture %s", sample.Key)
	}
	capture := item
	capture.NativeID = "CAPTURE"
	capture.Key = scope.Identity(capture.NativeID)
	if err := data.Store.SaveCatalog(ctx, scope, []market.Instrument{item, capture}, 1); err != nil {
		b.Fatal(err)
	}
	window := sample.Window
	window.Key = item.Key
	for rows := sample.Items; len(rows) > 0; {
		n := min(1000, len(rows))
		wrote, err := data.Store.Append(ctx, market.Batch{Series: window.Series, Points: rows[:n]})
		if err != nil || wrote != int64(n) {
			b.Fatalf("seeded %d/%d: %v", wrote, n, err)
		}
		rows = rows[n:]
	}
	if _, err := data.Store.Append(ctx, market.Batch{Series: window.Series, Covered: []market.Span{window.Span}}); err != nil {
		b.Fatal(err)
	}
	req := simulation.Request{Window: window, Selector: loaded.Name + "@" + loaded.Hash, Seed: 7, Config: map[string]any{"size": "0.002", "limit": "48000"},
		Parameters: simulation.Parameters{Cash: "1000", Base: "0", MakerBPS: "1", TakerBPS: "2", HalfSpreadBPS: "1", SlippageBPS: "1", Participation: "20", DataLatency: 100, OrderLatency: 100, MaxAge: 10000, Leverage: 1, MaintenanceBPS: "40", SettlementBPS: "0"}}
	count := int64(len(sample.Items))
	run := func(ctx context.Context) (string, error) {
		plan, err := simulator.Prepare(ctx, "backtest", req, 1)
		if err != nil {
			return "", err
		}
		job, err := plan.Start(jobs, "")
		if err != nil {
			return "", err
		}
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-tick.C:
				for _, state := range jobs.List() {
					if state.ID == job.ID && state.Finished != 0 {
						if state.State != "complete" || state.Received != count {
							return "", fmt.Errorf("report %s with %d/%d: %s", state.State, state.Received, count, state.Message)
						}
						return job.ID, nil
					}
				}
			}
		}
	}
	id, err := run(ctx)
	if err != nil {
		b.Fatal(err)
	}
	report, err := simulator.Export(ctx, id)
	if err != nil || len(report) == 0 {
		b.Fatalf("no stored report: %v", err)
	}
	digest := sha256.Sum256(report)
	b.Logf("pressure: %d observations, %d compressed bytes", count, len(report))
	query := url.Values{"key": {window.Key}, "feed": {window.Feed}, "from": {strconv.FormatInt(window.From, 10)}, "to": {strconv.FormatInt(window.To, 10)}}.Encode()
	getReport := func(ctx context.Context, _ int) error {
		request, err := http.NewRequestWithContext(ctx, "GET", r.venue.server.URL+"/simulations/"+id, nil)
		if err != nil {
			return err
		}
		request.Header.Set("Accept", "application/gzip, application/json")
		response, err := r.venue.server.Client().Do(request)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		sum := sha256.New()
		if _, err := io.Copy(sum, response.Body); err != nil {
			return err
		}
		if response.StatusCode != 200 || response.Header.Get("Content-Type") != "application/gzip" || [32]byte(sum.Sum(nil)) != digest {
			return fmt.Errorf("unexpected export: %d", response.StatusCode)
		}
		return nil
	}
	getEvents := func(ctx context.Context, _ int) error {
		var page market.Slice
		if err := r.venue.call(ctx, "GET", "/markets/events?"+query+"&limit=50000", "", nil, &page); err != nil {
			return err
		}
		if len(page.Items) != min(50000, int(count)) || len(page.Gaps) != 0 || page.Window != window {
			return fmt.Errorf("incomplete page")
		}
		return nil
	}
	price := sample.Items[0].Price
	appendOne := func(ctx context.Context, i int) error {
		t := window.From + int64(i)*20
		var covered []market.Span
		if i > 0 {
			covered = []market.Span{{From: max(t-20, window.From+1), To: t}}
		}
		n, err := data.Store.Append(ctx, market.Batch{
			Series: market.Series{Key: capture.Key, Feed: window.Feed}, Capture: true,
			Points:  []market.Point{{Time: t, Sequence: int64(i + 1), Received: t, Origin: "fixture", Price: price, Quantity: "0.001", Side: "buy"}},
			Covered: covered,
		})
		if err != nil || n != 1 {
			return fmt.Errorf("recorded %d: %v", n, err)
		}
		return nil
	}
	r.load = []*flowLoad{
		{name: "capture", every: 20 * time.Millisecond, run: appendOne},
		{name: "page", every: time.Second, run: getEvents},
		{name: "report", every: 500 * time.Millisecond, run: getReport},
		{name: "backtest", every: 10 * time.Second, run: func(ctx context.Context, _ int) error { _, err := run(ctx); return err }},
		{name: "orders", every: 200 * time.Millisecond, run: func(ctx context.Context, _ int) error {
			var page struct{ Offset int }
			return r.venue.call(ctx, "GET", "/orders?limit=50", "", nil, &page)
		}},
	}
}
