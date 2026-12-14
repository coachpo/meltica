// Package strategiestest installs independent event probes in a per-test
// gateway directory. No source repository, Git checkout or network is needed.
package strategiestest

import (
	"testing"

	"github.com/coachpo/meltica/internal/app/lambda/js"
)

// WriteStubStrategies registers three local modules through the real loader.
// Names are stable inputs to persistence and routing contract tests.
func WriteStubStrategies(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	loader, err := js.NewLoader(dir)
	if err != nil {
		t.Fatal(err)
	}
	var upload js.Upload
	for _, script := range []string{
		`module.exports={
   metadata:{name:"noop",displayName:"Idle probe",tag:"v1.0.0",events:["Trade"]},
   create(){let observed=0;return {onTrade(){observed+=1;return observed}}}
  };`,
		`module.exports={
   metadata:{name:"logging",displayName:"Route monitor",tag:"v1.0.0",
    events:["Trade","Ticker","ExecReport","KlineSummary","InstrumentUpdate","BalanceUpdate","BookSnapshot","RiskControl","Extension"],
    config:[{name:"logger_prefix",type:"string",default:""}]},
   create({config,helpers}){
    let received=0
    const handlers={}
    for(const kind of ["Trade","Ticker","BookSnapshot","KlineSummary","InstrumentUpdate","BalanceUpdate",
     "OrderFilled","OrderRejected","OrderPartialFill","OrderCancelled","OrderAcknowledged","OrderExpired","RiskControl","ExtensionEvent"]){
      handlers["on"+kind]=(_,event)=>helpers.log(config.logger_prefix||"event",++received,kind,event.provider,event.symbol)
    }
    return handlers
   }
  };`,
		`module.exports={
   metadata:{name:"delay",displayName:"Clock monitor",tag:"v1.0.0",events:["Ticker","Trade"],
    config:[{name:"delay_ms",type:"number",default:0}]},
   create({config,helpers}){
    function tick(){if(config.delay_ms>0)helpers.sleep(config.delay_ms)}
    return {onTicker:tick,onTrade:tick}
   }
  };`,
	} {
		if _, err := loader.Store(t.Context(), []byte(script), upload); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
