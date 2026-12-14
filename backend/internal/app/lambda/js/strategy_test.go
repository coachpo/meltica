package js

import (
	"context"
	"io"
	"log"
	"testing"

	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/simulation"
)

const configAwareModule = `
module.exports = {
  metadata: {
    name: "config_probe",
    version: "1.0.0",
    displayName: "Config Probe",
    description: "Validates env.config presence.",
    config: [
      {
        name: "logger_prefix",
        type: "string",
        required: false
      }
    ],
    events: ["Trade"]
  },
  create: function(env) {
    if (!env || !env.config) {
      throw new Error("config missing");
    }
    if (env.config.logger_prefix !== "[test]") {
      throw new Error("unexpected config value " + env.config.logger_prefix);
    }
    return {};
  }
};
`

func TestNewStrategyReceivesConfig(t *testing.T) {
	dir := t.TempDir()
	modulePath := writeVersionedModule(t, dir, "config_probe", "v1.0.0", []byte(configAwareModule))
	writeRegistry(t, dir, "config_probe", "v1.0.0", modulePath)

	loader, err := NewLoader(dir)
	if err != nil {
		t.Fatalf("NewLoader: %v", err)
	}
	if err := loader.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	module, err := loader.Get("config_probe")
	if err != nil {
		t.Fatalf("Get config_probe: %v", err)
	}

	logger := log.New(io.Discard, "", 0)
	cfg := map[string]any{"logger_prefix": "[test]"}
	strat, err := NewStrategy(t.Context(), module, cfg, logger)
	if err != nil {
		t.Fatalf("NewStrategy: %v", err)
	}
	t.Cleanup(func() { strat.Close() })
}

func TestScriptAPIIsFrozenPerRevision(t *testing.T) {
	for _, version := range []int32{1, 2} {
		want := "undefined"
		if version == 2 {
			want = "function"
		}
		script := `module.exports={
    metadata:{name:"api-selector",tag:"edition",displayName:"API selector",events:["Trade"]},
    create({runtime}){
      if(typeof runtime.quotePrices!=="` + want + `") throw Error("wrong runtime contract");
      return {};
    }
  }`
		module, err := compileModule(t.Context(), "edition.js", []byte(script))
		if err != nil {
			t.Fatal(err)
		}
		module.Contract = version
		strategy, err := NewStrategy(t.Context(), module, nil, nil)
		if err != nil {
			t.Fatal("instance", version, err)
		}
		strategy.Close()
		sandbox, err := NewSandbox(t.Context(), module, nil, market.Instrument{}, new(simulation.Engine), 1, 1, nil)
		if err != nil {
			t.Fatal("sandbox", version, err)
		}
		sandbox.Close()
	}
}
