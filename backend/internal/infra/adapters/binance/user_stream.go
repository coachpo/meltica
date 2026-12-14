package binance

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/cenkalti/backoff/v5"
	"github.com/coder/websocket"
	json "github.com/goccy/go-json"
)

func (p *Provider) runUserDataStream(ctx context.Context) {
	retry := backoff.NewExponentialBackOff()
	retry.MaxInterval = binanceMaxReconnectInterval
	for ctx.Err() == nil {
		err := p.consumeUserDataStream(ctx, retry.Reset)
		if ctx.Err() != nil {
			return
		}
		p.reportError(fmt.Errorf("binance user stream: %w", err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry.NextBackOff()):
		}
	}
}

// A subscription belongs to a single socket. Every reconnect needs a new
// timestamp, signature and acknowledged subscription ID.
func (p *Provider) consumeUserDataStream(ctx context.Context, connected func()) error {
	handshake, cancel := context.WithTimeout(ctx, p.opts.httpTimeoutDuration())
	defer cancel()
	conn, _, err := websocket.Dial(handshake, p.opts.privateMeta.websocketAPIURL, nil)
	if err != nil {
		return fmt.Errorf("dial private WebSocket: %w", err)
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(binanceReadLimit)
	timestamp := p.clock().UnixMilli()
	window := p.opts.recvWindowDuration().Milliseconds()
	fields := url.Values{
		"apiKey":     {p.opts.Config.APIKey},
		"timestamp":  {strconv.FormatInt(timestamp, 10)},
		"recvWindow": {strconv.FormatInt(window, 10)},
	}
	const requestID = "subscribe"
	request, err := json.Marshal(map[string]any{
		"id": requestID, "method": "userDataStream.subscribe.signature",
		"params": map[string]any{
			"apiKey": p.opts.Config.APIKey, "timestamp": timestamp, "recvWindow": window,
			"signature": signPayload(fields.Encode(), p.opts.Config.APISecret),
		},
	})
	if err != nil {
		return fmt.Errorf("encode subscription: %w", err)
	}
	if err := conn.Write(handshake, websocket.MessageText, request); err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	_, raw, err := conn.Read(handshake)
	if err != nil {
		return fmt.Errorf("subscription acknowledgement: %w", err)
	}
	var ack struct {
		ID     string `json:"id"`
		Status int    `json:"status"`
		Result struct {
			SubscriptionID *int64 `json:"subscriptionId"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &ack); err != nil {
		return fmt.Errorf("decode subscription acknowledgement: %w", err)
	}
	if ack.ID != requestID || ack.Status != http.StatusOK || ack.Result.SubscriptionID == nil {
		return fmt.Errorf("subscription not acknowledged (status %d)", ack.Status)
	}
	cancel()
	connected()
	// Deltas may have been lost during a disconnect. Never roll them
	// forward from a previous connection's snapshot.
	p.balanceMu.Lock()
	clear(p.balances)
	p.balanceSession = time.Now().UTC().Format(time.RFC3339Nano)
	p.balanceMu.Unlock()
	if err := p.publishBalanceSnapshot(ctx); err != nil {
		p.reportError(fmt.Errorf("binance balance snapshot: %w", err))
	}
	p.publisher.Streams.Account(true)
	defer p.publisher.Streams.Account(false)
	// An idle account may legitimately produce no events. Test transport
	// liveness with protocol pings, never a business age limit on fills.
	stream, stop := context.WithCancel(ctx)
	finished := make(chan struct{})
	defer func() { stop(); <-finished }()
	go func() {
		defer close(finished)
		timer := time.NewTicker(binancePingInterval)
		defer timer.Stop()
		for {
			select {
			case <-stream.Done():
				return
			case <-timer.C:
				ping, cancel := context.WithTimeout(stream, binancePingTimeout)
				failed := conn.Ping(ping) != nil
				cancel()
				if failed {
					stop()
					return
				}
			}
		}
	}()
	for {
		_, data, err := conn.Read(stream)
		if err != nil {
			return fmt.Errorf("read user event: %w", err)
		}
		var frame struct {
			SubscriptionID *int64          `json:"subscriptionId"`
			Event          json.RawMessage `json:"event"`
		}
		if err := json.Unmarshal(data, &frame); err != nil {
			return fmt.Errorf("decode user event: %w", err)
		}
		if frame.SubscriptionID == nil || *frame.SubscriptionID != *ack.Result.SubscriptionID {
			continue
		}
		var header userDataEvent
		if err := json.Unmarshal(frame.Event, &header); err != nil {
			return fmt.Errorf("decode event type: %w", err)
		}
		if header.EventType == "eventStreamTerminated" {
			return fmt.Errorf("user stream terminated")
		}
		p.handleUserDataMessage(frame.Event)
	}
}
