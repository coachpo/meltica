package httpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/coachpo/meltica/internal/app/spending"
	"github.com/coachpo/meltica/internal/app/transfer"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/infra/config"
)

// The transfer service holds beginTransferWrite for this snapshot.
func (s *httpServer) walletLocked(name string) (transfer.Connection, error) {
	var c transfer.Connection
	if s.providers == nil {
		return c, funds.ErrUnknownProvider
	}
	client, binding, aliases, err := s.providers.Wallet(name)
	if err != nil {
		return c, fmt.Errorf("resolve wallet: %w", err)
	}
	c.Client, c.Binding = client, binding
	if s.manager != nil {
		for _, inst := range s.manager.Instances() {
			for _, alias := range aliases {
				if slices.Contains(inst.Providers, alias) {
					c.Dependents = append(c.Dependents, funds.Dependency{OriginID: inst.OriginID, Provider: alias, ID: inst.ID, Running: inst.Running, DryRun: inst.DryRun})
				}
			}
		}
		slices.SortFunc(c.Dependents, func(a, b funds.Dependency) int {
			return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Provider, b.Provider))
		})
	}
	return c, nil
}

type transfersAPI struct {
	service *transfer.Service
	server  *httpServer
}

// A check can wait behind another operation on the same wallet. Only
// enter this boundary for local snapshots and writes, not the venue call.
func (s *httpServer) beginTransferWrite() (func(), error) {
	s.control.RLock()
	if s.contextBlocked() {
		s.control.RUnlock()
		return nil, contextstore.ErrUnverified
	}
	return s.control.RUnlock, nil
}

func (s *httpServer) mountTransfers(root *http.ServeMux, cfg config.APIServerConfig, journal *spending.Accounts) {
	token := strings.TrimSpace(cfg.AuthToken)
	history := journal != nil && token != ""
	enabled := cfg.ManualTransfers && history
	root.HandleFunc("GET /transfers/status", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"enabled": enabled && !s.contextBlocked(), "history": history})
	})
	if journal == nil {
		return
	}
	a := transfersAPI{server: s, service: transfer.New(journal, s.walletLocked, s.beginTransferWrite)}
	if history {
		s.transferReview = a.service
	}
	private := http.NewServeMux()
	private.HandleFunc("GET /transfers/impact", a.impact)
	private.HandleFunc("GET /transfers", a.list)
	private.HandleFunc("GET /transfers/{id}", a.get)
	private.HandleFunc("POST /transfers/inspect", a.inspect)
	private.HandleFunc("POST /transfers/review", a.review)
	private.HandleFunc("POST /transfers", a.submit)
	private.HandleFunc("POST /transfers/{id}/check", a.check)
	// Unlike public market reads, even local transfer history requires
	// authenticated access. Turning off writes never erases earlier results.
	protected := privateAccount(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && !enabled {
			writeError(w, http.StatusForbidden, "manual transfers disabled")
			return
		}
		// A local dispatch check can also write to the journal and release
		// a hold. Only authenticated reads remain available during recovery.
		if r.Method == http.MethodPost && s.contextBlocked() {
			s.writeContextUnavailable(w)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		private.ServeHTTP(w, r.WithContext(ctx))
	}), token, "transfer access disabled")
	root.Handle("/transfers", protected)
	root.Handle("/transfers/", protected)
}

func (a transfersAPI) respond(w http.ResponseWriter, value any, err error) {
	if err == nil {
		writeJSON(w, http.StatusOK, value)
		return
	}
	// Only sanitized domain errors are operator-facing.
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, contextstore.ErrUnverified):
		a.server.writeContextUnavailable(w)
		return
	case errors.Is(err, funds.ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, funds.ErrPermission):
		status = http.StatusForbidden
	case errors.Is(err, funds.ErrUnknownProvider), errors.Is(err, funds.ErrMissing):
		status = http.StatusNotFound
	case errors.Is(err, funds.ErrReserved), errors.Is(err, funds.ErrConflict), errors.Is(err, funds.ErrChanged), errors.Is(err, funds.ErrInsufficient), errors.Is(err, funds.ErrCredentials):
		status = http.StatusConflict
	case errors.Is(err, funds.ErrRoute):
		status = http.StatusUnprocessableEntity
	case errors.Is(err, funds.ErrUnavailable), errors.Is(err, funds.ErrBalance), errors.Is(err, funds.ErrUnconfirmed):
		status = http.StatusBadGateway
	default:
		err = funds.ErrStorage
	}
	writeError(w, status, err.Error())
}

func (a transfersAPI) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := bounded(q.Get("limit"), 1, 25, 200)
	if err != nil {
		writeDecodeError(w, err)
		return
	}
	offset, err := bounded(q.Get("offset"), 0, 0, 2147483647)
	if err != nil {
		writeDecodeError(w, err)
		return
	}
	state := q.Get("state")
	switch state {
	case "", "unresolved", funds.Unknown, funds.Pending, funds.Failed, funds.Succeeded:
	default:
		writeError(w, http.StatusBadRequest, "invalid transfer state")
		return
	}
	rows, err := a.service.List(r.Context(), funds.Filter{Provider: q.Get("provider"), State: state, Query: strings.TrimSpace(q.Get("q")), Limit: limit + 1, Offset: offset})
	more := len(rows) > int(limit)
	if more {
		rows = rows[:limit]
	}
	a.respond(w, map[string]any{"transfers": rows, "offset": offset, "more": more}, err)
}
func (a transfersAPI) get(w http.ResponseWriter, r *http.Request) {
	row, err := a.service.Get(r.Context(), r.PathValue("id"))
	a.respond(w, row, err)
}
func (a transfersAPI) inspect(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Provider string `json:"provider"`
	}
	if err := decodeBody(r, &request, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	profile, err := a.service.Inspect(r.Context(), request.Provider)
	a.respond(w, profile, err)
}
func (a transfersAPI) review(w http.ResponseWriter, r *http.Request) {
	var request funds.Intent
	if err := decodeBody(r, &request, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	review, err := a.service.Preview(r.Context(), request)
	a.respond(w, review, err)
}
func (a transfersAPI) submit(w http.ResponseWriter, r *http.Request) {
	var request funds.Confirmation
	if err := decodeBody(r, &request, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	result, err := a.service.Submit(r.Context(), request)
	a.respond(w, result, err)
}
func (a transfersAPI) check(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Scope string `json:"scope"`
	}
	if err := decodeBody(r, &request, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	result, err := a.service.Check(r.Context(), r.PathValue("id"), request.Scope)
	a.respond(w, result, err)
}
