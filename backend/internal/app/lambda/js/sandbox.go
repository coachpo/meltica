package js

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coachpo/meltica/internal/app/lambda/strategies"
	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/marketplace"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/domain/simulation"
	"github.com/dop251/goja"
)

// Sandbox uses the same module, create(env) and callback ABI as Strategy.
// Its only execution capability is a concrete in-memory simulation.Engine;
// it has no Attach operation and cannot receive a live BaseLambda.
type Sandbox struct {
	release     context.CancelFunc
	instance    *Instance
	handler     *goja.Object
	events      []schema.EventType
	book        *simulation.Engine
	instrument  market.Instrument
	provider    string
	now         int64
	last        float64
	seq         uint64
	notice      *simulation.Notice
	knownOrders map[string]simulation.Order
}

func randomStream(seed int64) func() float64 {
	key := sha256.Sum256([]byte("meltica:" + strconv.FormatInt(seed, 10)))
	random := rand.NewChaCha8(key)
	return func() float64 { return float64(random.Uint64()>>11) / (1 << 53) }
}

// A native JS object has a stable property order. Go-backed maps do not.
func jsValue(rt *goja.Runtime, input any) (goja.Value, error) {
	switch v := input.(type) {
	case map[string]any:
		object := rt.NewObject()
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			value, err := jsValue(rt, v[k])
			if err != nil {
				return nil, err
			}
			if err := object.DefineDataProperty(k, value, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_TRUE); err != nil {
				return nil, fmt.Errorf("bind %s: %w", k, err)
			}
		}
		return object, nil
	case []any:
		arr := make([]any, len(v))
		for j, entry := range v {
			val, err := jsValue(rt, entry)
			if err != nil {
				return nil, err
			}
			arr[j] = val
		}
		return rt.NewArray(arr...), nil
	default:
		return rt.ToValue(v), nil
	}
}

// NewSandbox sets the clock and PRNG before any module code executes.
// The sequence seed is caller supplied, never derived from future prices.
func NewSandbox(ctx context.Context, module *Module, config map[string]any, i market.Instrument, book *simulation.Engine, start, seed int64, logger *log.Logger) (*Sandbox, error) {
	if module == nil || book == nil || start <= 0 {
		return nil, fmt.Errorf("sandbox requires a revision, book and starting time")
	}
	s := new(Sandbox)
	s.knownOrders = make(map[string]simulation.Order)
	s.book, s.now, s.instrument = book, start, i
	s.provider = i.Venue + ":" + i.Segment
	s.events = slices.Clone(module.Metadata.Events)
	// Do not expose today's listing state or the time of catalog discovery
	// as a historical signal. Price and quantity rules are frozen inputs.
	s.instrument.Observed, s.instrument.RetainedTermsAt = 0, 0
	s.instrument.Listed, s.instrument.State = false, ""
	life, cancel := context.WithCancel(ctx)
	watchdog := time.AfterFunc(InitializationTimeout, cancel)
	defer watchdog.Stop()
	vm, err := newInstance(life, module, func(rt *goja.Runtime) {
		rt.SetRandSource(randomStream(seed))
		rt.SetTimeSource(func() time.Time { return time.UnixMilli(s.now).UTC() })
	})
	if err != nil {
		cancel()
		return nil, err
	}
	s.instance = vm
	cfg := schema.CloneMap(config)
	if cfg == nil {
		cfg = make(map[string]any)
	}
	// The live dry-run guard intentionally prevents *all* fills. Only the
	// private copy handed to this isolated, brokerless VM may match orders.
	cfg["dry_run"] = false
	runtime := s.helpers()
	if module.Contract == marketplace.QuoteContract {
		runtime["quotePrices"] = s.book.QuotePrices
	}
	env, err := vm.Execute(func(rt *goja.Runtime, _ *goja.Object) (goja.Value, error) {
		return jsValue(rt, map[string]any{
			"config": cfg, "metadata": strategies.CloneMetadata(module.Metadata), "events": slices.Clone(s.events),
			"runtime": runtime,
			"helpers": map[string]any{"durationMs": strategies.DurationMillis, "log": makeLogHelper(logger), "sleep": func(raw any) { s.now += parseSleepDuration(raw).Milliseconds() }},
		})
	})
	if err != nil {
		cancel()
		vm.Close()
		return nil, err
	}
	s.handler, err = createHandler(vm, module.Name, env)
	if err != nil {
		cancel()
		return nil, err
	}
	if !watchdog.Stop() || life.Err() != nil {
		cancel()
		vm.Close()
		return nil, fmt.Errorf("sandbox initialization canceled")
	}
	s.release = cancel
	return s, nil
}

