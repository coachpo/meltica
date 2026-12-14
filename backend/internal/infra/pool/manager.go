package pool

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/telemetry"
)

var (
	// ErrPoolNotRegistered indicates the requested pool has not been registered.
	ErrPoolNotRegistered = errors.New("pool manager: pool not registered")
	// ErrPoolManagerClosed indicates the manager is shutting down and cannot service requests.
	ErrPoolManagerClosed = errors.New("pool manager: shutdown in progress")
)

// PoolManager coordinates named bounded pools, providing lifecycle management,
// active-object tracking, and graceful shutdown semantics for pooled resources.
//
// Telemetry Metrics (all include attributes: pool.name, object.type):
// - pool.objects.borrowed: Counter of total objects borrowed
// - pool.objects.active: Gauge of currently borrowed objects across all pools
// - pool.borrow.duration: Histogram of time to acquire objects
// - pool.capacity: Observable gauge of each pool's total capacity
// - pool.available: Observable gauge of available objects per pool
//
// Active leases include queued trades and transient execution reports.
// Capacity and availability refer only to ordinary slots.
//
//nolint:revive // PoolManager matches specification terminology.
type PoolManager struct {
	mu           sync.RWMutex
	pools        map[string]*registeredPool
	shutdownCh   chan struct{}
	shutdownOnce sync.Once

	objectsBorrowedCounter metric.Int64Counter
	activeObjectsGauge     metric.Int64UpDownCounter
	borrowDuration         metric.Float64Histogram
	poolCapacityGauge      metric.Int64ObservableGauge
	poolAvailableGauge     metric.Int64ObservableGauge
}

type registeredPool struct {
	*objectPool
	attrs metric.MeasurementOption
}

// NewPoolManager constructs an initialized pool manager ready for pool registration.
func NewPoolManager() *PoolManager {
	pm := new(PoolManager)
	pm.pools = make(map[string]*registeredPool)
	pm.shutdownCh = make(chan struct{})

	meter := otel.Meter("pool")
	pm.objectsBorrowedCounter, _ = meter.Int64Counter("pool.objects.borrowed",
		metric.WithDescription("Number of objects borrowed from pools"),
		metric.WithUnit("{object}"))
	pm.activeObjectsGauge, _ = meter.Int64UpDownCounter("pool.objects.active",
		metric.WithDescription("Number of currently active borrowed objects"),
		metric.WithUnit("{object}"))
	pm.borrowDuration, _ = meter.Float64Histogram("pool.borrow.duration",
		metric.WithDescription("Time taken to borrow an object from pool"),
		metric.WithUnit("ms"))

	pm.poolCapacityGauge, _ = meter.Int64ObservableGauge("pool.capacity",
		metric.WithDescription("Total capacity of each pool"),
		metric.WithUnit("{object}"),
		metric.WithInt64Callback(func(_ context.Context, observer metric.Int64Observer) error {
			pm.mu.RLock()
			defer pm.mu.RUnlock()
			for _, pool := range pm.pools {
				if pool != nil {
					observer.Observe(int64(pool.capacity), pool.attrs)
				}
			}
			return nil
		}))

	pm.poolAvailableGauge, _ = meter.Int64ObservableGauge("pool.available",
		metric.WithDescription("Number of available ordinary slots in each pool"),
		metric.WithUnit("{object}"),
		metric.WithInt64Callback(func(_ context.Context, observer metric.Int64Observer) error {
			pm.mu.RLock()
			defer pm.mu.RUnlock()
			for _, pool := range pm.pools {
				if pool != nil {
					observer.Observe(pool.getAvailable(), pool.attrs)
				}
			}
			return nil
		}))

	return pm
}

// RegisterPool registers a bounded pool with the provided name, capacity, and constructor.
func (pm *PoolManager) RegisterPool(name string, capacity int, queueSize int, newFunc func() any) error {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	select {
	case <-pm.shutdownCh:
		return ErrPoolManagerClosed
	default:
	}

	if _, exists := pm.pools[name]; exists {
		return fmt.Errorf("pool manager: pool %s already registered", name)
	}

	pool, err := newObjectPool(name, capacity, queueSize, newFunc)
	if err != nil {
		return err
	}
	pm.pools[name] = &registeredPool{
		objectPool: pool,
		attrs: metric.WithAttributes(
			attribute.String("environment", telemetry.Environment()),
			attribute.String("pool_name", name),
			attribute.String("object_type", pool.objectType)),
	}
	return nil
}

func (pm *PoolManager) borrow(ctx context.Context, name string, count int, wait bool) ([]PooledObject, error) {
	if count <= 0 {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-pm.shutdownCh:
		return nil, ErrPoolManagerClosed
	default:
	}
	pool, err := pm.lookup(name)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	objects, err := pool.acquire(ctx, count, wait)
	if err != nil || len(objects) == 0 {
		return nil, err
	}
	attrs := pool.attrs
	pm.objectsBorrowedCounter.Add(ctx, int64(count), attrs)
	pm.activeObjectsGauge.Add(ctx, int64(count), attrs)
	pm.borrowDuration.Record(ctx, float64(time.Since(start))/float64(time.Millisecond), attrs)
	return objects, nil
}

