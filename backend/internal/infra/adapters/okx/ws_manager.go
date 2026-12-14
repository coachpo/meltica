package okx

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cenkalti/backoff/v5"
	"github.com/coder/websocket"
	"github.com/goccy/go-json"
)

const (
	okxControlMessageInterval     = 200 * time.Millisecond
	okxMaxSubscriptionsPerRequest = 20
	okxPingInterval               = 20 * time.Second
	okxPingTimeout                = 5 * time.Second
	okxControlWriteTimeout        = 5 * time.Second
	okxMaxReconnectInterval       = 20 * time.Second
	okxReadLimit                  = 2 * 1024 * 1024
)

type wsArgument struct {
	Channel  string `json:"channel"`
	InstID   string `json:"instId,omitempty"`
	InstType string `json:"instType,omitempty"`
}

func (a wsArgument) key() string {
	channel := strings.TrimSpace(strings.ToLower(a.Channel))
	inst := strings.TrimSpace(strings.ToUpper(a.InstID))
	return channel + "|" + inst + "|" + a.InstType
}

type wsRequest struct {
	ID   string       `json:"id,omitempty"`
	Op   string       `json:"op"`
	Args []wsArgument `json:"args"`
}

type wsEnvelope struct {
	Arg    wsArgument        `json:"arg"`
	Action string            `json:"action"`
	Data   []json.RawMessage `json:"data"`
	Event  string            `json:"event"`
	Code   string            `json:"code"`
	Msg    string            `json:"msg"`
}

type wsMessageHandler func(wsEnvelope) error

type wsManager struct {
	baseURL string
	ctx     context.Context
	cancel  context.CancelFunc

	conn   *websocket.Conn
	connMu sync.RWMutex

	msgID atomic.Uint64

	subsMu        sync.Mutex
	subscriptions map[string]wsArgument

	handler    wsMessageHandler
	onError    func(error)
	connection func(bool)

	ready     chan struct{}
	readyOnce sync.Once

	controlMu       sync.Mutex
	lastControlSend time.Time

	login       func() wsLoginRequest
	onConnected func()
}

func newWSManager(ctx context.Context, baseURL string, handler wsMessageHandler, onError func(error)) *wsManager {
	managerCtx, cancel := context.WithCancel(ctx)
	return &wsManager{
		baseURL:         baseURL,
		ctx:             managerCtx,
		cancel:          cancel,
		conn:            nil,
		connMu:          sync.RWMutex{},
		msgID:           atomic.Uint64{},
		subsMu:          sync.Mutex{},
		subscriptions:   make(map[string]wsArgument),
		handler:         handler,
		onError:         onError,
		connection:      nil,
		ready:           make(chan struct{}),
		readyOnce:       sync.Once{},
		controlMu:       sync.Mutex{},
		lastControlSend: time.Time{},
		login:           nil,
		onConnected:     nil,
	}
}

func (sm *wsManager) start() error {
	go func() {
		if err := sm.connectLoop(); err != nil && !errors.Is(err, context.Canceled) {
			sm.reportError(fmt.Errorf("okx ws manager: %w", err))
		}
	}()

	select {
	case <-sm.ready:
		return nil
	case <-time.After(10 * time.Second):
		sm.stop()
		return errors.New("timeout waiting for okx websocket connection")
	case <-sm.ctx.Done():
		return fmt.Errorf("okx websocket context done: %w", sm.ctx.Err())
	}
}

func (sm *wsManager) stop() {
	sm.cancel()
	sm.connMu.Lock()
	conn := sm.conn
	sm.conn = nil
	sm.connMu.Unlock()
	if conn != nil {
		_ = conn.CloseNow()
	}
}

