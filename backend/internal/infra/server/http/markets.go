package httpserver

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/app/lab"
	"github.com/coachpo/meltica/internal/domain/market"
	json "github.com/goccy/go-json"
	"github.com/google/uuid"
)

type marketAPI struct {
	data *archive.Archive
	jobs *archive.Jobs
	lab  *lab.Service
}

func (m marketAPI) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /markets/families", m.families)
	mux.HandleFunc("GET /markets/instruments", m.search)
	mux.HandleFunc("GET /markets/instrument", m.instrument)
	mux.HandleFunc("POST /markets/discover", m.discover)
	mux.HandleFunc("GET /markets/quote", m.quote)
	mux.HandleFunc("GET /markets/inventory", m.inventory)
	mux.HandleFunc("GET /markets/events", m.events)
	mux.HandleFunc("GET /markets/replay", m.replay)
	mux.HandleFunc("POST /markets/history", m.history)
	mux.HandleFunc("POST /markets/record", m.record)
	mux.HandleFunc("GET /markets/jobs", m.listJobs)
	mux.HandleFunc("DELETE /markets/jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !noActionFields(w, r) {
			return
		}
		if err := m.jobs.Stop(r.PathValue("id")); err != nil {
			status := http.StatusNotFound
			if errors.Is(err, archive.ErrSaving) {
				status = http.StatusConflict
			}
			writeError(w, status, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "stopping"})
	})
	return mux
}

func (m marketAPI) listJobs(w http.ResponseWriter, _ *http.Request) {
	var jobs []archive.Job
	if m.lab == nil {
		jobs = m.jobs.List()
	} else {
		jobs = m.lab.Tasks(m.jobs)
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
}

func (m marketAPI) families(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	items, err := m.data.Source.Families(r.Context(), market.Scope{Venue: q.Get("venue"), Segment: q.Get("segment"), Family: ""})
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"families": items})
}

func (m marketAPI) discover(w http.ResponseWriter, r *http.Request) {
	var scope market.Scope
	if err := decodeBody(r, &scope, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	count, err := m.data.Discover(r.Context(), scope)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": count})
}

func bounded(raw string, minValue, defaultValue, maxValue int32) (int32, error) {
	if raw == "" {
		return defaultValue, nil
	}
	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || n < int64(minValue) || n > int64(maxValue) {
		return 0, fmt.Errorf("expected an integer between %d and %d", minValue, maxValue)
	}
	return int32(n), nil
}

func (m marketAPI) search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := bounded(q.Get("limit"), 1, 50, 500)
	if err != nil {
		writeDecodeError(w, err)
		return
	}
	offset, err := bounded(q.Get("offset"), 0, 0, 2147483647)
	if err != nil {
		writeDecodeError(w, err)
		return
	}
	result, err := m.data.Store.Search(r.Context(), market.Search{
		Scope: market.Scope{Venue: q.Get("venue"), Segment: q.Get("segment"), Family: q.Get("family")}, Category: q.Get("category"),
		Query: strings.TrimSpace(q.Get("q")), Limit: limit, Offset: offset, IncludeRetired: q.Get("retired") == "true",
	})
	if err != nil {
		writeError(w, 500, "local market lookup failed")
		return
	}
	writeJSON(w, 200, result)
}

func (m marketAPI) item(w http.ResponseWriter, r *http.Request, key string) (market.Instrument, bool) {
	i, err := m.data.Store.Instrument(r.Context(), key)
	if errors.Is(err, market.ErrUnknown) {
		writeError(w, http.StatusNotFound, market.ErrUnknown.Error())
		return i, false
	}
	if err != nil {
		writeError(w, 500, "local instrument lookup failed")
		return i, false
	}
	return i, true
}
func (m marketAPI) instrument(w http.ResponseWriter, r *http.Request) {
	if i, ok := m.item(w, r, r.URL.Query().Get("key")); ok {
		writeJSON(w, 200, i)
	}
}

func (m marketAPI) inventory(w http.ResponseWriter, r *http.Request) {
	result, err := m.data.Store.Inventory(r.Context(), r.URL.Query().Get("key"))
	if err != nil {
		writeError(w, 500, "archive inventory unavailable")
		return
	}
	writeJSON(w, 200, result)
}

