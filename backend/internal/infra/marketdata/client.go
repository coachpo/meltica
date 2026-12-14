// Package marketdata reads anonymous, public market feeds. It has no
// dependency on the execution adapters and no signing or order endpoint.
package marketdata

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	json "github.com/goccy/go-json"
	"golang.org/x/time/rate"

	"github.com/coachpo/meltica/internal/domain/market"
)

// Client shares public rate budgets across downloads and stream repair.
type Client struct {
	http    *http.Client
	okx     string
	binance map[string]string
	ws      map[string]string
	limits  map[string]*budget
	now     func() time.Time
}

type budget struct {
	limiter *rate.Limiter
	mu      sync.Mutex
	blocked time.Time
}

// New uses fixed public hosts and refuses HTTP redirects. UM and CM share
// one weight budget; leave room for interactive catalog requests.
func New() *Client {
	httpClient := new(http.Client)
	httpClient.Timeout = 15 * time.Second
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c := &Client{
		http: httpClient, now: time.Now,
		okx: "https://www.okx.com/api/v5",
		binance: map[string]string{
			"SPOT":   "https://data-api.binance.vision/api/v3",
			"UM":     "https://fapi.binance.com/fapi/v1",
			"CM":     "https://dapi.binance.com/dapi/v1",
			"OPTION": "https://eapi.binance.com/eapi/v1",
		},
		ws: map[string]string{
			"okx":    "wss://ws.okx.com/ws/v5/business",
			"SPOT":   "wss://data-stream.binance.vision/ws/",
			"UM":     "wss://fstream.binance.com/market/ws/",
			"CM":     "wss://dstream.binance.com/ws/",
			"OPTION": "wss://fstream.binance.com/public/ws/",
		}, limits: make(map[string]*budget),
	}
	for name, r := range map[string]int{"okx": 5, "SPOT": 45, "futures": 32, "OPTION": 16, "ws": 2} {
		b := new(budget)
		burst := max(r, 20)
		if name == "okx" || name == "ws" {
			burst = 1
		}
		b.limiter = rate.NewLimiter(rate.Limit(r), burst)
		c.limits[name] = b
	}
	return c
}

func wait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("public feed wait: %w", ctx.Err())
	}
}

func (b *budget) acquire(ctx context.Context, cost int) error {
	if err := b.limiter.WaitN(ctx, cost); err != nil {
		return fmt.Errorf("rate budget: %w", err)
	}
	for {
		b.mu.Lock()
		pause := time.Until(b.blocked)
		b.mu.Unlock()
		if pause <= 0 {
			return nil
		}
		if err := wait(ctx, pause); err != nil {
			return err
		}
	}
}

func (b *budget) block(delay time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if until := time.Now().Add(delay); until.After(b.blocked) {
		b.blocked = until
	}
}

func retryAfter(raw string) time.Duration {
	if d, err := time.ParseDuration(raw + "s"); err == nil && d > 0 {
		return d
	}
	if t, err := http.ParseTime(raw); err == nil && t.After(time.Now()) {
		return time.Until(t)
	}
	return 2 * time.Second
}

func (c *Client) get(ctx context.Context, group string, weight int, endpoint string, params url.Values, dst any) error {
	budget := c.limits[group]
	if budget == nil {
		return fmt.Errorf("unknown market data service")
	}
	var last error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			if err := wait(ctx, time.Duration(1<<(attempt-1))*250*time.Millisecond); err != nil {
				return err
			}
		}
		if err := budget.acquire(ctx, weight); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+params.Encode(), nil)
		if err != nil {
			return fmt.Errorf("prepare public request: %w", err)
		}
		res, err := c.http.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("public request: %w", ctx.Err())
			}
			last = err
			continue
		}
		data, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil {
			last = err
			continue
		}
		code := ""
		msg := ""
		if len(data) > 0 && data[0] == '{' && (group == "okx" || res.StatusCode != http.StatusOK) {
			var envelope struct {
				Code    json.RawMessage `json:"code"`
				Message string          `json:"msg"`
				Data    json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(data, &envelope); err == nil {
				code = strings.Trim(string(envelope.Code), "\"")
				msg = envelope.Message
				if group == "okx" && code == "0" {
					data = envelope.Data
				}
			}
		}
		if res.StatusCode != http.StatusOK || (group == "okx" && code != "0") {
			last = fmt.Errorf("public %s: HTTP %d %s %s", req.URL.Path, res.StatusCode, code, msg)
			if res.StatusCode == 429 || res.StatusCode == 418 || code == "50011" || code == "50040" {
				delay := retryAfter(res.Header.Get("Retry-After"))
				budget.block(delay)
				if res.StatusCode == 418 || delay > time.Minute {
					return fmt.Errorf("rate limited, wait %s: %w", delay, last)
				}
				continue
			}
			if res.StatusCode >= 500 {
				continue
			}
			return last
		}
		if len(data) == 0 || string(data) == "null" {
			return errors.New("empty public response")
		}
		if err := json.Unmarshal(data, dst); err != nil {
			return fmt.Errorf("invalid %s response: %w", req.URL.Path, err)
		}
		return nil
	}
	return fmt.Errorf("public data retries exhausted: %w", last)
}

func (c *Client) ok(ctx context.Context, path string, params url.Values, dst any) error {
	return c.get(ctx, market.OKX, 1, c.okx+path, params, dst)
}

func (c *Client) bin(ctx context.Context, segment, path string, params url.Values, weight int, dst any) error {
	group := segment
	if group == "UM" || group == "CM" {
		group = "futures"
	}
	return c.get(ctx, group, weight, c.binance[segment]+path, params, dst)
}

func number(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}
func integer(n int64) string { return strconv.FormatInt(n, 10) }
