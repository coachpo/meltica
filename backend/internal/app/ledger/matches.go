package ledger

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/coachpo/meltica/internal/domain/funds"
	"github.com/coachpo/meltica/internal/domain/orderstore"
	"github.com/coachpo/meltica/internal/domain/outboxstore"
	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/shopspring/decimal"
)

// Preserve a missed WS boundary even if a later signed lookup first
// records only an aggregate. Delayed FULL receipts must still account for
// the volume and value observed before the lookup.
func fillBoundaries(order orderstore.Progress, report schema.ExecReportPayload, pending map[string]string) (map[string]string, error) {
	stored, _ := order.Metadata["fillBoundaries"].(map[string]any)
	if len(stored) == 0 && len(pending) == 0 && report.State != schema.ExecReportStatePARTIAL {
		return nil, nil
	}
	conflict := fmt.Errorf("%w: receipt contradicts a known fill boundary", outboxstore.ErrQuarantine)
	if pending == nil {
		pending = make(map[string]string, len(stored))
	}
	for qty, raw := range stored {
		price, _ := raw.(string)
		if known := pending[qty]; known != "" && !funds.SameAmount(known, price) {
			return nil, conflict
		}
		pending[qty] = price
	}
	merged, ok := orderstore.MergeFills(pending, report)
	if !ok {
		return nil, conflict
	}
	if report.State == schema.ExecReportStatePARTIAL {
		// Retain verified prefixes across both ordinary fills and recovery.
		return merged, nil
	}
	return pending, nil
}

// A lookup can jump over several private fills whose projections failed.
// Retain each observed cumulative boundary and its venue time, so a replay
// can add that trade's fee without charging it to the whole aggregate.
// A quantity without evidence of a last trade stays an aggregate.
func recordCumulative(ctx context.Context, tx orderstore.Tx, order orderstore.Progress, key orderstore.Key, report schema.ExecReportPayload, fill orderstore.Execution, prices map[string]string, trades map[string]time.Time) error {
	if len(trades) == 0 {
		if err := tx.RecordExecution(ctx, fill); err != nil {
			return fmt.Errorf("store cumulative execution: %w", err)
		}
		return nil
	}
	end, _ := funds.Amount(fill.ExecutionID)
	delta, _ := funds.Amount(fill.Quantity)
	start := end.Sub(delta)
	cuts := []decimal.Decimal{end}
	for raw := range trades {
		q, _ := funds.Amount(raw)
		if q.GreaterThan(start) && q.LessThan(end) && prices[raw] != "" {
			cuts = append(cuts, q)
		}
	}
	slices.SortFunc(cuts, func(a, b decimal.Decimal) int { return a.Cmp(b) })
	// Keep the locked row immutable while deriving deltas for this single
	// transaction. Never emit intermediate strategy callbacks.
	order.Metadata = map[string]any{"filledQuantity": order.Metadata["filledQuantity"], "avgFillPrice": order.Metadata["avgFillPrice"]}
	for _, q := range cuts {
		at := trades[q.String()]
		if at.IsZero() {
			at = time.UnixMilli(fill.TradedAt)
		}
		step := report
		if q.LessThan(end) {
			step.State = schema.ExecReportStatePARTIAL
			step.FilledQuantity, step.AvgFillPrice = q.String(), prices[q.String()]
			size, _ := funds.Amount(order.Quantity)
			step.RemainingQty = size.Sub(q).String()
			step.CommissionAmount, step.CommissionAsset, step.LastQuantity = "", "", ""
		} else if len(cuts) > 1 && step.LastQuantity == "" {
			// A fee without its own quantity cannot be apportioned.
			step.CommissionAmount, step.CommissionAsset = "", ""
		}
		part, _, err := incrementalFill(order, key, step, at)
		if err != nil {
			return err
		}
		if err := tx.RecordExecution(ctx, *part); err != nil {
			return fmt.Errorf("store cumulative interval: %w", err)
		}
		order.Metadata["filledQuantity"], order.Metadata["avgFillPrice"] = step.FilledQuantity, step.AvgFillPrice
	}
	return nil
}

