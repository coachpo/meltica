package core

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/pool"
)

func TestSelectProviderDeterministic(t *testing.T) {
	cfg := Config{
		Providers: []string{"alpha", "beta", "gamma"},
		ProviderSymbols: map[string][]string{
			"alpha": []string{"BTC-USDT"},
			"beta":  []string{"BTC-USDT"},
			"gamma": []string{"BTC-USDT"},
		},
	}
	base := NewBaseLambda("lambda-select", cfg, nil, nil, nil, nil, nil, nil)

	testCases := []struct {
		seed uint64
		want string
	}{
		{seed: 0, want: "alpha"},
		{seed: 1, want: "beta"},
		{seed: 2, want: "gamma"},
		{seed: 3, want: "alpha"},
		{seed: 4, want: "beta"},
	}

	for _, tc := range testCases {
		got, err := base.SelectProvider(tc.seed)
		if err != nil {
			t.Fatalf("SelectProvider(%d) unexpected error: %v", tc.seed, err)
		}
		if got != tc.want {
			t.Fatalf("SelectProvider(%d) = %s, want %s", tc.seed, got, tc.want)
		}
	}
}

func TestBaseLambdaHandlesExtensionEvents(t *testing.T) {
	poolMgr := pool.NewPoolManager()
	if err := poolMgr.RegisterPool("Event", 8, 0, func() any { return new(schema.Event) }); err != nil {
		t.Fatalf("register pool: %v", err)
	}
	bus := eventbus.NewMemoryBus(eventbus.MemoryConfig{
		BufferSize:    8,
		FanoutWorkers: 1,
		Pools:         poolMgr,
	})
	strategy := &testExtensionStrategy{}
	cfg := Config{
		Providers:       []string{"okx"},
		ProviderSymbols: map[string][]string{"okx": []string{"BTC-USDT"}},
	}
	lambda := NewBaseLambda("lambda-ext", cfg, bus, nil, poolMgr, strategy, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh, err := lambda.Start(ctx)
	if err != nil {
		t.Fatalf("start lambda: %v", err)
	}
	evt, err := poolMgr.BorrowEventInst(ctx)
	if err != nil {
		t.Fatalf("borrow event: %v", err)
	}
	evt.EventID = "ext-evt"
	evt.Provider = "okx"
	evt.Symbol = "BTC-USDT"
	evt.Type = schema.ExtensionEventType
	evt.Payload = map[string]any{"foo": "bar"}

	if err := bus.Publish(ctx, evt); err != nil {
		t.Fatalf("publish extension event: %v", err)
	}

	time.Sleep(50 * time.Millisecond)
	cancel()
	for range errCh {
	}
	if len(strategy.received) != 1 {
		t.Fatalf("expected strategy to receive extension payload, got %d", len(strategy.received))
	}
	if payload, ok := strategy.received[0].(map[string]any); !ok || payload["foo"] != "bar" {
		t.Fatalf("unexpected payload: %v", strategy.received[0])
	}
}

func TestRiskControlEventPublishFailureOwnership(t *testing.T) {
	ctx := context.Background()
	poolMgr := pool.NewPoolManager()
	if err := poolMgr.RegisterPool("Event", 1, 0, func() any { return new(schema.Event) }); err != nil {
		t.Fatalf("register pool: %v", err)
	}

	publishErr := errors.New("publish failed after taking ownership")
	bus := &reclaimingFailureBus{pools: poolMgr, err: publishErr}
	cfg := Config{
		Providers:       []string{"okx"},
		ProviderSymbols: map[string][]string{"okx": []string{"BTC-USDT"}},
	}
	lambda := NewBaseLambda("lambda-risk", cfg, bus, nil, poolMgr, nil, nil, nil)
	payload := schema.RiskControlPayload{
		StrategyID: "lambda-risk",
		Provider:   "okx",
		Symbol:     "BTC-USDT",
		Status:     schema.RiskControlStatusTriggered,
		Reason:     "risk limit breached",
		Timestamp:  time.Unix(1, 0).UTC(),
	}

	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				t.Fatalf("BaseLambda must not reclaim event after Bus.Publish takes ownership: %v", recovered)
			}
		}()
		lambda.emitRiskControlEvent(ctx, payload)
	}()

	if !bus.published {
		t.Fatal("expected risk-control event to be published")
	}
	if bus.captured.Type != schema.EventTypeRiskControl {
		t.Fatalf("expected risk-control event type, got %s", bus.captured.Type)
	}
	reclaimed, ok, err := poolMgr.TryBorrowEventInst()
	if err != nil {
		t.Fatalf("try borrow reclaimed event: %v", err)
	}
	if !ok || reclaimed == nil {
		t.Fatalf("expected bus-owned publish failure to return the event exactly once, ok=%t reclaimed=%v", ok, reclaimed)
	}
	poolMgr.ReturnEventInst(reclaimed)
	if err := poolMgr.Shutdown(ctx); err != nil {
		t.Fatalf("pool shutdown: %v", err)
	}
}

