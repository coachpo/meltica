package core

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/pool"
)

// SubmitOrder submits a limit order to the selected provider.
func (l *BaseLambda) SubmitOrder(ctx context.Context, signal schema.Signal, provider, symbol string, side schema.TradeSide, quantity string, price *string) error {
	return l.submit(ctx, signal, provider, symbol, side, quantity, price, schema.OrderTypeLimit)
}

// SubmitMarketOrder submits a market order in base-asset units.
func (l *BaseLambda) SubmitMarketOrder(ctx context.Context, signal schema.Signal, provider, symbol string, side schema.TradeSide, quantity string) error {
	return l.submit(ctx, signal, provider, symbol, side, quantity, nil, schema.OrderTypeMarket)
}

func (l *BaseLambda) submit(ctx context.Context, signal schema.Signal, provider, symbol string, side schema.TradeSide, quantity string, price *string, kind schema.OrderType) error {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return fmt.Errorf("order provider required")
	}
	if _, ok := l.providerSet[provider]; !ok && len(l.providerSet) > 0 {
		return fmt.Errorf("order provider %q not configured for lambda %s", provider, l.id)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("submit order: %w", err)
	}
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if symbol == "" {
		symbol = l.singleSymbol(provider)
	}
	if _, allowed := l.providerSymbols[provider][symbol]; !allowed {
		return fmt.Errorf("order symbol %q not configured for provider %s", symbol, provider)
	}
	if l.IsDryRun() {
		display := "market"
		if price != nil {
			display = *price
		}
		l.logger.Printf("[%s] dry-run: skip submit order provider=%s symbol=%s side=%s qty=%s price=%s", l.id, provider, symbol, side, quantity, display)
		return nil
	}
	if l.orderSubmitter == nil || l.riskManager == nil || l.orderStore == nil {
		return fmt.Errorf("live order path not configured")
	}
	if l.pools == nil {
		return fmt.Errorf("pool manager not configured")
	}
	version := l.riskManager.Generation()
	req, release, err := pool.AcquireOrderRequest(ctx, l.pools)
	if err != nil {
		return fmt.Errorf("acquire order request from pool: %w", err)
	}
	defer release()

	// OKX accepts at most 32 alphanumerics. Keep the full random UUID,
	// without separators, and resolve ownership from the recorded order.
	id := uuid.New()
	req.ClientOrderID = hex.EncodeToString(id[:])
	req.ConsumerID = l.config.OriginID
	req.Signal = signal
	req.GateVersion = version
	req.Provider = provider
	req.Symbol = symbol
	req.Side = side
	req.OrderType = kind
	req.Quantity = strings.TrimSpace(quantity)
	req.Price = price
	if kind == schema.OrderTypeLimit {
		req.TIF = "GTC"
	}
	req.Timestamp = time.Now().UTC()

	reservationPrice, err := l.riskManager.ReserveOrder(ctx, req)
	if err != nil {
		l.emitRiskControlEvent(ctx, l.buildRiskControlPayload(provider, symbol, err))
		return fmt.Errorf("risk check failed: %w", err)
	}
	admission, err := l.orderSubmitter.Prepare(ctx, *req)
	if err != nil {
		l.riskManager.ReleaseOrder(req.ClientOrderID)
		l.emitRiskControlEvent(ctx, l.buildRiskControlPayload(provider, symbol, err))
		return fmt.Errorf("pre-trade checks failed: %w", err)
	}
	defer admission.Release()
	metadata := map[string]any{"awaitingDispatch": true, "reservationPrice": reservationPrice.String(), "debitWallet": admission.Wallet, "debitAsset": admission.Asset}
	if req.TIF != "" {
		metadata["tif"] = req.TIF
	}
	order := orderstore.Order{
		Owner: admission.Owner, OriginID: l.config.OriginID,
		ID: id.String(), Provider: provider, StrategyInstance: l.id, ClientOrderID: req.ClientOrderID,
		Symbol: req.Symbol, Side: string(side), Type: string(kind), Quantity: req.Quantity, Price: price,
		State: "PENDING", PlacedAt: req.Timestamp.UnixMilli(), ExternalReference: "", Metadata: metadata,
	}
	if err := l.orderStore.CreateOrder(ctx, order); err != nil {
		l.riskManager.ReleaseOrder(req.ClientOrderID)
		return fmt.Errorf("persist order: %w", err)
	}
	err = l.riskManager.BeforeDispatch(ctx, req.ClientOrderID)
	if err == nil {
		if armErr := l.orderStore.ArmOrder(ctx, order.ID, admission.Owner); armErr != nil {
			err = fmt.Errorf("order persistence not confirmed")
		}
	}
	if err == nil {
		err = admission.Dispatch()
	}
	if err != nil {
		if !errors.Is(err, schema.ErrOrderOutcomeUnknown) {
			l.emitRiskControlEvent(ctx, l.buildRiskControlPayload(provider, symbol, err))
			completed := time.Now().UnixMilli()
			update := orderstore.OrderUpdate{
				OnlyPending: true,
				ID:          id.String(), State: string(schema.ExecReportStateREJECTED), ExternalReference: "",
				AcknowledgedAt: nil, CompletedAt: &completed, Metadata: map[string]any{"localRejection": true, "error": err.Error()},
			}
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if saveErr := l.orderStore.UpdateOrder(saveCtx, update); saveErr != nil {
				l.riskManager.LocalRejectionPending(req.ClientOrderID)
				return fmt.Errorf("submit order %s: %w; persist failure: %w", req.ClientOrderID, err, saveErr)
			}
			l.riskManager.ReleaseOrder(req.ClientOrderID)
		}
		return fmt.Errorf("submit order %s: %w", req.ClientOrderID, err)
	}
	l.orderCount.Add(1)
	return nil
}

// OpenOrderCount exposes only this instance's reservations. The caller
// receives no other account's order IDs, credentials or balance details.
func (l *BaseLambda) OpenOrderCount(key schema.MarketKey, side schema.TradeSide) (int, error) {
	if l.riskManager == nil {
		return 0, fmt.Errorf("order ledger unavailable")
	}
	if _, ok := l.providerSymbols[key.Provider][key.Symbol]; !ok {
		return 0, fmt.Errorf("order count requires a scoped market")
	}
	return l.riskManager.OpenCount(l.config.OriginID, key, side), nil
}