const launchHeader = "X-Meltica-Launch-ID"

// Use a dedicated optional correlation field, not a tracing ID or credential:
// this value is readable in the public, process-local list of tasks.
func readLaunch(w http.ResponseWriter, r *http.Request) (string, bool) {
	values := r.Header.Values(launchHeader)
	if len(values) == 0 {
		return "", true
	}
	if len(values) == 1 {
		id, err := uuid.Parse(values[0])
		if err == nil && id.Version() == 4 && id.Variant() == uuid.RFC4122 && id.String() == values[0] {
			return values[0], true
		}
	}
	writeError(w, 400, "expected one canonical UUIDv4 launch id")
	return "", false
}

func (m marketAPI) history(w http.ResponseWriter, r *http.Request) {
	launch, valid := readLaunch(w, r)
	if !valid {
		return
	}
	var win market.Window
	if err := decodeBody(r, &win, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	if err := win.Validate(); err != nil {
		writeDecodeError(w, err)
		return
	}
	item, ok := m.item(w, r, win.Key)
	if !ok {
		return
	}
	if !item.Supports(win.Feed) {
		writeError(w, 400, "instrument does not support this feed")
		return
	}
	job, err := m.jobs.Start("history", win, launch, archive.Background(func(ctx context.Context, update archive.Progress) (archive.Report, error) {
		report, err := m.data.Fill(ctx, win, update)
		if err != nil {
			return report, fmt.Errorf("history: %w", err)
		}
		return report, nil
	}))
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (m marketAPI) record(w http.ResponseWriter, r *http.Request) {
	launch, valid := readLaunch(w, r)
	if !valid {
		return
	}
	var series market.Series
	if err := decodeBody(r, &series, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	item, ok := m.item(w, r, series.Key)
	if !ok {
		return
	}
	if !item.Live(time.Now().UnixMilli()) || !item.Supports(series.Feed) || (series.Feed != market.Trades && series.Feed != market.Aggregates) {
		writeError(w, 400, "choose a live trade feed")
		return
	}
	job, err := m.jobs.Start("record", market.Window{Series: series, Span: market.Span{From: 0, To: 0}}, launch, archive.Background(func(ctx context.Context, update archive.Progress) (archive.Report, error) {
		report, err := m.data.Follow(ctx, item, series.Feed, update, nil)
		if err != nil {
			return report, fmt.Errorf("record: %w", err)
		}
		return report, nil
	}))
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func marketQuery(r *http.Request) (market.Window, error) {
	q := r.URL.Query()
	var win market.Window
	win.Key, win.Feed = q.Get("key"), q.Get("feed")
	var err error
	win.From, err = strconv.ParseInt(q.Get("from"), 10, 64)
	if err != nil {
		return win, fmt.Errorf("from must be a UTC timestamp in milliseconds")
	}
	win.To, err = strconv.ParseInt(q.Get("to"), 10, 64)
	if err != nil {
		return win, fmt.Errorf("to must be a UTC timestamp in milliseconds")
	}
	if err := win.Validate(); err != nil {
		return win, fmt.Errorf("market window: %w", err)
	}
	return win, nil
}

func (m marketAPI) events(w http.ResponseWriter, r *http.Request) {
	win, err := marketQuery(r)
	if err != nil {
		writeDecodeError(w, err)
		return
	}
	q := r.URL.Query()
	var cursor market.Cursor
	if q.Has("cursorTime") || q.Has("cursorId") {
		t, e1 := strconv.ParseInt(q.Get("cursorTime"), 10, 64)
		id, e2 := strconv.ParseInt(q.Get("cursorId"), 10, 64)
		if e1 != nil || e2 != nil || id < 0 || !win.Contains(t) {
			writeError(w, 400, "invalid market cursor")
			return
		}
		cursor.Time, cursor.Sequence = t, id
	}
	limit, err := bounded(q.Get("limit"), 1, 1000, 50000)
	if err != nil {
		writeDecodeError(w, err)
		return
	}
	if _, ok := m.item(w, r, win.Key); !ok {
		return
	}
	result, err := m.data.Store.Read(r.Context(), win, cursor, limit)
	if err != nil {
		writeError(w, 500, "local archive read failed")
		return
	}
	writeJSON(w, 200, result)
}

type streamReplay struct {
	encode *json.Encoder
	writer http.ResponseWriter
	feed   string
	speed  float64
	prev   int64
}

func (s *streamReplay) Gap(gap market.Span) error {
	s.prev = 0
	if err := s.encode.Encode(map[string]any{"gap": gap}); err != nil {
		return fmt.Errorf("send missing interval: %w", err)
	}
	return nil
}
func (s *streamReplay) Observe(ctx context.Context, p market.Point) error {
	at := p.ReadyAt(s.feed)
	if s.speed > 0 && s.prev != 0 {
		delta := time.Duration(float64(at-s.prev) * float64(time.Millisecond) / s.speed)
		select {
		case <-time.After(delta):
		case <-ctx.Done():
			return fmt.Errorf("stop replay: %w", ctx.Err())
		}
	}
	s.prev = at
	if err := s.encode.Encode(map[string]any{"point": p, "availableAt": at}); err != nil {
		return fmt.Errorf("send observation: %w", err)
	}
	if s.speed > 0 {
		if err := http.NewResponseController(s.writer).Flush(); err != nil {
			return fmt.Errorf("flush observation: %w", err)
		}
	}
	return nil
}

func (m marketAPI) replay(w http.ResponseWriter, r *http.Request) {
	win, err := marketQuery(r)
	if err != nil {
		writeDecodeError(w, err)
		return
	}
	speed, err := bounded(r.URL.Query().Get("speed"), 0, 0, 10000)
	if err != nil {
		writeDecodeError(w, err)
		return
	}
	item, ok := m.item(w, r, win.Key)
	if !ok {
		return
	}
	result, err := m.data.Store.Read(r.Context(), win, market.Cursor{Time: 0, Sequence: 0}, 250000)
	if err != nil {
		writeError(w, 500, "local archive read failed")
		return
	}
	if result.Next != nil {
		writeError(w, http.StatusBadRequest, "replay exceeds 250000 records; narrow the time range")
		return
	}
	w.Header().Add("Vary", "Accept")
	w.Header().Set("Content-Type", "application/x-ndjson")
	var output io.Writer = w
	if speed == 0 {
		// Buffer the wire bytes, not the input to gzip: the compressor
		// itself emits many small writes. Paced replay still flushes each
		// observation. Size for roughly 256 bytes per row, not the file.
		size := min(256<<10, (len(result.Items)+len(result.Gaps)+2)*256)
		bulk := bufio.NewWriterSize(w, size)
		defer func() { _ = bulk.Flush() }()
		output = bulk
		if explicitlyOffers(r.Header.Values("Accept"), "application/gzip") {
			compressed, err := gzip.NewWriterLevel(bulk, gzip.BestSpeed)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "could not compress replay")
				return
			}
			w.Header().Set("Content-Type", "application/gzip")
			defer func() { _ = compressed.Close() }()
			output = compressed
		}
	}
	e := json.NewEncoder(output)
	if err := e.Encode(map[string]any{"instrument": item, "window": win, "gaps": result.Gaps}); err != nil {
		return
	}
	stream := streamReplay{encode: e, writer: w, feed: win.Feed, speed: float64(speed), prev: 0}
	if err := archive.Replay(r.Context(), result, &stream); err != nil {
		return
	}
	_ = e.Encode(map[string]bool{"complete": true})
}

func (m marketAPI) quote(w http.ResponseWriter, r *http.Request) {
	item, ok := m.item(w, r, r.URL.Query().Get("key"))
	if !ok {
		return
	}
	if !item.Live(time.Now().UnixMilli()) {
		writeError(w, http.StatusConflict, "instrument is not currently trading")
		return
	}
	quote, err := m.data.Source.Quote(r.Context(), item)
	if err != nil {
		writeError(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, quote)
}
