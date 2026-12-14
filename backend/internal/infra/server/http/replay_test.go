package httpserver

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/domain/market"
)

type replayStore struct {
	market.Store
	points    []market.Point
	afterRead context.CancelFunc
}

func (s replayStore) Instrument(_ context.Context, key string) (market.Instrument, error) {
	return market.Instrument{Scope: market.Scope{Venue: "okx", Segment: "SPOT"}, Key: key, NativeID: "X-Y", Feeds: []string{market.Trades}}, nil
}

func (s replayStore) Read(_ context.Context, w market.Window, _ market.Cursor, _ int32) (market.Slice, error) {
	if s.afterRead != nil {
		s.afterRead()
	}
	return market.Slice{Window: w, Items: s.points, Gaps: []market.Span{{From: 1100, To: 1200}}}, nil
}

type replayOutput struct {
	*httptest.ResponseRecorder
	writes  int
	failAt  int
	flushes []time.Time
}

func (w *replayOutput) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == w.failAt {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseRecorder.Write(p)
}

func (w *replayOutput) Flush() {
	w.flushes = append(w.flushes, time.Now())
	w.ResponseRecorder.Flush()
}

func TestBulkReplayBatchesOutputButPacedReplayFlushesEachObservation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := replayStore{}
		// Tied prints on either side of a gap, with one recorded but unverified
		// observation in the middle. Both modes must produce the same bytes.
		for n := int64(0); n < 8000; n++ {
			at := int64(1000)
			if n == 4000 {
				at = 1150
			} else if n > 4000 {
				at = 1200
			}
			if n == 7999 {
				at = 1201
			}
			store.points = append(store.points, market.Point{Time: at, Sequence: n + 1, Price: "123.456", Quantity: "0.01", Side: "buy", Origin: "fixture", Received: at + 10})
		}
		handler := marketAPI{data: archive.New(store, nil)}.routes()
		run := func(speed string, fail int) *replayOutput {
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/markets/replay?key=okx:SPOT:X-Y&feed=trades&from=1000&to=1300"+speed, nil)
			out := &replayOutput{ResponseRecorder: httptest.NewRecorder(), failAt: fail}
			handler.ServeHTTP(out, request)
			if out.Code != http.StatusOK || out.Header().Get("Content-Type") != "application/x-ndjson" {
				t.Fatalf("invalid replay response %d %v", out.Code, out.Header())
			}
			return out
		}
		bulk := run("", 0)
		paced := run("&speed=1", 0)
		if !bytes.Equal(bulk.Body.Bytes(), paced.Body.Bytes()) || bytes.Count(bulk.Body.Bytes(), []byte(`"point":`)) != 7999 || bytes.Count(bulk.Body.Bytes(), []byte(`"gap":`)) != 1 || !bytes.HasSuffix(bulk.Body.Bytes(), []byte("{\"complete\":true}\n")) {
			t.Fatalf("replay changed: %d unpaced bytes; %d paced", bulk.Body.Len(), paced.Body.Len())
		}
		if len(paced.flushes) != 7999 || paced.flushes[len(paced.flushes)-1].Sub(paced.flushes[0]) != time.Millisecond {
			t.Fatalf("wrong pacing across gap: %d flushes, now %v", len(paced.flushes), time.Now())
		}
		if len(bulk.flushes) != 0 || bulk.writes < 2 || bulk.Body.Len()/bulk.writes < 16<<10 {
			t.Fatalf("large replay not streamed in batches: %d bytes in %d writes", bulk.Body.Len(), bulk.writes)
		}
		disconnected := run("&speed=0", 2)
		if disconnected.writes != 2 || disconnected.Body.Len() == 0 || bytes.Contains(disconnected.Body.Bytes(), []byte(`"complete"`)) {
			t.Fatalf("unexpected writes or trailer after disconnect: %d", disconnected.writes)
		}
	})
}

func TestBulkReplayGzipIsOptInAndPreservesTheEnvelope(t *testing.T) {
	const count = 64000
	store := replayStore{}
	for n := int64(0); n < count; n++ {
		at := int64(1000)
		if n == 1 {
			at = 1150
		} else if n > 1 {
			at = 1200
		}
		store.points = append(store.points, market.Point{Time: at, Sequence: n + 1, Price: "100", Quantity: "1", Side: "buy", Origin: "fixture", Received: at + n})
	}
	handler := marketAPI{data: archive.New(store, nil)}.routes()
	const offer = "application/gzip, application/x-ndjson"
	get := func(speed, accept, content string, fail int) *replayOutput {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/markets/replay?key=okx:SPOT:X-Y&feed=trades&from=1000&to=1300&speed="+speed, nil)
		req.Header.Set("Accept", accept)
		out := &replayOutput{ResponseRecorder: httptest.NewRecorder(), failAt: fail}
		handler.ServeHTTP(out, req)
		if out.Code != http.StatusOK || out.Header().Get("Content-Type") != content || out.Header().Get("Content-Encoding") != "" || !slices.Contains(out.Header().Values("Vary"), "Accept") {
			t.Fatalf("unexpected replay representation: %d %v", out.Code, out.Header())
		}
		return out
	}
	raw := get("0", "application/gzip;q=0, application/x-ndjson", "application/x-ndjson", 0)
	zipped := get("0", offer, "application/gzip", 0)
	if zipped.writes < 2 || zipped.Body.Len()/zipped.writes < 16<<10 {
		t.Errorf("gzip replay not streamed in batches: %d bytes in %d writes", zipped.Body.Len(), zipped.writes)
	}
	read := func(b *bytes.Buffer) ([]byte, error) {
		reader, err := gzip.NewReader(b)
		if err != nil {
			return nil, err
		}
		defer func() { _ = reader.Close() }()
		return io.ReadAll(reader)
	}
	lines, err := read(zipped.Body)
	if err != nil || !bytes.Equal(raw.Body.Bytes(), lines) || bytes.Count(lines, []byte(`"gap":`)) != 1 || !bytes.HasSuffix(lines, []byte("{\"complete\":true}\n")) {
		t.Fatalf("compressed envelope changed: %d bytes: %v", len(lines), err)
	}
	broken := get("0", offer, "application/gzip", 2)
	if _, err := read(broken.Body); err == nil || broken.writes != 2 {
		t.Fatalf("truncated replay accepted: %d writes", broken.writes)
	}
	paced := get("1", offer, "application/x-ndjson", 0)
	if !bytes.Equal(raw.Body.Bytes(), paced.Body.Bytes()) || len(paced.flushes) != count-1 {
		t.Fatalf("paced response buffered: %d flushes", len(paced.flushes))
	}
}

func TestBulkReplayCancellationAfterReadingCannotPublishCompletion(t *testing.T) {
	for _, gzipDoc := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		store := replayStore{afterRead: cancel}
		handler := marketAPI{data: archive.New(store, nil)}.routes()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/markets/replay?key=okx:SPOT:X-Y&feed=trades&from=1000&to=1300", nil)
		if gzipDoc {
			req.Header.Set("Accept", "application/gzip, application/x-ndjson")
		}
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if ctx.Err() == nil {
			t.Fatal("read hook was not called")
		}
		data := out.Body.Bytes()
		if gzipDoc {
			reader, err := gzip.NewReader(out.Body)
			if err != nil {
				t.Fatal(err)
			}
			data, err = io.ReadAll(reader)
			if err != nil {
				t.Fatal(err)
			}
			if err := reader.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if bytes.Contains(data, []byte(`"complete":true`)) {
			t.Errorf("success trailer on canceled replay, compressed=%t", gzipDoc)
		}
	}
}