// Get waits for a lease until cancellation or shutdown.
func (pm *PoolManager) Get(ctx context.Context, poolName string) (PooledObject, error) {
	objects, err := pm.borrow(ctx, poolName, 1, true)
	if err != nil {
		return nil, err
	}
	return objects[0], nil
}

// GetMany waits for the entire batch without holding partial leases.
func (pm *PoolManager) GetMany(ctx context.Context, poolName string, count int) ([]PooledObject, error) {
	return pm.borrow(ctx, poolName, count, true)
}

// TryGet never queues behind outstanding borrowers.
func (pm *PoolManager) TryGet(poolName string) (PooledObject, bool, error) {
	objects, err := pm.borrow(context.Background(), poolName, 1, false)
	if len(objects) == 0 {
		return nil, false, err
	}
	return objects[0], true, nil
}

// TryGetMany acquires either the entire batch or nothing without queuing.
func (pm *PoolManager) TryGetMany(poolName string, count int) ([]PooledObject, bool, error) {
	objects, err := pm.borrow(context.Background(), poolName, count, false)
	return objects, count <= 0 || len(objects) == count, err
}

// Put panics if the caller does not own the returned object.
func (pm *PoolManager) Put(poolName string, obj PooledObject) {
	if _, err := pm.TryPut(poolName, obj); err != nil {
		panic(err)
	}
}

// PutMany returns multiple objects to the named pool.
func (pm *PoolManager) PutMany(poolName string, objects []PooledObject) {
	for _, obj := range objects {
		if obj == nil {
			continue
		}
		pm.Put(poolName, obj)
	}
}

// TryPut rejects unknown pools, foreign objects and duplicate returns.
func (pm *PoolManager) TryPut(poolName string, obj PooledObject) (bool, error) {
	pool, err := pm.lookup(poolName)
	if err != nil {
		return false, err
	}
	if err := pool.put(obj); err != nil {
		return false, err
	}
	pm.activeObjectsGauge.Add(context.Background(), -1, pool.attrs)
	return true, nil
}

// TryPutMany returns all valid leases even when one return is rejected.
func (pm *PoolManager) TryPutMany(poolName string, objects []PooledObject) (bool, error) {
	var failures []error
	for _, obj := range objects {
		if obj == nil {
			continue
		}
		if _, err := pm.TryPut(poolName, obj); err != nil {
			failures = append(failures, err)
		}
	}
	return len(failures) == 0, errors.Join(failures...)
}

// Shutdown stops new leases and waits for existing ones. A timeout does not
// revoke borrowed objects: their owners can still return them safely.
func (pm *PoolManager) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}

	pm.shutdownOnce.Do(func() {
		pm.mu.Lock()
		defer pm.mu.Unlock()
		close(pm.shutdownCh)
		for _, pool := range pm.pools {
			pool.close()
		}
	})

	// Registration is closed and the map is now immutable.
	for _, pool := range pm.pools {
		select {
		case <-pool.drained:
			continue
		default:
		}
		select {
		case <-pool.drained:
		case <-ctx.Done():
			remaining := pool.outstanding()
			return fmt.Errorf("shutdown pool %s: %d unreturned: %w", pool.name, remaining, ctx.Err())
		}
	}
	return nil
}

func (pm *PoolManager) lookup(name string) (*registeredPool, error) {
	pm.mu.RLock()
	pool, ok := pm.pools[name]
	pm.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrPoolNotRegistered, name)
	}
	return pool, nil
}

// BorrowEventInst acquires an Event from the pool.
func (pm *PoolManager) BorrowEventInst(ctx context.Context) (*schema.Event, error) {
	if pm == nil {
		return nil, fmt.Errorf("event pool unavailable")
	}
	obj, err := pm.Get(ctx, "Event")
	if err != nil {
		return nil, err
	}
	evt, ok := obj.(*schema.Event)
	if !ok {
		pm.Put("Event", obj)
		return nil, fmt.Errorf("event pool: unexpected type %T", obj)
	}
	return evt, nil
}

// BufferTrade moves an already acquired public trade to a bounded
// subscription. It still needs exactly one return; do not use this for
// producer queues, account reports or partially allocated fan-outs.
func (pm *PoolManager) BufferTrade(evt *schema.Event) error {
	if evt == nil || evt.Type != schema.EventTypeTrade {
		return fmt.Errorf("only public trades can use subscription capacity")
	}
	p, err := pm.lookup("Event")
	if err != nil {
		return err
	}
	return p.buffer(evt, func() PooledObject { return new(schema.Event) })
}

