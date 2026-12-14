package js

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dop251/goja"

	"github.com/coachpo/meltica/internal/domain/schema"
)

func TestCloseInterruptsInFlightJavaScript(t *testing.T) {
	l := newRegistryLoader(t)
	mod := storeModule(t, l, sampleModule)
	instance, err := NewInstance(t.Context(), mod.Module)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := instance.Execute(func(rt *goja.Runtime, _ *goja.Object) (goja.Value, error) {
			if err := rt.Set("started", func() { close(started) }); err != nil {
				return nil, err
			}
			return rt.RunString("started(); for (;;) {}")
		})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("script did not start")
	}
	instance.Close()
	if err := <-done; err == nil {
		t.Fatal("interrupt did not reach script caller")
	}
	if _, err := instance.Call("create"); err == nil {
		t.Fatal("closed instance accepted work")
	}
}

func TestScriptFailuresRemainInsideStrategyBoundary(t *testing.T) {
	l := newRegistryLoader(t)
	for _, bad := range []string{"module.exports=null", "module.exports={get metadata(){ throw new Error('bad getter') }}", "throw new Error('boom')"} {
		if _, err := l.Store(t.Context(), []byte(bad), Upload{}); err == nil {
			t.Fatalf("invalid exports accepted: %s", bad)
		} else if _, ok := AsDiagnosticError(err); !ok {
			t.Fatalf("missing diagnostic: %v", err)
		}
	}
	source := strings.Replace(sampleModule, "create: function() {", "create: function() { return null;", 1)
	res := storeModule(t, l, source)
	if _, err := NewStrategy(t.Context(), res.Module, nil, nil); err == nil {
		t.Fatal("null handler accepted")
	}

	source = strings.Replace(sampleModule, "create: function() {", "create: function() { return {get onTrade(){throw new Error('getter failed')}};", 1)
	res = storeModule(t, l, source)
	var buf bytes.Buffer
	s, err := NewStrategy(t.Context(), res.Module, nil, log.New(&buf, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.OnTrade(t.Context(), &schema.Event{}, schema.TradePayload{}, 1)
	if !strings.Contains(buf.String(), "getter failed") {
		t.Fatalf("unexpected error: %s", buf.String())
	}
}

func TestCancellableModuleEvaluation(t *testing.T) {
	l := newRegistryLoader(t)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := l.Store(ctx, []byte("while (true) {}"), Upload{}); err == nil {
		t.Fatal("cancelled module accepted")
	}
	if len(l.List()) != 0 {
		t.Fatal("published aborted revision")
	}
}

func TestSerializedCallbacksDoNotRetainPooledEnvelope(t *testing.T) {
	l := newRegistryLoader(t)
	source := strings.Replace(sampleModule, "create: function() {", `create: function(env) {
		let first;
		return {
		  onTrade: function(_, ev) { if (!first) first = ev; },
		  onTicker: function() { env.helpers.log(first.eventId); }
		};
	`, 1)
	res := storeModule(t, l, source)
	var buf bytes.Buffer
	s, err := NewStrategy(t.Context(), res.Module, nil, log.New(&buf, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	evt := &schema.Event{EventID: "first"}
	s.OnTrade(t.Context(), evt, schema.TradePayload{}, 1)
	evt.Reset()
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() { s.OnTicker(t.Context(), &schema.Event{EventID: fmt.Sprint(i)}, schema.TickerPayload{}) })
	}
	wg.Wait()
	if strings.Count(buf.String(), "first") != 10 {
		t.Fatalf("retained event changed: %q", buf.String())
	}
}
