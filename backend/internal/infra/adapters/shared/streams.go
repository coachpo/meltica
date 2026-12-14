package shared

import (
	"sync"
	"sync/atomic"

	"github.com/coachpo/meltica/internal/domain/schema"
)

// Tokens never cross a process boundary. A credential or provider change
// constructs a new publisher, so an old alias cannot validate a new session.
var streamEpoch atomic.Uint64

// Streams tracks connection lifetime separately from instrument selection.
// Only a fresh event in a connected, selected stream can supply a live mark.
type Streams struct {
	mu        sync.RWMutex
	instance  uint64
	account   uint64
	connected map[schema.EventType]bool
	selected  map[schema.EventType]map[string]uint64
}

// NewStreams returns a disconnected set of feeds.
func NewStreams() *Streams {
	s := new(Streams)
	s.instance = streamEpoch.Add(1)
	s.connected = make(map[schema.EventType]bool)
	s.selected = make(map[schema.EventType]map[string]uint64)
	return s
}

// Account marks a successful subscription acknowledgement or its revocation.
func (s *Streams) Account(ready bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.account = 0
	if ready {
		s.account = streamEpoch.Add(1)
	}
}

// Private returns zero unless the venue has acknowledged the order stream.
func (s *Streams) Private() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.account
}

// Connect rotates every selected token, including on reconnect. A socket
// being open does not itself populate a price or a strategy signal.
func (s *Streams) Connect(ready bool, feeds ...schema.EventType) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, feed := range feeds {
		s.connected[feed] = ready
		for symbol := range s.selected[feed] {
			s.selected[feed][symbol] = streamEpoch.Add(1)
		}
	}
}

// Select invalidates old signals on removal and re-subscription.
func (s *Streams) Select(feed schema.EventType, symbols []string, active bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.selected[feed] == nil {
		s.selected[feed] = make(map[string]uint64)
	}
	for _, symbol := range symbols {
		if !active {
			delete(s.selected[feed], symbol)
		} else if s.selected[feed][symbol] == 0 {
			s.selected[feed][symbol] = streamEpoch.Add(1)
		}
	}
}

// Gap revokes a price reference even when its socket remains open.
func (s *Streams) Gap(feed schema.EventType, symbol string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.selected[feed][symbol] != 0 {
		s.selected[feed][symbol] = streamEpoch.Add(1)
	}
}

// Stamp is captured before a possible queue or pool delay.
func (s *Streams) Stamp(feed schema.EventType, symbol string) (uint64, uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	switch feed {
	case schema.EventTypeBalanceUpdate, schema.EventTypeExecReport:
		return s.account, s.account
	case schema.EventTypeInstrumentUpdate, schema.ExtensionEventType:
		return s.instance, s.account
	case schema.EventTypeTrade, schema.EventTypeTicker, schema.EventTypeBookSnapshot:
		if s.connected[feed] {
			return s.selected[feed][symbol], s.account
		}
	case schema.EventTypeKlineSummary, schema.EventTypeRiskControl:
		// No independent live market session for derived or control events.
	}
	return 0, s.account
}

// Current reports whether this signal still belongs to the active feed.
func (s *Streams) Current(signal schema.Signal) bool {
	id, _ := s.Stamp(signal.Feed, signal.Symbol)
	return id != 0 && id == signal.Stream && signal.At.UnixMilli() > 0
}
