package httpserver

import (
	"bytes"
	"crypto/subtle"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/coachpo/meltica/internal/domain/contextstore"
	"github.com/google/uuid"
)

// Buffer the small mutation response, not the database history or source
// downloads. A slow HTTP client must not hold the lifecycle lock.
type mutationResponse struct {
	bytes.Buffer
	header    http.Header
	code      int
	untouched bool
}

func (m *mutationResponse) Header() http.Header  { return m.header }
func (m *mutationResponse) WriteHeader(code int) { m.code = code }

// Use only before the first side effect. Otherwise a failed control
// operation can have changed runtime state and must retire older reviews.
func markUntouched(w http.ResponseWriter) {
	if response, ok := w.(*mutationResponse); ok {
		response.untouched = true
	}
}

func withMutableRouteAuth(next http.Handler, token string) http.Handler {
	trimmedToken := strings.TrimSpace(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Classify by method, not a second parser for resource paths. Every
		// mutation, including a new action, must pass the same check.
		read := r.Method == http.MethodGet || r.Method == http.MethodHead
		if !read && trimmedToken != "" && subtle.ConstantTimeCompare([]byte(bearerToken(r)), []byte(trimmedToken)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="meltica-control-plane"`)
			writeError(w, http.StatusUnauthorized, "missing or invalid bearer token")
			return
		}
		if !canonicalPath(r.URL) {
			writeError(w, http.StatusBadRequest, "invalid resource path")
			return
		}
		if read {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.RawQuery != "" && !validWriteQuery(r) {
			writeError(w, http.StatusBadRequest, "invalid or repeated write parameter")
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxJSONBodyBytes))
		if err != nil {
			writeDecodeError(w, err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		if r.Context().Err() != nil {
			writeError(w, http.StatusRequestTimeout, "request canceled")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// An escaped slash must not turn a single identifier into a different
// operation. Check after authentication and before dispatch on decoded text.
func canonicalPath(u *url.URL) bool {
	if !utf8.ValidString(u.Path) || strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") {
		return false
	}
	for part := range strings.SplitSeq(u.Path, "/") {
		if part != strings.TrimSpace(part) {
			return false
		}
	}
	return true
}

// URL.Query silently drops malformed parameters. A missing preview
// selects a real write, so only accept parameters on their exact actions.
func validWriteQuery(r *http.Request) bool {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q) != 1 {
		return false
	}
	path := r.URL.Path
	if id, ok := strings.CutPrefix(path, sourcePath+"/"); ok && r.Method == http.MethodDelete && validRecordID(id) {
		return len(q["syncRevision"]) == 1
	}
	name, detail := strings.CutPrefix(path, strategyModulePrefix)
	if r.Method == http.MethodPost && path == strategyModulesPath ||
		r.Method == http.MethodPut && detail && name != "" && !strings.Contains(name, "/") {
		return len(q["preview"]) == 1 && q.Get("preview") == "true" ||
			len(q["review"]) == 1 && strings.TrimSpace(q.Get("review")) != ""
	}
	if r.Method == http.MethodDelete && detail && len(q["allowOrphan"]) == 1 {
		parts := strings.Split(name, "/")
		value := q.Get("allowOrphan")
		return len(parts) == 3 && parts[1] == "tags" && (value == "true" || value == "false")
	}
	return false
}

// Private account history requires a configured bearer even when other
// development-mode actions are available without one. Never cache it.
func privateAccount(next http.Handler, token, disabled string) http.Handler {
	token = strings.TrimSpace(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		if token == "" {
			writeError(w, http.StatusForbidden, disabled)
			return
		}
		if subtle.ConstantTimeCompare([]byte(bearerToken(r)), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="meltica-control-plane"`)
			writeError(w, http.StatusUnauthorized, "missing or invalid bearer token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// A failed single-resource write can leave a committed definition hidden.
// It does not imply a whole-context replacement or an account-wide halt.
type contextStatus struct {
	State     string   `json:"contextState"`
	Instances []string `json:"uncertainInstances,omitempty"`
	Providers []string `json:"uncertainProviders,omitempty"`
}

const (
	contextReady   = "ready"
	restoreUnknown = "restore_unverified"
	changeUnknown  = "change_unverified"
)

func (s *httpServer) contextStatus() contextStatus {
	var status contextStatus
	status.State = contextReady
	if s.manager != nil {
		if s.manager.RestoreUncertain() {
			status.State = restoreUnknown
			return status
		}
		status.Instances = s.manager.UnverifiedChanges()
	}
	if s.providers != nil {
		status.Providers = s.providers.UnverifiedChanges()
	}
	if len(status.Instances)+len(status.Providers) > 0 {
		status.State = changeUnknown
	}
	return status
}

func (s *httpServer) contextBlocked() bool { return s.contextStatus().State != contextReady }

func (state contextStatus) failure() (string, string) {
	if state.State == restoreUnknown {
		return "context_restore_unverified", contextstore.ErrUnverified.Error()
	}
	return "context_change_unverified", contextstore.ErrChangeUnverified.Error()
}

func (s *httpServer) writeContextUnavailable(w http.ResponseWriter) {
	state := s.contextStatus()
	code, message := state.failure()
	payload := map[string]any{"status": "error", "error": code, "message": message}
	if state.State != restoreUnknown {
		payload["details"] = state
	}
	writeJSON(w, http.StatusServiceUnavailable, payload)
}

// Emergency halt and reconciliation are independent routes. Stopping a
// baseline resource must also remain possible during restore recovery.
func stopResource(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	for _, prefix := range []string{instanceDetailPrefix, providerDetailPrefix} {
		if rest, ok := strings.CutPrefix(r.URL.Path, prefix); ok {
			id, action, hasAction := strings.Cut(rest, "/")
			return id != "" && hasAction && action == "stop"
		}
	}
	return false
}

// Public downloads and simulation jobs never hold the trading control lock.
func (s *httpServer) serializeMutations(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		response := &mutationResponse{Buffer: bytes.Buffer{}, header: w.Header(), code: http.StatusOK, untouched: false}
		func() {
			s.control.Lock()
			defer s.control.Unlock()
			if r.Context().Err() != nil {
				writeError(response, http.StatusRequestTimeout, "request canceled")
				return
			}
			if s.contextBlocked() && !stopResource(r) {
				s.writeContextUnavailable(response)
				return
			}
			next.ServeHTTP(response, r)
			// Even a reported failure can have partially changed the runtime.
			if !response.untouched && r.URL.Query().Get("preview") != "true" && response.code != http.StatusPreconditionRequired && response.code != http.StatusPreconditionFailed {
				s.revision = uuid.NewString()
			}
		}()
		w.WriteHeader(response.code)
		_, _ = response.WriteTo(w)
	})
}

func bearerToken(r *http.Request) string {
	scheme, token, ok := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

func (s *httpServer) methodHandlers(handlers map[string]handlerFunc) http.Handler {
	allowed := allowedMethods(handlers)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if handler, ok := handlers[r.Method]; ok {
			handler(w, r)
			return
		}
		methodNotAllowed(w, allowed...)
	})
}