// Close interrupts the VM and joins an active callback.
func (s *Sandbox) Close() { s.release(); s.instance.Close() }

// Time is the strategy-visible time in milliseconds, including modelled sleep.
func (s *Sandbox) Time() int64 { return s.now }

func (s *Sandbox) account() simulation.Balance {
	if s.notice != nil {
		return s.notice.Account
	}
	return s.book.Balance()
}
func (s *Sandbox) openOrders() []simulation.Order {
	// Use only delivered reports and instructions that have been sent
	// by this callback's time, not the current state of the matching book.
	orders := make([]simulation.Order, 0, len(s.knownOrders))
	for _, o := range s.knownOrders {
		if o.Sent > s.now {
			continue
		}
		if o.CancelAt > s.now+(o.Due-o.Sent) {
			o.CancelAt = 0
		}
		orders = append(orders, o)
	}
	slices.SortFunc(orders, func(a, b simulation.Order) int { return cmp.Compare(a.ID, b.ID) })
	return orders
}

// CancelOrder keeps a successfully queued local instruction visible to
// subsequent callbacks. Only a script acts on intermediate reports.
func (s *Sandbox) CancelOrder(at int64, id string) error {
	order, known := s.knownOrders[id]
	var err error
	if s.notice != nil {
		if !known {
			return fmt.Errorf("order not cancelable in this run")
		}
		err = s.book.CancelReported(at, id)
	} else {
		err = s.book.Cancel(at, id)
	}
	if err != nil {
		return fmt.Errorf("cancel simulated order: %w", err)
	}
	if known {
		order.CancelAt = at + (order.Due - order.Sent)
		s.knownOrders[id] = order
	}
	return nil
}

func (s *Sandbox) helpers() map[string]any {
	return map[string]any{
		"isSimulation":   func() bool { return true },
		"isDryRun":       func() bool { return false },
		"providers":      func() []string { return []string{s.provider} },
		"selectProvider": func(...any) string { return s.provider },
		"getInstrument": func() market.Instrument {
			return s.instrument.Clone()
		},
		"isTradingActive": func() bool { return s.book.Active() && s.instrument.TradableAt(s.now) },
		"getLastPrice":    func() float64 { return s.last },
		"getBidPrice":     func() float64 { return s.state().Bid },
		"getAskPrice":     func() float64 { return s.state().Ask },
		"getMarketState":  s.state,
		"getAccount":      s.account,
		"getOpenOrders":   s.openOrders,
		"openOrderCount": func(side string) (int, error) {
			direction, err := parseTradeSide(side)
			if err != nil {
				return 0, err
			}
			n := 0
			for _, o := range s.openOrders() {
				if strings.EqualFold(o.Side, string(direction)) {
					n++
				}
			}
			return n, nil
		},
		"submitMarketOrder": func(provider string, side any, qty string, symbol ...string) (string, error) {
			return s.submit(provider, symbol, side, qty, nil, true)
		},
		"submitOrder": func(provider string, side any, qty string, price any, symbol ...string) (string, error) {
			return s.submit(provider, symbol, side, qty, price, false)
		},
		"placeOrder":  func(intent simulation.Intent) (string, error) { return s.QueueOrder(s.now, intent) },
		"cancelOrder": func(id string) error { return s.CancelOrder(s.now, id) },
	}
}