func (sm *wsManager) changeSubscriptions(operation string, subs []wsArgument) error {
	sm.subsMu.Lock()
	defer sm.subsMu.Unlock()
	if err := sm.ctx.Err(); err != nil {
		return fmt.Errorf("change subscription: %w", err)
	}
	change := make([]wsArgument, 0, len(subs))
	add := operation == "subscribe"
	seen := make(map[string]bool, len(subs))
	for _, arg := range subs {
		key := arg.key()
		_, exists := sm.subscriptions[key]
		if !seen[key] && exists != add {
			change = append(change, arg)
			seen[key] = true
		}
	}
	if err := sm.sendBatchedControlRequests(sm.ctx, operation, change); err != nil {
		return err
	}
	for _, arg := range change {
		if add {
			sm.subscriptions[arg.key()] = arg
		} else {
			delete(sm.subscriptions, arg.key())
		}
	}
	return nil
}

func (sm *wsManager) authenticate(conn *websocket.Conn) error {
	ctx, cancel := context.WithTimeout(sm.ctx, okxControlWriteTimeout)
	defer cancel()
	data, err := json.Marshal(sm.login())
	if err != nil {
		return fmt.Errorf("encode login: %w", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
		return fmt.Errorf("write login: %w", err)
	}
	_, raw, err := conn.Read(ctx)
	if err != nil {
		return fmt.Errorf("read login: %w", err)
	}
	var reply wsEnvelope
	if err := json.Unmarshal(raw, &reply); err != nil {
		return fmt.Errorf("decode login: %w", err)
	}
	if reply.Event != "login" || reply.Code != "0" {
		return fmt.Errorf("okx login not acknowledged (code %s)", reply.Code)
	}
	return nil
}

func (sm *wsManager) connectLoop() error {
	backoffCfg := backoff.NewExponentialBackOff()
	backoffCfg.MaxInterval = okxMaxReconnectInterval

	for {
		select {
		case <-sm.ctx.Done():
			return context.Canceled
		default:
		}

		conn, _, err := websocket.Dial(sm.ctx, sm.baseURL, nil)
		if err != nil {
			sm.reportError(fmt.Errorf("dial %s: %w", sm.baseURL, err))
			sleep := backoffCfg.NextBackOff()
			if sleep == backoff.Stop {
				sleep = okxMaxReconnectInterval
			}
			select {
			case <-sm.ctx.Done():
				return context.Canceled
			case <-time.After(sleep):
				continue
			}
		}

		conn.SetReadLimit(okxReadLimit)
		if sm.login != nil {
			if err := sm.authenticate(conn); err != nil {
				_ = conn.CloseNow()
				sm.reportError(err)
				select {
				case <-sm.ctx.Done():
					return context.Canceled
				case <-time.After(backoffCfg.NextBackOff()):
					continue
				}
			}
		}

		sm.controlMu.Lock()
		sm.lastControlSend = time.Time{}
		sm.controlMu.Unlock()

		if err := sm.subscribeAll(conn); err != nil {
			sm.reportError(fmt.Errorf("resubscribe after reconnect: %w", err))
			_ = conn.CloseNow()
			select {
			case <-sm.ctx.Done():
				return context.Canceled
			case <-time.After(backoffCfg.NextBackOff()):
				continue
			}
		}
		if sm.connection != nil {
			sm.connection(true)
		}
		sm.readyOnce.Do(func() { close(sm.ready) })
		backoffCfg.Reset()
		if sm.onConnected != nil {
			sm.onConnected()
		}

		connCtx, connCancel := context.WithCancel(sm.ctx)
		errCh := make(chan error, 2)
		var wg sync.WaitGroup
		wg.Add(2)

		go func() {
			defer wg.Done()
			errCh <- sm.readLoop(connCtx, conn)
		}()

		go func() {
			defer wg.Done()
			errCh <- sm.pingLoop(connCtx, conn)
		}()

		firstErr := <-errCh
		if sm.connection != nil {
			sm.connection(false)
		}
		connCancel()

		sm.connMu.Lock()
		if sm.conn == conn {
			sm.conn = nil
		}
		sm.connMu.Unlock()

		_ = conn.CloseNow()

		wg.Wait()
		close(errCh)

		aggregatedErr := firstErr
		for e := range errCh {
			if aggregatedErr == nil || errors.Is(aggregatedErr, context.Canceled) || errors.Is(aggregatedErr, context.DeadlineExceeded) {
				aggregatedErr = e
			}
		}
		if aggregatedErr != nil && !errors.Is(aggregatedErr, context.Canceled) && !errors.Is(aggregatedErr, context.DeadlineExceeded) {
			sm.reportError(fmt.Errorf("okx websocket connection loop: %w", aggregatedErr))
		}

		sleep := backoffCfg.NextBackOff()
		if sleep == backoff.Stop {
			sleep = okxMaxReconnectInterval
		}
		select {
		case <-sm.ctx.Done():
			return context.Canceled
		case <-time.After(sleep):
		}
	}
}

func (sm *wsManager) subscribeAll(conn *websocket.Conn) error {
	sm.subsMu.Lock()
	defer sm.subsMu.Unlock()
	sm.connMu.Lock()
	sm.conn = conn
	sm.connMu.Unlock()
	if len(sm.subscriptions) == 0 {
		return nil
	}
	args := make([]wsArgument, 0, len(sm.subscriptions))
	for _, arg := range sm.subscriptions {
		args = append(args, arg)
	}
	sort.Slice(args, func(i, j int) bool { return args[i].key() < args[j].key() })
	if err := sm.sendBatchedControlRequests(sm.ctx, "subscribe", args); err != nil {
		return err
	}
	if sm.login == nil {
		return nil
	}

	// A successful write is not a subscription acknowledgement. A rejected
	// orders channel must not leave the private session silently half alive.
	ctx, cancel := context.WithTimeout(sm.ctx, okxControlWriteTimeout)
	defer cancel()
	pending := make(map[string]bool, len(args))
	for _, arg := range args {
		pending[arg.key()] = true
	}
	for len(pending) > 0 {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("private subscription acknowledgement: %w", err)
		}
		var reply wsEnvelope
		if err := json.Unmarshal(data, &reply); err != nil {
			return fmt.Errorf("decode private subscription acknowledgement: %w", err)
		}
		switch reply.Event {
		case "subscribe":
			if reply.Code != "" && reply.Code != "0" {
				return fmt.Errorf("private subscription refused (code %s)", reply.Code)
			}
			delete(pending, reply.Arg.key())
		case "error":
			return fmt.Errorf("private subscription refused (code %s)", reply.Code)
		default:
			if len(reply.Data) > 0 && sm.handler != nil {
				if err := sm.handler(reply); err != nil {
					return fmt.Errorf("early private event: %w", err)
				}
			}
		}
	}
	return nil
}

