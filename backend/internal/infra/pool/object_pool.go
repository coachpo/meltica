package pool

import (
	"container/list"
	"context"
	"fmt"
	"reflect"
	"sync"
)

type lease uint8

const (
	freeLease lease = iota
	pooledLease
	transientLease
	queuedLease
)

// The free list, borrower queue and lease ownership change under a single
// lock. No goroutine or channel is needed for an uncontended borrow.
type objectPool struct {
	mu         sync.Mutex
	name       string
	objectType string
	capacity   int
	free       []PooledObject
	vacant     int
	replace    func() PooledObject
	leased     map[PooledObject]lease
	queue      list.List
	queueSize  int
	closed     bool
	drained    chan struct{}
}

type waiter struct {
	count   int
	ready   chan struct{}
	entry   *list.Element
	objects []PooledObject
	err     error
}

func newObjectPool(name string, capacity, queueSize int, factory func() any) (*objectPool, error) {
	if capacity <= 0 {
		return nil, fmt.Errorf("pool %s: capacity must be positive", name)
	}
	if factory == nil {
		return nil, fmt.Errorf("pool %s: factory required", name)
	}
	if queueSize <= 0 {
		queueSize = capacity
	}
	p := new(objectPool)
	p.name = name
	p.capacity = capacity
	p.queueSize = queueSize
	p.free = make([]PooledObject, capacity)
	p.leased = make(map[PooledObject]lease, capacity)
	p.drained = make(chan struct{})
	for i := range p.free {
		obj, ok := factory().(PooledObject)
		if !ok || reflect.ValueOf(obj).Kind() != reflect.Pointer || reflect.ValueOf(obj).IsNil() {
			return nil, fmt.Errorf("pool %s: factory must return a non-nil pooled pointer", name)
		}
		if _, exists := p.leased[obj]; exists {
			return nil, fmt.Errorf("pool %s: factory reused an object", name)
		}
		if i == 0 {
			p.objectType = fmt.Sprintf("%T", obj)
		}
		obj.Reset()
		obj.SetReturned(true)
		p.free[i] = obj
		p.leased[obj] = freeLease
	}
	return p, nil
}

func (p *objectPool) acquire(ctx context.Context, count int, wait bool) ([]PooledObject, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, ErrPoolManagerClosed
	}
	if err := ctx.Err(); err != nil {
		p.mu.Unlock()
		return nil, fmt.Errorf("borrow %s: %w", p.name, err)
	}
	if p.queue.Len() == 0 && p.availableLocked() >= count {
		objects := p.checkoutLocked(count)
		p.mu.Unlock()
		return objects, nil
	}
	if !wait {
		p.mu.Unlock()
		return nil, nil
	}
	if count > p.capacity {
		p.mu.Unlock()
		return nil, fmt.Errorf("pool %s: batch %d exceeds capacity %d", p.name, count, p.capacity)
	}

	if p.queue.Len() == p.queueSize {
		p.finishLocked(p.queue.Front().Value.(*waiter), fmt.Errorf("pool %s: request dropped: queue full", p.name))
	}
	req := new(waiter)
	req.count = count
	req.ready = make(chan struct{})
	req.entry = p.queue.PushBack(req)
	p.grantLocked()
	p.mu.Unlock()

	select {
	case <-req.ready:
	case <-ctx.Done():
		p.mu.Lock()
		// If delivery already won, the caller owns the objects. Returning
		// a cancellation error in that case would strand the entire batch.
		if req.entry != nil {
			p.finishLocked(req, fmt.Errorf("borrow %s: %w", p.name, ctx.Err()))
			p.grantLocked()
		}
		p.mu.Unlock()
	}
	return req.objects, req.err
}

// A subscription owns this lease until consumption, eviction or close.
// Give the ordinary slot back immediately but materialize a replacement
// only if a borrower actually needs it. Under mu:
// len(free) + vacant + ordinary outstanding == capacity.
func (p *objectPool) buffer(obj PooledObject, replace func() PooledObject) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrPoolManagerClosed
	}
	if p.leased[obj] != pooledLease {
		return fmt.Errorf("pool %s: expected an active ordinary lease", p.name)
	}
	p.leased[obj] = queuedLease
	p.replace = replace
	p.vacant++
	p.grantLocked()
	return nil
}

func (p *objectPool) availableLocked() int { return len(p.free) + p.vacant }

func (p *objectPool) checkoutLocked(count int) []PooledObject {
	used := min(count, len(p.free))
	start := len(p.free) - used
	objects := make([]PooledObject, count)
	copy(objects, p.free[start:])
	clear(p.free[start:])
	p.free = p.free[:start]
	for i := used; i < count; i++ {
		objects[i] = p.replace()
		p.vacant--
	}
	for _, obj := range objects {
		obj.SetReturned(false)
		p.leased[obj] = pooledLease
	}
	return objects
}

func (p *objectPool) finishLocked(req *waiter, err error) {
	p.queue.Remove(req.entry)
	req.entry = nil
	req.err = err
	close(req.ready)
}

// Never lend a partial batch: concurrent fan-outs must not hold one another's
// remaining capacity while waiting for the rest of their clones.
func (p *objectPool) grantLocked() {
	for p.queue.Len() != 0 {
		req := p.queue.Front().Value.(*waiter)
		if p.availableLocked() < req.count {
			return
		}
		req.objects = p.checkoutLocked(req.count)
		p.finishLocked(req, nil)
	}
}

func (p *objectPool) put(obj PooledObject) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	ownership := p.leased[obj]
	if ownership == freeLease {
		return fmt.Errorf("pool %s: unowned or already returned object %T", p.name, obj)
	}
	obj.Reset()
	obj.SetReturned(true)
	if ownership == transientLease || ownership == queuedLease && p.vacant == 0 {
		delete(p.leased, obj)
	} else {
		if ownership == queuedLease {
			p.vacant--
		}
		p.leased[obj] = freeLease
		p.free = append(p.free, obj)
	}
	if p.closed {
		if len(p.free) == len(p.leased) {
			close(p.drained)
		}
	} else {
		p.grantLocked()
	}
	return nil
}

func (p *objectPool) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for p.queue.Len() != 0 {
		p.finishLocked(p.queue.Front().Value.(*waiter), ErrPoolManagerClosed)
	}
	if len(p.free) == len(p.leased) {
		close(p.drained)
	}
}

func (p *objectPool) getAvailable() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return int64(p.availableLocked())
}

func (p *objectPool) outstanding() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.leased) - len(p.free)
}