// BorrowExecutionEvent never waits behind market callbacks. A synchronous
// order response must reach the dispatcher even if every ordinary lease is
// queued for those same callbacks. Overflow is bounded by the adapter queue
// and in-flight publishers, is tracked until returned, and never grows free.
func (pm *PoolManager) BorrowExecutionEvent(ctx context.Context) (*schema.Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("execution report: %w", err)
	}
	evt, ok, err := pm.TryBorrowEventInst()
	if err != nil || ok {
		return evt, err
	}
	p, err := pm.lookup("Event")
	if err != nil {
		return nil, err
	}
	evt = new(schema.Event)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, ErrPoolManagerClosed
	}
	p.leased[evt] = transientLease
	p.mu.Unlock()
	pm.objectsBorrowedCounter.Add(ctx, 1, p.attrs)
	pm.activeObjectsGauge.Add(ctx, 1, p.attrs)
	return evt, nil
}

// BorrowEventInsts acquires multiple Events from the pool.
func (pm *PoolManager) BorrowEventInsts(ctx context.Context, count int) ([]*schema.Event, error) {
	if pm == nil {
		return nil, fmt.Errorf("event pool unavailable")
	}
	if count <= 0 {
		return nil, nil
	}

	objects, err := pm.GetMany(ctx, "Event", count)
	if err != nil {
		return nil, err
	}

	events := make([]*schema.Event, len(objects))
	for i, obj := range objects {
		evt, ok := obj.(*schema.Event)
		if !ok {
			pm.PutMany("Event", objects)
			return nil, fmt.Errorf("event pool: unexpected type %T", obj)
		}
		events[i] = evt
	}
	return events, nil
}

// TryBorrowEventInst attempts to acquire an Event without blocking.
func (pm *PoolManager) TryBorrowEventInst() (*schema.Event, bool, error) {
	if pm == nil {
		return nil, false, fmt.Errorf("event pool unavailable")
	}
	obj, ok, err := pm.TryGet("Event")
	if err != nil || !ok {
		return nil, ok, err
	}
	evt, typeOK := obj.(*schema.Event)
	if !typeOK {
		pm.Put("Event", obj)
		return nil, false, fmt.Errorf("event pool: unexpected type %T", obj)
	}
	return evt, true, nil
}

// TryBorrowEventInsts attempts to acquire multiple Events without blocking.
func (pm *PoolManager) TryBorrowEventInsts(count int) ([]*schema.Event, bool, error) {
	if pm == nil {
		return nil, false, fmt.Errorf("event pool unavailable")
	}
	if count <= 0 {
		return nil, true, nil
	}

	objects, ok, err := pm.TryGetMany("Event", count)
	if err != nil || !ok {
		return nil, ok, err
	}

	events := make([]*schema.Event, len(objects))
	for i, obj := range objects {
		evt, typeOK := obj.(*schema.Event)
		if !typeOK {
			pm.PutMany("Event", objects)
			return nil, false, fmt.Errorf("event pool: unexpected type %T", obj)
		}
		events[i] = evt
	}
	return events, true, nil
}

// ReturnEventInst returns the event to the pool.
func (pm *PoolManager) ReturnEventInst(evt *schema.Event) {
	if pm == nil || evt == nil {
		return
	}
	pm.Put("Event", evt)
}

// TryReturnEventInst attempts to return the event without blocking.
func (pm *PoolManager) TryReturnEventInst(evt *schema.Event) bool {
	if pm == nil || evt == nil {
		log.Printf("pool manager: try return event skipped (manager=%v, event=nil? %t)", pm, evt == nil)
		return false
	}
	ok, err := pm.TryPut("Event", evt)
	if err != nil {
		log.Printf("pool manager: try return event error: %v", err)
	}
	return err == nil && ok
}

// ReturnEventInsts returns a slice of events to the pool.
func (pm *PoolManager) ReturnEventInsts(events []*schema.Event) {
	if pm == nil || len(events) == 0 {
		return
	}
	objects := make([]PooledObject, 0, len(events))
	for _, evt := range events {
		if evt == nil {
			continue
		}
		objects = append(objects, evt)
	}
	pm.PutMany("Event", objects)
}

// TryReturnEventInsts attempts to return multiple events without blocking.
func (pm *PoolManager) TryReturnEventInsts(events []*schema.Event) bool {
	if pm == nil {
		log.Printf("pool manager: try return events skipped (manager nil)")
		return false
	}
	if len(events) == 0 {
		return true
	}

	objects := make([]PooledObject, 0, len(events))
	for _, evt := range events {
		if evt == nil {
			log.Printf("pool manager: try return events encountered nil event")
			continue
		}
		objects = append(objects, evt)
	}
	ok, err := pm.TryPutMany("Event", objects)
	if err != nil {
		log.Printf("pool manager: try return events error: %v", err)
		return false
	}
	if !ok {
		log.Printf("pool manager: try return events rejected by pool")
	}
	return ok
}
