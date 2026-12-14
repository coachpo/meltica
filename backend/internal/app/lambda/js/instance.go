package js

import (
	"context"
	"fmt"
	"sync"

	"github.com/dop251/goja"
)

// Instance serializes all access to a single Goja VM. Cancellation must not
// need the execution lock, since a callback may be occupying it indefinitely.
type Instance struct {
	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	rt     *goja.Runtime
	export *goja.Object
}

// NewInstance evaluates a module in an isolated runtime tied to ctx.
func NewInstance(ctx context.Context, module *Module) (*Instance, error) {
	return newInstance(ctx, module, nil)
}

func newInstance(ctx context.Context, module *Module, configure func(*goja.Runtime)) (*Instance, error) {
	if module == nil {
		return nil, fmt.Errorf("strategy instance: module required")
	}
	i := new(Instance)
	i.ctx, i.cancel = context.WithCancel(ctx)
	i.rt = goja.New()
	if configure != nil {
		configure(i.rt)
	}
	context.AfterFunc(i.ctx, func() { i.rt.Interrupt(i.ctx.Err()) })
	_, err := i.Execute(func(rt *goja.Runtime, _ *goja.Object) (goja.Value, error) {
		exports, err := runModule(rt, module.Program)
		if err != nil {
			return nil, err
		}
		i.export = exports
		return exports, nil
	})
	if err != nil {
		i.Close()
		return nil, fmt.Errorf("strategy instance: execute %s: %w", module.Path, err)
	}
	return i, nil
}

// Execute runs fn with exclusive access to the VM. Property access can itself
// run JavaScript, so catch exceptions from getters as well as function calls.
func (i *Instance) Execute(fn func(*goja.Runtime, *goja.Object) (goja.Value, error)) (goja.Value, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if err := i.ctx.Err(); err != nil {
		return nil, fmt.Errorf("strategy instance closed: %w", err)
	}
	var value goja.Value
	var err error
	if ex := i.rt.Try(func() { value, err = fn(i.rt, i.export) }); ex != nil {
		return nil, fmt.Errorf("strategy exception: %w", ex)
	}
	return value, err
}

// Call invokes a named module export.
func (i *Instance) Call(name string, args ...any) (goja.Value, error) {
	return i.Execute(func(rt *goja.Runtime, exports *goja.Object) (goja.Value, error) {
		return invokeFunction(rt, exports, goja.Undefined(), name, args)
	})
}

// invokeFunction runs only while Execute holds the VM lock.
func invokeFunction(rt *goja.Runtime, exports *goja.Object, receiver goja.Value, name string, args []any) (goja.Value, error) {
	value := exports.Get(name)
	if value == nil || goja.IsUndefined(value) || goja.IsNull(value) {
		return nil, ErrFunctionMissing
	}
	callable, ok := goja.AssertFunction(value)
	if !ok {
		return nil, fmt.Errorf("strategy instance: %q not callable", name)
	}
	params := make([]goja.Value, len(args))
	for j, arg := range args {
		params[j] = rt.ToValue(arg)
	}
	return callable(receiver, params...)
}

// Close interrupts the current call and waits for it to leave the VM.
func (i *Instance) Close() {
	i.cancel()
	i.mu.Lock()
	i.export = nil
	i.mu.Unlock()
}
