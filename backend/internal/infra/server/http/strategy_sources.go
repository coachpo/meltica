package httpserver

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/coachpo/meltica/internal/app/catalog"
	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/coachpo/meltica/internal/domain/marketplace"
)

const sourcePath = "/strategies/sources"

type sourceAPI struct {
	server  *httpServer
	sources *catalog.Service
}

func (s *httpServer) mountStrategySources(root *http.ServeMux, service *catalog.Service) {
	a := sourceAPI{server: s, sources: service}
	mux := http.NewServeMux()
	change := func(fn handlerFunc) http.Handler {
		return s.serializeMutations(s.reviewed(http.HandlerFunc(fn)))
	}
	const item = sourcePath + "/{id}"
	mux.HandleFunc("GET "+sourcePath, a.list)
	mux.Handle("POST "+sourcePath, change(a.add))
	mux.Handle("DELETE "+item, change(a.remove))
	// Network access is separate from the control write lock. Each source
	// has its own in-flight guard and monotonically increasing review version.
	mux.HandleFunc("POST "+item+"/sync", a.sync)
	mux.HandleFunc("GET "+item+"/snapshot", a.snapshot)
	mux.HandleFunc("GET "+item+"/script", a.script)
	mux.HandleFunc("POST "+item+"/review", a.review)
	mux.Handle("POST "+item+"/register", change(a.register))
	protected := privateAccount(mux, s.accessToken, "configure gateway authentication before managing strategy sources")
	root.Handle(sourcePath, protected)
	root.Handle(sourcePath+"/", protected)
}