func allowedMethods(handlers map[string]handlerFunc) []string {
	if len(handlers) == 0 {
		return nil
	}
	allowed := make([]string, 0, len(handlers))
	for method := range handlers {
		allowed = append(allowed, method)
	}
	sort.Strings(allowed)
	return allowed
}

const revisionHeader = "X-Meltica-Revision"

// The revision is a concurrency precondition, not a credential. Capture it
// before reading all members of a multi-resource operator confirmation.
func (s *httpServer) controlRevision() string {
	return s.revisionFor(s.contextStatus())
}

func (s *httpServer) revisionFor(status contextStatus) string {
	// A provider can lose a receipt asynchronously, after returning 202.
	// Approvals created before that transition must be reviewed again.
	value := s.revision + "." + status.State
	if s.manager != nil {
		_, gate := s.manager.RiskSnapshot()
		value += "." + gate.Revision
	}
	return value
}

func (s *httpServer) getRevision(w http.ResponseWriter, _ *http.Request) {
	s.control.RLock()
	status := s.contextStatus()
	value := struct {
		Revision string `json:"revision"`
		contextStatus
	}{Revision: s.revisionFor(status), contextStatus: status}
	s.control.RUnlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, value)
}

// serializeMutations holds the same lock from this comparison through
// the change. Never upgrade an old approval to a new live configuration.
func (s *httpServer) requireReview(w http.ResponseWriter, r *http.Request) bool {
	values := r.Header.Values(revisionHeader)
	if len(values) != 1 || values[0] == "" {
		writeError(w, http.StatusPreconditionRequired, "read the control revision before reviewing this change")
		return false
	}
	if values[0] != s.controlRevision() {
		writeError(w, http.StatusPreconditionFailed, "gateway state changed; review this action again")
		return false
	}
	return true
}

func (s *httpServer) protectedChange(fn handlerFunc) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.requireReview(w, r) {
			fn(w, r)
		}
	}
}

func (s *httpServer) reviewed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodDelete:
			if !s.requireReview(w, r) {
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
