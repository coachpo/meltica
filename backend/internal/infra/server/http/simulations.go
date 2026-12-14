package httpserver

import (
	"cmp"
	"errors"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/coachpo/meltica/internal/app/archive"
	"github.com/coachpo/meltica/internal/app/lab"
	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/simulation"
	"github.com/google/uuid"
)

// These handlers have no access to the private provider or order services.
type simulationAPI struct {
	lab  *lab.Service
	jobs *archive.Jobs
}

func (a simulationAPI) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /simulations", a.list)
	mux.HandleFunc("GET /simulations/{id}", a.detail)
	mux.HandleFunc("POST /simulations/backtest", a.start("backtest"))
	mux.HandleFunc("POST /simulations/paper", a.start("paper"))
	mux.HandleFunc("POST /simulations/{id}/orders", a.order)
	mux.HandleFunc("POST /simulations/{id}/orders/{order}/cancel", a.order)
	return mux
}

func (a simulationAPI) list(w http.ResponseWriter, r *http.Request) {
	q, parseErr := url.ParseQuery(r.URL.RawQuery)
	limit, limitErr := bounded(q.Get("limit"), 1, 25, 100)
	offset, offsetErr := bounded(q.Get("offset"), 0, 0, math.MaxInt32)
	mode, state := q.Get("mode"), q.Get("state")
	order := cmp.Or(q.Get("sort"), "started")
	direction := cmp.Or(q.Get("direction"), "desc")
	text := strings.TrimSpace(q.Get("q"))
	if parseErr != nil || limitErr != nil || offsetErr != nil || !utf8.ValidString(text) || strings.ContainsRune(text, 0) ||
		!slices.Contains([]string{"", "backtest", "paper"}, mode) ||
		!slices.Contains([]string{"", "active", "starting", "waiting", "running", "pricing", "suspended", "stale", "settling", "saving", "complete", "stopped", "halted", "partial", "failed"}, state) ||
		!slices.Contains([]string{"started", "market", "strategy", "fills"}, order) || direction != "asc" && direction != "desc" {
		writeError(w, http.StatusBadRequest, "invalid simulation filters or pagination")
		return
	}
	page, err := a.lab.List(r.Context(), simulation.Search{
		Text: text, Mode: mode, State: state, Sort: order, Descending: direction == "desc", Limit: limit, Offset: offset,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "simulation history unavailable")
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (a simulationAPI) detail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if uuid.Validate(id) != nil {
		writeError(w, http.StatusBadRequest, "invalid simulation ID")
		return
	}
	w.Header().Add("Vary", "Accept")
	w.Header().Add("Vary", "Accept-Encoding")
	// A gzip document lets the browser stream decompression itself.
	// HTTP content coding is separate: never apply both to the same bytes.
	document := explicitlyOffers(r.Header.Values("Accept"), "application/gzip")
	if document || explicitlyOffers(r.Header.Values("Accept-Encoding"), "gzip") {
		body, err := a.lab.Export(r.Context(), id)
		if errors.Is(err, simulation.ErrNotFound) {
			writeError(w, http.StatusNotFound, simulation.ErrNotFound.Error())
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "simulation result unavailable")
			return
		}
		if body != nil {
			if document {
				w.Header().Set("Content-Type", "application/gzip")
			} else {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Encoding", "gzip")
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
			return
		}
	}
	report, err := a.lab.Get(r.Context(), id)
	switch {
	case errors.Is(err, simulation.ErrNotFound):
		writeError(w, http.StatusNotFound, simulation.ErrNotFound.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "simulation result unavailable")
	default:
		writeJSON(w, http.StatusOK, report)
	}
}

func (a simulationAPI) start(mode string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		launch, valid := readLaunch(w, r)
		if !valid {
			return
		}
		var req struct {
			simulation.Request
			ObservedAt int64 `json:"observedAt"`
		}
		if err := decodeBody(r, &req, false); err != nil {
			writeDecodeError(w, err)
			return
		}
		if req.ObservedAt <= 0 {
			writeError(w, http.StatusBadRequest, "instrument observation required")
			return
		}
		run, err := a.lab.Prepare(r.Context(), mode, req.Request, req.ObservedAt)
		if errors.Is(err, lab.ErrListingChanged) || errors.Is(err, js.ErrContractChanged) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, market.ErrUnknown) {
			writeError(w, http.StatusNotFound, market.ErrUnknown.Error())
			return
		}
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		job, err := run.Start(a.jobs, launch)
		if err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		w.Header().Set("Location", "/simulations/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (a simulationAPI) order(w http.ResponseWriter, r *http.Request) {
	id, order := r.PathValue("id"), r.PathValue("order")
	if uuid.Validate(id) != nil {
		writeError(w, http.StatusBadRequest, "invalid simulation ID")
		return
	}
	var intent simulation.Intent
	if order == "" {
		if err := decodeBody(r, &intent, false); err != nil {
			writeDecodeError(w, err)
			return
		}
		if intent.Type == "" || intent.Side == "" || intent.Quantity == "" {
			writeError(w, http.StatusBadRequest, "side, type and quantity required")
			return
		}
	} else if !noActionFields(w, r) {
		return
	}
	target, err := a.lab.PaperAction(r.Context(), id, order, intent)
	switch {
	case errors.Is(err, simulation.ErrNotFound):
		writeError(w, http.StatusNotFound, "active paper session not found")
	case err != nil:
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeJSON(w, http.StatusAccepted, map[string]string{"id": target, "status": "queued"})
	}
}