// A WS cumulative delta may span several trades, even if its last-trade
// commission covers only one. Split it only when the FULL receipt proves
// every existing boundary and value. The last part replaces the aggregate
// under the same cumulative key in the same order transaction.
func recordMatches(ctx context.Context, tx orderstore.Tx, order orderstore.Progress, key orderstore.Key, report schema.ExecReportPayload, advancing bool) error {
	var prior decimal.Decimal
	var spans []orderstore.ExecutionSpan
	if raw, ok := order.Metadata["filledQuantity"].(string); ok {
		prior, _ = funds.Amount(raw)
	}
	if prior.IsPositive() {
		var err error
		spans, err = tx.ExecutionSpans(ctx, order.ID)
		if err != nil {
			return fmt.Errorf("read prior executions: %w", err)
		}
	}
	matches, err := refineMatches(report, prior, spans, advancing)
	if err != nil {
		return err
	}
	for _, part := range matches {
		if part.known {
			if part.Fee != "" {
				if err := tx.CompleteExecutionFee(ctx, order.ID, part.end, part.Fee, part.FeeAsset, part.Quantity); err != nil {
					return fmt.Errorf("complete match fee: %w", err)
				}
			}
			continue
		}
		fill := orderstore.Execution{OrderID: order.ID, Provider: key.Provider, ExecutionID: part.end, Quantity: part.Quantity, Price: part.Price,
			Fee: nil, FeeAsset: nil, Liquidity: "", TradedAt: report.Timestamp.UnixMilli(),
			Metadata: map[string]any{"tradeId": part.TradeID, "state": report.State, "eventSymbol": key.Symbol}}
		if part.Fee != "" {
			fill.Fee, fill.FeeAsset = &part.Fee, &part.FeeAsset
		}
		if err := tx.RecordExecution(ctx, fill); err != nil {
			return fmt.Errorf("persist match: %w", err)
		}
	}
	return nil
}

type matchPart struct {
	schema.MatchedFill
	end   string
	known bool
}

// reports have already passed Progress.Accepts, including exact total and
// weighted price checks. Recompute the same rounded cumulative VWAPs used
// by incrementalFill when comparing a previously estimated delta.
func refineMatches(report schema.ExecReportPayload, prior decimal.Decimal, spans []orderstore.ExecutionSpan, advancing bool) ([]matchPart, error) {
	conflict := fmt.Errorf("%w: receipt conflicts with recorded fills", outboxstore.ErrQuarantine)
	total, _ := funds.Amount(report.FilledQuantity)
	if !advancing && total.GreaterThan(prior) {
		return nil, conflict
	}
	parts := make([]matchPart, len(report.Matches))
	boundaries := map[string]int{"0": 0}
	values := make([]decimal.Decimal, len(parts)+1)
	marked := make([]decimal.Decimal, len(parts)+1)
	var end decimal.Decimal
	for i, m := range report.Matches {
		q, _ := funds.Amount(m.Quantity)
		p, _ := funds.Amount(m.Price)
		end = end.Add(q)
		values[i+1] = values[i].Add(q.Mul(p))
		marked[i+1] = values[i+1].DivRound(end, 36).Mul(end)
		parts[i] = matchPart{MatchedFill: m, end: end.String(), known: false}
		boundaries[parts[i].end] = i + 1
	}
	var covered decimal.Decimal
	for _, old := range spans {
		finish, ok := funds.Amount(old.End)
		if !ok || finish.GreaterThan(prior) {
			return nil, conflict
		}
		if finish.GreaterThan(total) {
			continue
		}
		qty, ok := funds.Amount(old.Quantity)
		if !ok || !qty.IsPositive() {
			return nil, conflict
		}
		a, starts := boundaries[finish.Sub(qty).String()]
		b, ends := boundaries[finish.String()]
		if !starts || !ends || a >= b {
			return nil, conflict
		}
		exact := values[b].Sub(values[a]).DivRound(qty, 36)
		delta := marked[b].Sub(marked[a]).DivRound(qty, 36)
		if !funds.SameAmount(exact.String(), old.Price) && !funds.SameAmount(delta.String(), old.Price) {
			return nil, conflict
		}
		if b == a+1 {
			m := &parts[a]
			if old.TradeID != "" && m.TradeID != "" && old.TradeID != m.TradeID {
				return nil, conflict
			}
			if old.Fee != "" && m.Fee != "" {
				previous, e1 := decimal.NewFromString(old.Fee)
				incoming, e2 := decimal.NewFromString(m.Fee)
				if e1 != nil || e2 != nil || old.FeeAsset != m.FeeAsset || !previous.Equal(incoming) {
					return nil, conflict
				}
			}
			m.known = true
		} else if old.Fee != "" || old.TradeID != "" {
			return nil, conflict
		}
		covered = covered.Add(qty)
	}
	if prior.GreaterThan(total) {
		// A partial receipt cannot apportion an overlapping larger aggregate.
		return parts[:boundaries[covered.String()]], nil
	}
	if !covered.Equal(prior) {
		return nil, conflict
	}
	return parts, nil
}