type reclaimingFailureBus struct {
	pools     *pool.PoolManager
	err       error
	published bool
	captured  schema.Event
}

func (b *reclaimingFailureBus) Publish(_ context.Context, evt *schema.Event) error {
	b.published = true
	schema.CopyEvent(&b.captured, evt)
	if b.pools != nil {
		b.pools.ReturnEventInst(evt)
	}
	return b.err
}

func (*reclaimingFailureBus) Subscribe(context.Context, schema.EventType) (eventbus.SubscriptionID, *eventbus.Subscription, error) {
	return "", nil, errors.New("reclaiming failure bus does not support subscriptions")
}

func (*reclaimingFailureBus) Unsubscribe(eventbus.SubscriptionID) {}

func (*reclaimingFailureBus) Close() {}

type testExtensionStrategy struct {
	received []any
}

func (s *testExtensionStrategy) OnTrade(context.Context, *schema.Event, schema.TradePayload, float64) {
}
func (s *testExtensionStrategy) OnTicker(context.Context, *schema.Event, schema.TickerPayload) {}
func (s *testExtensionStrategy) OnBookSnapshot(context.Context, *schema.Event, schema.BookSnapshotPayload) {
}
func (s *testExtensionStrategy) OnKlineSummary(context.Context, *schema.Event, schema.KlineSummaryPayload) {
}
func (s *testExtensionStrategy) OnInstrumentUpdate(context.Context, *schema.Event, schema.InstrumentUpdatePayload) {
}
func (s *testExtensionStrategy) OnBalanceUpdate(context.Context, *schema.Event, schema.BalanceUpdatePayload) {
}
func (s *testExtensionStrategy) OnOrderFilled(context.Context, *schema.Event, schema.ExecReportPayload) {
}
func (s *testExtensionStrategy) OnOrderRejected(context.Context, *schema.Event, schema.ExecReportPayload, string) {
}
func (s *testExtensionStrategy) OnOrderPartialFill(context.Context, *schema.Event, schema.ExecReportPayload) {
}
func (s *testExtensionStrategy) OnOrderCancelled(context.Context, *schema.Event, schema.ExecReportPayload) {
}
func (s *testExtensionStrategy) OnOrderAcknowledged(context.Context, *schema.Event, schema.ExecReportPayload) {
}
func (s *testExtensionStrategy) OnOrderExpired(context.Context, *schema.Event, schema.ExecReportPayload) {
}
func (s *testExtensionStrategy) OnRiskControl(context.Context, *schema.Event, schema.RiskControlPayload) {
}
func (s *testExtensionStrategy) OnExtensionEvent(_ context.Context, _ *schema.Event, payload any) {
	s.received = append(s.received, payload)
}
func (s *testExtensionStrategy) SubscribedEvents() []schema.EventType {
	return []schema.EventType{schema.ExtensionEventType}
}
func (s *testExtensionStrategy) WantsCrossProviderEvents() bool { return false }

type riskObserver struct {
	testExtensionStrategy
	receivedRisk []string
}

func (s *riskObserver) OnRiskControl(_ context.Context, _ *schema.Event, payload schema.RiskControlPayload) {
	s.receivedRisk = append(s.receivedRisk, payload.StrategyID)
}

func TestRiskNoticesDoNotCrossInstanceBoundaries(t *testing.T) {
	observer := &riskObserver{}
	lambda := NewBaseLambda("mine", Config{Providers: []string{"paper"}, ProviderSymbols: map[string][]string{"paper": {"ETH-USDT"}}}, nil, nil, nil, observer, nil, nil)
	for _, payload := range []schema.RiskControlPayload{
		{StrategyID: "other"}, {StrategyID: "mine"}, {StrategyID: "other", KillSwitchEngaged: true}, {StrategyID: ""},
	} {
		lambda.handleEvent(t.Context(), schema.EventTypeRiskControl, &schema.Event{Provider: "paper", Symbol: "ETH-USDT", Payload: payload})
	}
	if !slices.Equal(observer.receivedRisk, []string{"mine", "other", ""}) {
		t.Fatalf("notices: %v", observer.receivedRisk)
	}
}