func (sm *wsManager) sendBatchedControlRequests(ctx context.Context, operation string, args []wsArgument) error {
	if len(args) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = sm.ctx
	}

	chunks := chunkArguments(args, okxMaxSubscriptionsPerRequest)
	for _, chunk := range chunks {
		req := wsRequest{
			ID:   fmt.Sprintf("%d", sm.msgID.Add(1)),
			Op:   strings.ToLower(operation),
			Args: chunk,
		}
		data, err := json.Marshal(req)
		if err != nil {
			return fmt.Errorf("marshal %s request: %w", operation, err)
		}

		sm.controlMu.Lock()
		if err := sm.waitForControlWindowLocked(ctx); err != nil {
			sm.controlMu.Unlock()
			return err
		}

		sm.connMu.RLock()
		conn := sm.conn
		sm.connMu.RUnlock()
		if conn == nil {
			sm.controlMu.Unlock()
			return nil
		}

		writeCtx, cancel := context.WithTimeout(ctx, okxControlWriteTimeout)
		err = conn.Write(writeCtx, websocket.MessageText, data)
		cancel()
		sm.controlMu.Unlock()
		if err != nil {
			return fmt.Errorf("write %s request: %w", operation, err)
		}

		log.Printf("okx ws manager: %s request %+v", operation, req)
	}
	return nil
}

