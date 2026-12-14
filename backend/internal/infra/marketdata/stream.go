package marketdata

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
	json "github.com/goccy/go-json"

	"github.com/coachpo/meltica/internal/domain/market"
)

// Stream consumes one public WebSocket session. Returning an error ends
// the session; the archive owns reconnection, backfill and stale detection.
func (c *Client) Stream(ctx context.Context, i market.Instrument, feed string, connected func(), emit func(market.Point) error) error {
	if !i.Supports(feed) || (feed != market.Trades && feed != market.Aggregates) {
		return fmt.Errorf("select a trade feed for streaming")
	}
	if err := c.limits["ws"].acquire(ctx, 1); err != nil {
		return err
	}
	endpoint := c.ws["okx"]
	if i.Venue == market.Binance {
		stream := "@aggTrade"
		if i.Segment == "OPTION" {
			stream = "@optionTrade"
		}
		endpoint = c.ws[i.Segment] + url.PathEscape(strings.ToLower(i.NativeID)) + stream
	}
	dial, cancel := context.WithTimeout(ctx, 12*time.Second)
	conn, _, err := websocket.Dial(dial, endpoint, nil)
	cancel()
	if err != nil {
		return fmt.Errorf("open public stream: %w", err)
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(1 << 20)
	if i.Venue == market.OKX {
		if err := subscribe(ctx, conn, i.NativeID); err != nil {
			return err
		}
	}
	// Binance selects one raw stream in the WebSocket URL. The
	// upgrade establishes transport, not availability of a trade.
	connected()
	stream, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer stop()
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stream.Done():
				return
			case <-ticker.C:
				timeout, end := context.WithTimeout(stream, 6*time.Second)
				var err error
				if i.Venue == market.OKX {
					err = conn.Write(timeout, websocket.MessageText, []byte("ping"))
				} else {
					err = conn.Ping(timeout)
				}
				end()
				if err != nil {
					return
				}
			}
		}
	}()
	defer func() { stop(); <-done }()
	for {
		r := stream
		var cancelRead context.CancelFunc
		if i.Venue == market.OKX {
			r, cancelRead = context.WithTimeout(stream, 35*time.Second)
		}
		_, data, err := conn.Read(r)
		if cancelRead != nil {
			cancelRead()
		}
		if err != nil {
			return fmt.Errorf("read public stream: %w", err)
		}
		if string(data) == "pong" {
			continue
		}
		if err := decodeFrame(i, data, c.now().UnixMilli(), emit); err != nil {
			return err
		}
	}
}

type channelMessage struct {
	Event string `json:"event"`
	Code  string `json:"code"`
	Arg   struct {
		Channel string `json:"channel"`
		ID      string `json:"instId"`
	} `json:"arg"`
	Data []okxTrade `json:"data"`
}

func readChannel(data []byte, symbol string) (channelMessage, error) {
	var msg channelMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		return msg, fmt.Errorf("decode public stream: %w", err)
	}
	if msg.Arg.Channel != "trades-all" || msg.Arg.ID != symbol || msg.Event != "" && msg.Event != "subscribe" || msg.Code != "" && msg.Code != "0" ||
		msg.Event == "subscribe" && len(msg.Data) != 0 {
		return msg, fmt.Errorf("unexpected OKX stream or refused subscription: %s", msg.Code)
	}
	return msg, nil
}

// Require the specific subscription receipt before starting heartbeats.
// Pongs or unsolicited data cannot extend the acknowledgement deadline.
func subscribe(ctx context.Context, conn *websocket.Conn, symbol string) error {
	wait, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	args := []map[string]string{{"channel": "trades-all", "instId": symbol}}
	sub, err := json.Marshal(map[string]any{"op": "subscribe", "args": args})
	if err != nil {
		return fmt.Errorf("encode public subscription: %w", err)
	}
	if err := conn.Write(wait, websocket.MessageText, sub); err != nil {
		return fmt.Errorf("subscribe to trades: %w", err)
	}
	_, data, err := conn.Read(wait)
	if err != nil {
		return fmt.Errorf("read public subscription: %w", err)
	}
	msg, err := readChannel(data, symbol)
	if err != nil {
		return err
	}
	if msg.Event != "subscribe" {
		return fmt.Errorf("missing OKX subscription confirmation")
	}
	return nil
}

func decodeFrame(i market.Instrument, data []byte, at int64, emit func(market.Point) error) error {
	if i.Venue == market.OKX {
		msg, err := readChannel(data, i.NativeID)
		if err != nil {
			return err
		}
		for _, row := range msg.Data {
			p, err := row.point(i.NativeID, "okx:trades-all", at)
			if err != nil {
				return err
			}
			if err := emit(p); err != nil {
				return err
			}
		}
		return nil
	}
	if i.Segment == "OPTION" {
		var msg struct {
			Kind      string `json:"e"`
			Published int64  `json:"E"`
			Symbol    string `json:"s"`
			ID        int64  `json:"t"`
			Time      int64  `json:"T"`
			Price     string `json:"p"`
			Size      string `json:"q"`
			Side      string `json:"S"`
			Type      string `json:"X"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			return fmt.Errorf("decode options stream: %w", err)
		}
		if msg.Symbol != i.NativeID || msg.Kind != "trade" || msg.ID <= 0 || msg.Time <= 0 || (msg.Side != "BUY" && msg.Side != "SELL") {
			return fmt.Errorf("invalid option trade frame")
		}
		var p market.Point
		p.Time, p.Sequence, p.Origin, p.Received = msg.Time, msg.ID, "binance:optionTrade:"+msg.Type, at
		p.Side = strings.ToLower(msg.Side)
		var err error
		if p.Price, err = numeric(msg.Price, false); err != nil {
			return err
		}
		if p.Quantity, err = numeric(msg.Size, false); err != nil {
			return err
		}
		return emit(p)
	}
	var row aggregate
	if err := json.Unmarshal(data, &row); err != nil {
		return fmt.Errorf("decode aggregate stream: %w", err)
	}
	if row.Event != "aggTrade" || row.Symbol != i.NativeID || row.Market != 0 && row.Market != map[string]int{"UM": 1, "CM": 2}[i.Segment] {
		return fmt.Errorf("unexpected aggregate trade stream")
	}
	p, err := row.point("binance:aggTrade", at)
	if err != nil {
		return err
	}
	return emit(p)
}