type sandboxQuote struct {
	Last    float64 `json:"last"`
	Bid     float64 `json:"bid"`
	Ask     float64 `json:"ask"`
	Spread  float64 `json:"spread"`
	Percent float64 `json:"spreadPct"`
}

func (s *Sandbox) state() sandboxQuote {
	var out sandboxQuote
	bid, ask := s.book.BidAsk()
	out.Last = s.last
	out.Bid, _ = strconv.ParseFloat(bid, 64)
	out.Ask, _ = strconv.ParseFloat(ask, 64)
	if out.Bid > 0 && out.Ask > 0 {
		out.Spread = out.Ask - out.Bid
		out.Percent = out.Spread / out.Bid * 100
	}
	return out
}

func (s *Sandbox) submit(provider string, symbols []string, side any, qty string, price any, isMarket bool) (string, error) {
	if provider != "" && provider != s.provider || len(symbols) > 1 || len(symbols) == 1 && symbols[0] != s.instrument.NativeID {
		return "", fmt.Errorf("order outside simulation scope")
	}
	direction, err := parseTradeSide(side)
	if err != nil {
		return "", err
	}
	var intent simulation.Intent
	intent.Side, intent.Quantity, intent.Type = string(direction), qty, "MARKET"
	if !isMarket {
		raw, err := parsePriceString(price)
		if err != nil {
			return "", err
		}
		if raw != nil {
			intent.Price = *raw
		}
		intent.Type = "LIMIT"
	}
	return s.QueueOrder(s.now, intent)
}

// QueueOrder records a script or operator instruction. The engine can
// already have processed a later rejection in the same batch, but this
// private copy stays pending until the corresponding notice is delivered.
func (s *Sandbox) QueueOrder(at int64, intent simulation.Intent) (string, error) {
	order, err := s.book.Submit(at, intent)
	if err != nil {
		return "", fmt.Errorf("queue simulated order: %w", err)
	}
	s.knownOrders[order.ID] = order
	return order.ID, nil
}

func (s *Sandbox) dispatch(method string, typ schema.EventType, payload any, extra ...any) error {
	if !slices.Contains(s.events, typ) {
		return nil
	}
	s.seq++
	var evt schema.Event
	evt.EventID = fmt.Sprintf("sim-%d", s.seq)
	evt.SeqProvider = s.seq
	evt.Provider, evt.Symbol, evt.Type = s.provider, s.instrument.NativeID, typ
	if b, ok := payload.(schema.BalanceUpdatePayload); ok {
		evt.Symbol = b.Currency
	}
	evt.IngestTS = time.UnixMilli(s.now).UTC()
	evt.EmitTS = evt.IngestTS
	evt.Payload = payload
	// No Go context/deadline, history iterator, or archive handle is exposed.
	args := append([]any{nil, evt, payload}, extra...)
	_, err := s.instance.Execute(func(rt *goja.Runtime, _ *goja.Object) (goja.Value, error) {
		return invokeFunction(rt, s.handler, s.handler, method, args)
	})
	if err != nil && !errors.Is(err, ErrFunctionMissing) {
		return fmt.Errorf("simulation %s: %w", method, err)
	}
	return nil
}

