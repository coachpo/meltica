package httpserver

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/coachpo/meltica/internal/infra/jsondoc"
	json "github.com/goccy/go-json"
)

// A quoted media parameter can contain commas and escaped quotes.
var quotedMediaParameter = regexp.MustCompile(`"([^"\\]|\\.)*("|$)`)

// Only explicit, unqualified offers opt into a compressed representation.
// Wildcards and weighted ranges do not request the gzip document.
func explicitlyOffers(values []string, name string) bool {
	for _, value := range values {
		if strings.Contains(value, `"`) {
			value = quotedMediaParameter.ReplaceAllString(value, `""`)
		}
		for item := range strings.SplitSeq(value, ",") {
			if strings.EqualFold(strings.TrimSpace(item), name) {
				return true
			}
		}
	}
	return false
}

// Read the entire bounded body before mutating state. A streaming decoder
// alone can accept a valid prefix while ignoring extra or oversized data.
func decodeBody(r *http.Request, dst any, optional bool) error {
	defer func() { _ = r.Body.Close() }()
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return fmt.Errorf("read payload: %w", err)
	}
	if optional && len(bytes.Trim(data, " \t\r\n")) == 0 {
		return nil
	}
	if err := jsondoc.Decode(data, dst); err != nil {
		return fmt.Errorf("decode payload: %w", err)
	}
	return nil
}

// Path-only commands must not silently execute a request containing
// a different target, a preview flag, or an explicit refusal. The empty
// object is equivalent to an absent body for JSON control clients.
func noActionFields(w http.ResponseWriter, r *http.Request) bool {
	if err := decodeBody(r, &struct{}{}, true); err != nil {
		markUntouched(w)
		writeError(w, http.StatusBadRequest, "action does not accept body fields")
		return false
	}
	return true
}

func lifecyclePost(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return false
	}
	return noActionFields(w, r)
}

func writeDecodeError(w http.ResponseWriter, err error) {
	if isRequestTooLarge(err) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	writeError(w, http.StatusBadRequest, err.Error())
}

func isRequestTooLarge(err error) bool {
	var maxBytesErr *http.MaxBytesError
	return errors.As(err, &maxBytesErr)
}

func methodNotAllowed(w http.ResponseWriter, allowed ...string) {
	if len(allowed) > 0 {
		w.Header().Set("Allow", strings.Join(allowed, ", "))
	}
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	var body bytes.Buffer
	// Encode (including HTML escaping) before committing a successful status.
	if err := json.NewEncoder(&body).Encode(payload); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"status":"error","error":"response encoding failed"}`)
		return
	}
	w.WriteHeader(status)
	_, _ = body.WriteTo(w)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"status": "error", "error": message})
}

// Cross-origin requests, including simple POSTs without a preflight, must
// be rejected before dispatch. Direct HTTP clients need no Origin header.
func withCORS(handler http.Handler, origins []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Add("Vary", "Origin")
		origin := r.Header.Get("Origin")
		if origin != "" {
			same := "http://" + r.Host
			if r.TLS != nil {
				same = "https://" + r.Host
			}
			if origin != same && !slices.Contains(origins, origin) {
				writeError(w, http.StatusForbidden, "origin not allowed")
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Expose-Headers", "Location")
		}
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Meltica-Request-Id, X-Meltica-Revision, X-Meltica-Launch-ID, X-Meltica-Transfer-Review")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		handler.ServeHTTP(w, r)
	})
}