func (a sourceAPI) list(w http.ResponseWriter, r *http.Request) {
	rows, err := a.sources.List(r.Context())
	if err != nil {
		writeSourceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": rows, "contracts": marketplace.Contracts()})
}

func (a sourceAPI) add(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RepositoryURL string `json:"repositoryUrl"`
		Ref           string `json:"ref"`
	}
	if err := decodeBody(r, &body, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	src, err := a.sources.Add(r.Context(), body.RepositoryURL, body.Ref)
	if err != nil {
		writeSourceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, src)
}

func (a sourceAPI) remove(w http.ResponseWriter, r *http.Request) {
	if !noActionFields(w, r) {
		return
	}
	id := r.PathValue("id")
	raw := r.URL.Query().Get("syncRevision")
	revision, err := strconv.ParseInt(raw, 10, 64)
	if !validRecordID(id) || err != nil || revision < 0 || strconv.FormatInt(revision, 10) != raw {
		writeError(w, 400, "valid source id and syncRevision required")
		return
	}
	if err := a.sources.Remove(r.Context(), id, revision); err != nil {
		writeSourceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var errControlChanged = errors.New("gateway state changed; review this action again")

func (a sourceAPI) checkReview(w http.ResponseWriter, r *http.Request) bool {
	if !validRecordID(r.PathValue("id")) {
		writeError(w, 400, "invalid source id")
		return false
	}
	a.server.control.RLock()
	defer a.server.control.RUnlock()
	if a.server.contextBlocked() {
		a.server.writeContextUnavailable(w)
		return false
	}
	return a.server.requireReview(w, r)
}

func (a sourceAPI) sync(w http.ResponseWriter, r *http.Request) {
	if !a.checkReview(w, r) {
		return
	}
	var input struct {
		SyncRevision *int64 `json:"syncRevision"`
	}
	if err := decodeBody(r, &input, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	if input.SyncRevision == nil || *input.SyncRevision < 0 {
		writeError(w, 428, "review the source before syncing")
		return
	}
	source, err := a.sources.Sync(r.Context(), r.PathValue("id"), *input.SyncRevision, func(publish func() error) error {
		a.server.control.RLock()
		defer a.server.control.RUnlock()
		if a.server.contextBlocked() || r.Header.Get(revisionHeader) != a.server.controlRevision() {
			return errControlChanged
		}
		return publish()
	})
	if err != nil {
		writeSourceError(w, err)
		return
	}
	if source.SyncError != "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"status": "error", "error": source.SyncError, "source": source})
		return
	}
	writeJSON(w, http.StatusOK, source)
}

func (a sourceAPI) snapshot(w http.ResponseWriter, r *http.Request) {
	if !validRecordID(r.PathValue("id")) {
		writeError(w, 400, "invalid source id")
		return
	}
	var data map[string]any
	err := a.sources.Visit(r.Context(), r.PathValue("id"), false, func(snapshot marketplace.Snapshot, _ func() error) error {
		registry, _, err := a.server.manager.RegistryExport()
		if err != nil {
			return fmt.Errorf("compare strategy registry: %w", err)
		}
		data = map[string]any{"source": snapshot.Source, "registryRevision": registry.Revision(), "contracts": marketplace.Contracts(), "revisions": registry.Offers(snapshot)}
		return nil
	})
	if err != nil {
		writeSourceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

// A stale source selection must not silently open another revision.
func (a sourceAPI) script(w http.ResponseWriter, r *http.Request) {
	params, err := url.ParseQuery(r.URL.RawQuery)
	if !validRecordID(r.PathValue("id")) || err != nil || len(params) != 3 || len(params["name"]) != 1 || len(params["hash"]) != 1 || len(params["commit"]) != 1 || params.Get("commit") == "" {
		writeError(w, 400, "source id, commit, name and hash required")
		return
	}
	var data []byte
	err = a.sources.Visit(r.Context(), r.PathValue("id"), false, func(snapshot marketplace.Snapshot, _ func() error) error {
		if snapshot.Source.Commit != params.Get("commit") {
			return marketplace.ErrChanged
		}
		for _, rev := range snapshot.Revisions {
			if rev.Name == params.Get("name") && rev.Hash == params.Get("hash") {
				data = rev.Body
				return nil
			}
		}
		return js.ErrModuleNotFound
	})
	if err != nil {
		writeSourceError(w, err)
		return
	}
	serveScript(w, r, data)
}

func serveScript(w http.ResponseWriter, r *http.Request, source []byte) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="strategy.js"`)
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(source))
}

func (a sourceAPI) review(w http.ResponseWriter, r *http.Request) {
	if !a.checkReview(w, r) {
		return
	}
	var input js.Registration
	if err := decodeBody(r, &input, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	input.ControlRevision = r.Header.Get(revisionHeader)
	var plan js.RegistrationReview
	err := a.sources.Visit(r.Context(), r.PathValue("id"), false, func(snapshot marketplace.Snapshot, _ func() error) error {
		var err error
		plan, err = a.server.manager.ReviewRegistration(snapshot, input)
		if err != nil {
			return fmt.Errorf("review source: %w", err)
		}
		return nil
	})
	if err != nil {
		writeSourceError(w, err)
		return
	}
	if a.checkReview(w, r) {
		writeJSON(w, http.StatusOK, plan)
	}
}

func (a sourceAPI) register(w http.ResponseWriter, r *http.Request) {
	if !validRecordID(r.PathValue("id")) {
		writeError(w, 400, "invalid source id")
		return
	}
	var input struct {
		js.Registration
		Key string `json:"key"`
	}
	if err := decodeBody(r, &input, false); err != nil {
		writeDecodeError(w, err)
		return
	}
	if input.Key == "" || input.Commit == "" || input.RegistryRevision == "" {
		writeError(w, 428, "review the source snapshot and registry before registration")
		return
	}
	input.ControlRevision = r.Header.Get(revisionHeader)
	var result js.RegistrationReview
	err := a.sources.Visit(r.Context(), r.PathValue("id"), true, func(snapshot marketplace.Snapshot, verify func() error) error {
		var err error
		result, err = a.server.manager.RegisterRevisions(r.Context(), snapshot, input.Registration, input.Key, func() error {
			if err := verify(); err != nil {
				return err
			}
			if input.ControlRevision != a.server.controlRevision() || a.server.contextBlocked() {
				return errControlChanged
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("stage source: %w", err)
		}
		return nil
	})
	if err != nil {
		writeSourceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func writeSourceError(w http.ResponseWriter, err error) {
	var conflict *js.OwnerConflict
	var diagnosis marketplace.Diagnostic
	switch {
	case errors.Is(err, errControlChanged):
		writeError(w, 412, errControlChanged.Error())
	case errors.Is(err, contextstore.ErrUnverified):
		writeError(w, 503, "source update unconfirmed; verify the sources and registry before retrying")
	case errors.Is(err, marketplace.ErrAddress):
		writeError(w, 422, marketplace.ErrAddress.Error())
	case errors.Is(err, marketplace.ErrRef):
		writeError(w, 422, marketplace.ErrRef.Error())
	case errors.Is(err, marketplace.ErrDuplicate):
		writeError(w, 409, marketplace.ErrDuplicate.Error())
	case errors.Is(err, marketplace.ErrBusy):
		writeError(w, 409, marketplace.ErrBusy.Error())
	case errors.Is(err, marketplace.ErrNotFound):
		writeError(w, 404, marketplace.ErrNotFound.Error())
	case errors.Is(err, js.ErrModuleNotFound):
		writeError(w, 404, js.ErrModuleNotFound.Error())
	case errors.Is(err, marketplace.ErrChanged):
		writeError(w, 409, marketplace.ErrChanged.Error())
	case errors.Is(err, js.ErrRegistryChanged):
		writeError(w, 409, "strategy registry changed; review registration again")
	case errors.Is(err, js.ErrStaleReview):
		writeError(w, 409, js.ErrStaleReview.Error())
	case errors.Is(err, js.ErrContractChanged):
		writeError(w, 409, js.ErrContractChanged.Error())
	case errors.Is(err, js.ErrContract):
		writeError(w, 422, js.ErrContract.Error())
	case errors.As(err, &conflict):
		writeJSON(w, 409, map[string]any{"status": "error", "error": conflict.Error(), "owner": conflict.Owner, "name": conflict.Name})
	case errors.As(err, &diagnosis):
		writeError(w, 422, diagnosis.Error())
	default:
		if _, ok := js.AsDiagnosticError(err); ok {
			writeError(w, 422, "selected strategy module failed validation")
			return
		}
		writeError(w, 500, "strategy source operation unavailable")
	}
}
