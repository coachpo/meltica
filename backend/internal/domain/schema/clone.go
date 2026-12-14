// Package schema defines canonical event types and helper utilities.
package schema

// CopyEvent copies the contents of src into dst, performing deep copies of
// mutable payload fields. dst must not be nil.
func CopyEvent(dst, src *Event) {
	if dst == nil || src == nil {
		return
	}
	*dst = *src
	dst.returned = false
	dst.Payload = CloneValue(src.Payload)
}

// CloneValue isolates JSON settings and event payloads with nested mutable data.
func CloneValue(payload any) any {
	switch v := payload.(type) {
	case nil:
		return nil
	case BookSnapshotPayload:
		return cloneBookSnapshotPayload(v)
	case *BookSnapshotPayload:
		if v == nil {
			return nil
		}
		cloned := cloneBookSnapshotPayload(*v)
		return &cloned
	case TradePayload:
		return v
	case *TradePayload:
		if v == nil {
			return nil
		}
		cloned := *v
		return &cloned
	case TickerPayload:
		return v
	case *TickerPayload:
		if v == nil {
			return nil
		}
		cloned := *v
		return &cloned
	case ExecReportPayload:
		return cloneExecutionReport(v)
	case *ExecReportPayload:
		if v == nil {
			return nil
		}
		cloned := cloneExecutionReport(*v)
		return &cloned
	case RiskControlPayload:
		return cloneRiskControlPayload(v)
	case *RiskControlPayload:
		if v == nil {
			return nil
		}
		cloned := cloneRiskControlPayload(*v)
		return &cloned
	case InstrumentUpdatePayload:
		return cloneInstrumentUpdatePayload(v)
	case *InstrumentUpdatePayload:
		if v == nil {
			return nil
		}
		cloned := cloneInstrumentUpdatePayload(*v)
		return &cloned
	case []byte:
		return append([]byte(nil), v...)
	case map[string]any:
		return CloneMap(v)
	case []any:
		return cloneSliceAny(v)
	case []string:
		return append([]string(nil), v...)
	default:
		return v
	}
}

func cloneBookSnapshotPayload(payload BookSnapshotPayload) BookSnapshotPayload {
	cloned := payload
	if len(payload.Bids) > 0 {
		cloned.Bids = clonePriceLevels(payload.Bids)
	}
	if len(payload.Asks) > 0 {
		cloned.Asks = clonePriceLevels(payload.Asks)
	}
	return cloned
}

func cloneInstrumentUpdatePayload(payload InstrumentUpdatePayload) InstrumentUpdatePayload {
	cloned := payload
	cloned.Instrument = CloneInstrument(payload.Instrument)
	return cloned
}

func cloneRiskControlPayload(payload RiskControlPayload) RiskControlPayload {
	cloned := payload
	if payload.Metrics != nil {
		metrics := make(map[string]string, len(payload.Metrics))
		for k, v := range payload.Metrics {
			metrics[k] = v
		}
		cloned.Metrics = metrics
	}
	return cloned
}

func clonePriceLevels(levels []PriceLevel) []PriceLevel {
	if len(levels) == 0 {
		return nil
	}
	out := make([]PriceLevel, len(levels))
	copy(out, levels)
	return out
}

// CloneMap isolates mutable JSON configuration values before sharing them with scripts or callers.
func CloneMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = CloneValue(v)
	}
	return out
}

func cloneExecutionReport(v ExecReportPayload) ExecReportPayload {
	v.Matches = append([]MatchedFill(nil), v.Matches...)
	if v.RejectReason != nil {
		reason := *v.RejectReason
		v.RejectReason = &reason
	}
	return v
}

func cloneSliceAny(src []any) []any {
	if src == nil {
		return nil
	}
	out := make([]any, len(src))
	for i := range src {
		out[i] = CloneValue(src[i])
	}
	return out
}
