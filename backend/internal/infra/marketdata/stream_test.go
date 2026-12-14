package marketdata

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coder/websocket"
)

func TestTradeFrameIdentityAndTime(t *testing.T) {
	for _, item := range []struct {
		venue, segment, symbol, raw, side string
		id, ts                            int64
	}{
		{"binance", "SPOT", "BTCUSDT", `{"e":"aggTrade","E":1797042957013,"s":"BTCUSDT","a":4164469983,"p":"47422.40000000","q":"0.21099000","f":7018722542,"l":7018722547,"T":1797042957012,"m":false,"M":true}`, "buy", 4164469983, 1797042957012},
		{"binance", "UM", "BTCUSDT", `{"e":"aggTrade","E":1797043702924,"a":3622079036,"s":"BTCUSDT","p":"47431.50","q":"0.007","nq":"0.007","f":8508120275,"l":8508120275,"T":1797043702774,"m":true,"st":1}`, "sell", 3622079036, 1797043702774},
		{"binance", "OPTION", "BTC-261213-47250-P", `{"e":"trade","E":1797043705954,"T":1797043705953,"s":"BTC-261213-47250-P","t":67,"p":"310.000","q":"0.20","X":"MARKET","S":"BUY","m":false}`, "buy", 67, 1797043705953},
		{"okx", "SPOT", "BTC-USDT", `{"arg":{"channel":"trades-all","instId":"BTC-USDT"},"data":[{"instId":"BTC-USDT","tradeId":"1105784579","px":"47419.3","sz":"0.00001","side":"buy","ts":"1797042954849","source":"0"}]}`, "buy", 1105784579, 1797042954849},
	} {
		i := market.Instrument{Scope: market.Scope{Venue: item.venue, Segment: item.segment}, NativeID: item.symbol}
		var points []market.Point
		collect := func(p market.Point) error { points = append(points, p); return nil }
		err := decodeFrame(i, []byte(item.raw), 123, collect)
		if err != nil || len(points) != 1 || points[0].Sequence != item.id || points[0].Side != item.side || points[0].Time != item.ts || points[0].Received != 123 {
			t.Errorf("%s %s: %+v %v", item.segment, item.symbol, points, err)
		}
		i.NativeID = "other"
		if err := decodeFrame(i, []byte(item.raw), 123, collect); err == nil {
			t.Error("wrong symbol crossed streams")
		}
	}
}

func TestPublicStreamStopsAtConsumerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		_, b, err := conn.Read(r.Context())
		if err != nil || !strings.Contains(string(b), "trades-all") {
			t.Error("not a raw subscription")
			return
		}
		for range 2 {
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"event":"subscribe","arg":{"channel":"trades-all","instId":"BTC-USDT"}}`))
		}
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"arg":{"channel":"trades-all","instId":"BTC-USDT"},"data":[{"instId":"BTC-USDT","tradeId":"41","px":"10","sz":"2","side":"sell","ts":"240000"}]}`))
	}))
	defer srv.Close()
	c := New()
	c.ws["okx"] = "ws" + strings.TrimPrefix(srv.URL, "http")
	i := market.Instrument{Scope: market.Scope{Venue: market.OKX}, NativeID: "BTC-USDT", Feeds: []string{market.Trades}}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	stop := errors.New("stop")
	opened := 0
	err := c.Stream(ctx, i, market.Trades, func() { opened++ }, func(point market.Point) error {
		if opened != 1 {
			t.Error("trade arrived before subscription acknowledgement", opened)
		}
		if point.Sequence != 41 {
			t.Errorf("sequence: %+v", point)
		}
		return stop
	})
	if !errors.Is(err, stop) || opened != 1 {
		t.Fatal(err)
	}
}

func TestQuietPublicStreamSignalsOnceWithoutAPrint(t *testing.T) {
	for _, venue := range []string{market.OKX, market.Binance} {
		t.Run(venue, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				if venue == market.OKX {
					if _, _, err := conn.Read(ctx); err != nil {
						return
					}
					for range 2 {
						if err := conn.Write(ctx, websocket.MessageText, []byte(`{"event":"subscribe","arg":{"channel":"trades-all","instId":"BTC-USDT"}}`)); err != nil {
							return
						}
					}
				}
				<-ctx.Done()
			}))
			defer srv.Close()
			c := New()
			endpoint := "ws" + strings.TrimPrefix(srv.URL, "http")
			i := market.Instrument{Scope: market.Scope{Venue: venue, Segment: "SPOT"}, NativeID: "BTC-USDT", Feeds: []string{market.Trades}}
			if venue == market.OKX {
				c.ws["okx"] = endpoint
			} else {
				i.NativeID, i.Feeds = "BTCUSDT", []string{market.Aggregates}
				c.ws["SPOT"] = endpoint + "/ws/"
			}
			opened, prints := 0, 0
			err := c.Stream(ctx, i, i.Feeds[0], func() { opened++; cancel() }, func(market.Point) error { prints++; return nil })
			if err == nil || opened != 1 || prints != 0 || !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("quiet %s: opened=%d prints=%d %v", venue, opened, prints, err)
			}
		})
	}
}

func TestRefusedOrUnrelatedSubscriptionsCannotSignalReadiness(t *testing.T) {
	i := market.Instrument{Scope: market.Scope{Venue: market.OKX}, NativeID: "BTC-USDT"}
	for _, frame := range []string{
		`{"event":"subscribe","arg":{"channel":"trades-all","instId":"OTHER"}}`,
		`{"event":"subscribe","arg":{"channel":"trades","instId":"BTC-USDT"}}`,
		`{"event":"error","code":"60012","arg":{"channel":"trades-all","instId":"BTC-USDT"}}`,
		`{"event":"subscribe","code":"60012","arg":{"channel":"trades-all","instId":"BTC-USDT"}}`,
		`{"event":"unsubscribe","arg":{"channel":"trades-all","instId":"BTC-USDT"}}`,
	} {
		if err := decodeFrame(i, []byte(frame), 42, func(market.Point) error { t.Error("status sent to book"); return nil }); err == nil {
			t.Error("accepted refused/unrelated subscription", frame)
		}
	}
}

func TestPublicStreamRequiresTheAcknowledgementBeforeTrading(t *testing.T) {
	const point = `{"arg":{"channel":"trades-all","instId":"BTC-USDT"},"data":[{"instId":"BTC-USDT","tradeId":"41","px":"10","sz":"2","side":"sell","ts":"240000"}]}`
	for _, tc := range []struct{ name, first string }{
		{"trade instead of acknowledgement", point},
		{"interleaved acknowledgement and trade", strings.Replace(point, `{"arg"`, `{"event":"subscribe","arg"`, 1)},
		{"pong instead of acknowledgement", "pong"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				if _, _, err := conn.Read(ctx); err != nil {
					return
				}
				_ = conn.Write(ctx, websocket.MessageText, []byte(tc.first))
				_ = conn.Write(ctx, websocket.MessageText, []byte(point))
			}))
			defer srv.Close()
			c := New()
			c.ws["okx"] = "ws" + strings.TrimPrefix(srv.URL, "http")
			i := market.Instrument{Scope: market.Scope{Venue: market.OKX}, NativeID: "BTC-USDT", Feeds: []string{market.Trades}}
			var connected, prints int
			err := c.Stream(ctx, i, market.Trades, func() { connected++ }, func(market.Point) error { prints++; return nil })
			if err == nil || connected != 0 || prints != 0 || ctx.Err() != nil {
				t.Fatalf("unconfirmed channel: opened=%d trades=%d err=%v", connected, prints, err)
			}
		})
	}
}
