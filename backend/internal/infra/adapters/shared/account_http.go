package shared

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/coachpo/meltica/internal/domain/funds"
)

// AccountHTTP refuses redirects, including a POST-preserving 307. A
// signature or key must never be forwarded to another URL.
func AccountHTTP(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Jar: nil, Transport: nil, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// AccountRequest constructs an outbound request to a fixed API host,
// separately from any incoming control request or operator-provided URL.
func AccountRequest(ctx context.Context, method, endpoint string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, funds.ErrUnavailable
	}
	if req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Host != req.Host {
		return nil, funds.ErrUnavailable
	}
	switch req.URL.Host {
	case "openapi.okx.com", "api.binance.com", "fapi.binance.com", "dapi.binance.com", "papi.binance.com", "eapi.binance.com":
	default:
		return nil, funds.ErrUnavailable
	}
	return req, nil
}

// PrivateResponse reads a bounded account response once. Never expose
// the signed URL or the venue response as the text of a public error.
func PrivateResponse(resp *http.Response, err error) (int, []byte, error) {
	if err != nil {
		return 0, nil, funds.ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	const limit = 4 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500 || resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return resp.StatusCode, nil, funds.ErrUnavailable
	}
	return resp.StatusCode, body, nil
}
