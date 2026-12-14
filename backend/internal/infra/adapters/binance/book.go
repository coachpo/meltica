package binance

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/cenkalti/backoff/v5"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/adapters/shared"
	"github.com/coachpo/meltica/internal/infra/telemetry"
)

var errOrderbookOutOfSync = errors.New("orderbook out of sync")

// The transition from buffering to streaming and the last buffered diff
// share one lock. Fetching a snapshot never blocks the WebSocket reader.
type bookHandle struct {
	mu        sync.Mutex
	ctx       context.Context
	cancel    context.CancelFunc
	assembler *shared.OrderBookAssembler
	lastSeq   uint64
	seeding   bool
	buffer    []depthDiffMessage
}

func newBookHandle(ctx context.Context, depth int) *bookHandle {
	h := new(bookHandle)
	h.ctx, h.cancel = context.WithCancel(ctx)
	h.assembler = shared.NewOrderBookAssembler(depth)
	return h
}

func (p *Provider) handleDepth(meta symbolMeta, h *bookHandle, diff depthDiffMessage) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil || diff.FinalUpdateID <= h.lastSeq {
		return nil
	}
	if h.seeding {
		h.buffer = append(h.buffer, diff)
		return nil
	}
	if h.lastSeq != 0 {
		err := p.applyDepthLocked(meta, h, diff)
		if err != nil {
			p.publisher.Streams.Gap(schema.EventTypeBookSnapshot, meta.canonical)
		}
		if !errors.Is(err, errOrderbookOutOfSync) {
			return err
		}
	}
	h.buffer = append(h.buffer, diff)
	h.seeding = true
	go p.seedAndReplayBook(meta, h)
	return nil
}

func (p *Provider) seedAndReplayBook(meta symbolMeta, h *bookHandle) {
	retry := backoff.NewExponentialBackOff()
	for h.ctx.Err() == nil {
		snapshot, err := p.fetchDepthSnapshot(h.ctx, meta.rest)
		if err == nil {
			h.mu.Lock()
			err = p.installDepthLocked(meta, h, snapshot)
			if err == nil {
				h.seeding = false
				h.buffer = nil
				h.mu.Unlock()
				return
			}
			h.mu.Unlock()
		}
		p.reportError(fmt.Errorf("seed orderbook %s: %w", meta.canonical, err))
		select {
		case <-h.ctx.Done():
			return
		case <-time.After(retry.NextBackOff()):
		}
	}
}

func (p *Provider) installDepthLocked(meta symbolMeta, h *bookHandle, snapshot depthSnapshotResponse) error {
	if snapshot.LastUpdateID <= 0 {
		return fmt.Errorf("invalid depth snapshot sequence %d", snapshot.LastUpdateID)
	}
	seq := uint64(snapshot.LastUpdateID)
	if seq < h.lastSeq || len(h.buffer) > 0 && seq < h.buffer[0].FirstUpdateID {
		return errOrderbookOutOfSync
	}
	// REST depth has an update ID but no exchange timestamp. Consumers
	// can inspect the seed; only a time-stamped diff supplies a live
	// signal. Local receipt time would outrank buffered, newer sequences.
	payload, err := h.assembler.ApplySnapshot(seq, schema.BookSnapshotPayload{
		Bids: levelsToPriceLevels(snapshot.Bids), Asks: levelsToPriceLevels(snapshot.Asks),
		Checksum: "", LastUpdate: time.Time{}, FirstUpdateID: seq, FinalUpdateID: seq,
	})
	if err != nil {
		return fmt.Errorf("apply snapshot: %w", err)
	}
	h.lastSeq = seq
	p.publishDepth(meta, h, payload)
	sort.SliceStable(h.buffer, func(i, j int) bool { return h.buffer[i].FinalUpdateID < h.buffer[j].FinalUpdateID })
	for i, diff := range h.buffer {
		if err := p.applyDepthLocked(meta, h, diff); err != nil {
			p.publisher.Streams.Gap(schema.EventTypeBookSnapshot, meta.canonical)
			h.buffer = h.buffer[i:]
			return err
		}
	}
	return nil
}

func (p *Provider) applyDepthLocked(meta symbolMeta, h *bookHandle, diff depthDiffMessage) error {
	if diff.FinalUpdateID <= h.lastSeq {
		return nil
	}
	if diff.FirstUpdateID > h.lastSeq+1 {
		return errOrderbookOutOfSync
	}
	payload, applied, err := h.assembler.ApplyDiff(shared.OrderBookDiff{
		SequenceID: diff.FinalUpdateID, PreviousID: nil, Bids: levelsToPriceLevels(diff.Bids), Asks: levelsToPriceLevels(diff.Asks),
		Timestamp: time.UnixMilli(diff.EventTime.Int64()).UTC(),
	})
	if err != nil {
		return fmt.Errorf("apply depth diff: %w", err)
	}
	if applied {
		h.lastSeq = diff.FinalUpdateID
		payload.FirstUpdateID = diff.FirstUpdateID
		p.publishDepth(meta, h, payload)
	}
	return nil
}

func (p *Provider) publishDepth(meta symbolMeta, h *bookHandle, book schema.BookSnapshotPayload) {
	p.publisher.PublishBookSnapshot(h.ctx, meta.canonical, book)
	if p.metrics != nil {
		p.metrics.recordEvent(h.ctx, telemetry.EventTypeBookSnapshot, meta.canonical)
	}
}
