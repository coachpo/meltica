package contextstore

import (
	"errors"
	"maps"
	"slices"
	"sync"
)

// PendingChanges remembers resources whose durable definition or intent may
// differ from memory. It is process-local: only a new, verified startup reads
// the authoritative definitions. Independent manual stops add to the set if
// their own commits cannot be verified.
type PendingChanges struct {
	mu    sync.RWMutex
	names map[string]struct{}
}

// Observe records an ambiguous result, not a confirmed rollback.
func (p *PendingChanges) Observe(name string, err error) {
	if !errors.Is(err, ErrUnverified) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.names == nil {
		p.names = make(map[string]struct{})
	}
	p.names[name] = struct{}{}
}

// Any reports whether another configuration write would be unsafe.
func (p *PendingChanges) Any() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return len(p.names) > 0
}

// Contains guards against overwriting unknown settings with a stop snapshot.
func (p *PendingChanges) Contains(name string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	_, ok := p.names[name]
	return ok
}

// Names lists only object identifiers, never settings or storage diagnostics.
func (p *PendingChanges) Names() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return slices.Sorted(maps.Keys(p.names))
}

// BeginWrite enters the short permission and persistence boundary. On
// success the caller must release it before any venue or factory I/O.
type BeginWrite func() (release func(), err error)