// Observe delivers only this available print. A positive-volume closed bar
// also yields one explicitly named close proxy for trade-only strategies.
func (s *Sandbox) Observe(p market.Point, feed string, received int64) error {
	s.now = max(s.now, received)
	at := time.UnixMilli(p.ReadyAt(feed)).UTC()
	s.last, _ = strconv.ParseFloat(p.Price, 64)
	if err := s.Notices(received); err != nil {
		return err
	}
	tradeID := strconv.FormatInt(p.Sequence, 10)
	if feed == market.Bars {
		k := schema.KlineSummaryPayload{OpenPrice: p.Open, ClosePrice: p.Price, HighPrice: p.High, LowPrice: p.Low, Volume: p.Quantity, OpenTime: time.UnixMilli(p.Time).UTC(), CloseTime: at}
		if err := s.dispatch("onKlineSummary", schema.EventTypeKlineSummary, k); err != nil {
			return err
		}
		tradeID = "bar-close:" + tradeID
	}
	if p.Quantity != "0" {
		side := map[string]schema.TradeSide{"buy": schema.TradeSideBuy, "sell": schema.TradeSideSell}[p.Side]
		trade := schema.TradePayload{TradeID: tradeID, Side: side, Price: p.Price, Quantity: p.Quantity, Timestamp: at}
		if err := s.dispatch("onTrade", schema.EventTypeTrade, trade, s.last); err != nil {
			return err
		}
	}
	if slices.Contains(s.events, schema.EventTypeTicker) {
		bid, ask := s.book.BidAsk()
		ticker := schema.TickerPayload{LastPrice: p.Price, BidPrice: bid, AskPrice: ask, Volume24h: "", Timestamp: at}
		if err := s.dispatch("onTicker", schema.EventTypeTicker, ticker); err != nil {
			return err
		}
	}
	return nil
}

// Notices delivers order reports only after the submission callback returns.
func (s *Sandbox) Notices(received int64) error {
	s.now = max(s.now, received)
	defer func() { s.notice = nil }()
	for _, n := range s.book.Drain() {
		s.notice = &n
		o := n.Order
		if o.State == "ACK" || o.State == "PARTIAL" {
			// A prior callback in this batch may have canceled this order
			// after the engine copied the report. The request belongs to
			// the local submission stream, not to the venue acknowledgement.
			if at := s.knownOrders[o.ID].CancelAt; at != 0 && (o.CancelAt == 0 || at < o.CancelAt) {
				o.CancelAt = at
			}
			s.knownOrders[o.ID] = o
		} else {
			delete(s.knownOrders, o.ID)
		}
		var p schema.ExecReportPayload
		p.ClientOrderID, p.ExchangeOrderID, p.State = o.ID, o.ID, schema.ExecReportState(o.State)
		p.Quantity, p.FilledQuantity, p.Price, p.AvgFillPrice, p.RemainingQty = o.Quantity, o.Filled, o.Price, o.Average, n.Remaining
		p.Timestamp = time.UnixMilli(n.At).UTC()
		p.Side = schema.TradeSideBuy
		if o.Side == "SELL" {
			p.Side = schema.TradeSideSell
		}
		p.OrderType = schema.OrderTypeLimit
		if o.Type == "MARKET" {
			p.OrderType = schema.OrderTypeMarket
		}
		if n.Fill != nil {
			p.CommissionAmount, p.CommissionAsset = n.Fill.Fee, n.Fill.FeeAsset
		}
		method := map[string]string{"ACK": "onOrderAcknowledged", "PARTIAL": "onOrderPartialFill", "FILLED": "onOrderFilled", "CANCELLED": "onOrderCancelled", "EXPIRED": "onOrderExpired", "REJECTED": "onOrderRejected"}[o.State]
		var extra []any
		if o.State == "REJECTED" {
			p.RejectReason = &o.Reason
			extra = append(extra, o.Reason)
		}
		if err := s.dispatch(method, schema.EventTypeExecReport, p, extra...); err != nil {
			return err
		}
		if n.Fill != nil {
			asset := s.instrument.Settle
			if s.instrument.Model == "spot" {
				base := schema.BalanceUpdatePayload{Timestamp: p.Timestamp, Currency: s.instrument.Base, Total: n.Account.Position, Available: n.FreeUnits}
				if err := s.dispatch("onBalanceUpdate", schema.EventTypeBalanceUpdate, base); err != nil {
					return err
				}
				asset = s.instrument.Quote
			}
			balance := schema.BalanceUpdatePayload{Timestamp: p.Timestamp, Currency: asset, Total: n.Account.Cash, Available: n.Account.Free}
			if err := s.dispatch("onBalanceUpdate", schema.EventTypeBalanceUpdate, balance); err != nil {
				return err
			}
		}
	}
	return nil
}
