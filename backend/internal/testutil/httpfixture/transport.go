// Package httpfixture provides a closed in-memory HTTP transport for
// protocol tests. It cannot fall back to DNS or a network connection.
package httpfixture

import (
	"net/http"
	"net/http/httptest"
)

// Transport handles even requests to the configured venue host in memory.
type Transport func(http.ResponseWriter, *http.Request)

// RoundTrip invokes the fixture directly and returns its recorded response.
func (f Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := httptest.NewRecorder()
	f(r, req)
	return r.Result(), nil
}