func chunkArguments(args []wsArgument, size int) [][]wsArgument {
	if len(args) == 0 {
		return nil
	}
	if size <= 0 || len(args) <= size {
		snapshot := make([]wsArgument, len(args))
		copy(snapshot, args)
		return [][]wsArgument{snapshot}
	}
	chunks := make([][]wsArgument, 0, (len(args)+size-1)/size)
	for start := 0; start < len(args); start += size {
		end := start + size
		if end > len(args) {
			end = len(args)
		}
		chunk := make([]wsArgument, end-start)
		copy(chunk, args[start:end])
		chunks = append(chunks, chunk)
	}
	return chunks
}

func (sm *wsManager) waitForControlWindowLocked(ctx context.Context) error {
	deadline := sm.lastControlSend.Add(okxControlMessageInterval)
	if time.Now().Before(deadline) {
		wait := time.Until(deadline)
		if wait > 0 {
			select {
			case <-ctx.Done():
				return fmt.Errorf("control window wait canceled: %w", ctx.Err())
			case <-time.After(wait):
			}
		}
	}
	sm.lastControlSend = time.Now()
	return nil
}

func (sm *wsManager) readLoop(ctx context.Context, conn *websocket.Conn) error {
	for {
		select {
		case <-ctx.Done():
			return context.Canceled
		default:
		}
		readCtx, cancel := context.WithTimeout(ctx, okxPingInterval+okxPingTimeout)
		_, data, err := conn.Read(readCtx)
		cancel()
		if err != nil {
			return fmt.Errorf("read websocket: %w", err)
		}
		trimmed := strings.TrimSpace(string(data))
		if trimmed == "" {
			continue
		}
		if trimmed == "pong" {
			continue
		}
		if trimmed == "ping" || strings.Contains(trimmed, "\"event\":\"ping\"") {
			_ = sm.writePong(ctx, conn)
			continue
		}
		var envelope wsEnvelope
		if err := json.Unmarshal(data, &envelope); err != nil {
			return fmt.Errorf("decode websocket message: %w", err)
		}
		if envelope.Event == "error" {
			return fmt.Errorf("okx websocket error %s: %s", strings.TrimSpace(envelope.Code), strings.TrimSpace(envelope.Msg))
		}
		if len(envelope.Data) == 0 {
			continue
		}
		if sm.handler != nil {
			if err := sm.handler(envelope); err != nil {
				return fmt.Errorf("handle websocket message: %w", err)
			}
		}
	}
}

func (sm *wsManager) pingLoop(ctx context.Context, conn *websocket.Conn) error {
	ticker := time.NewTicker(okxPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return context.Canceled
		case <-ticker.C:
			if err := sm.writePing(ctx, conn); err != nil {
				return err
			}
		}
	}
}

func (sm *wsManager) writePing(ctx context.Context, conn *websocket.Conn) error {
	// OKX expects just the string "ping", not a JSON object
	writeCtx, cancel := context.WithTimeout(ctx, okxPingTimeout)
	defer cancel()
	if err := conn.Write(writeCtx, websocket.MessageText, []byte("ping")); err != nil {
		return fmt.Errorf("write ping: %w", err)
	}
	return nil
}

func (sm *wsManager) writePong(ctx context.Context, conn *websocket.Conn) error {
	// OKX expects just the string "pong", not a JSON object
	writeCtx, cancel := context.WithTimeout(ctx, okxPingTimeout)
	defer cancel()
	if err := conn.Write(writeCtx, websocket.MessageText, []byte("pong")); err != nil {
		return fmt.Errorf("write pong: %w", err)
	}
	return nil
}

func (sm *wsManager) reportError(err error) {
	if err == nil {
		return
	}
	if sm.ctx.Err() == nil && sm.onError != nil {
		sm.onError(err)
	}
}
