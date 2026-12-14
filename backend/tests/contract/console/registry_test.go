package console_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/domain/marketplace"
	"github.com/coachpo/meltica/internal/infra/gitmarket"
	"github.com/coachpo/meltica/internal/testutil/marketfixture"
	json "github.com/goccy/go-json"
	"github.com/google/uuid"
)

// These programs test the operator flows, not a publisher's algorithms.
// Only the sandbox sampler emits orders; it alternates every N observations.
func localProbes(t *testing.T) string {
	t.Helper()
	loader, err := js.NewLoader(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{
		`module.exports={
   metadata:{name:"samples",displayName:"Sample intervals",tag:"batch-A",events:["Trade"],
    config:[{name:"lookback_period",type:"integer",default:2},{name:"order_size",type:"string",default:"0.1"},
      {name:"cooldown",type:"duration",default:"0s"}]},
   create({runtime,config,helpers}){
    let visits=0,nextAt=0,opening=true
    const wait=helpers.durationMs(config.cooldown||"0s")
    return {onTrade(_,event){
     if(!runtime.isSimulation()||++visits%Number(config.lookback_period||2)||Date.now()<nextAt)return
     runtime.submitMarketOrder(event.provider,opening?"buy":"sell",String(config.order_size||"0.1"),event.symbol)
     opening=!opening
     nextAt=Date.now()+wait
    }}
   }
  }`,
		`module.exports={
   metadata:{name:"observer",displayName:"Arrival monitor",tag: "fixture-1",events:["Trade","Ticker"],
    config:[{name:"logger_prefix",type:"string",default:"sample"}]},
   create({config,helpers}){
    let seen=0
    return {onTrade(_,event){helpers.log(config.logger_prefix,event.symbol,++seen)},onTicker(){seen++}}
   }
  }`,
		`module.exports={
   metadata:{name:"meter",displayName:"Quote meter",tag:"quotes",events:["Ticker"]},
   create({helpers,runtime}){return {onTicker(){helpers.log("bid",runtime.getBidPrice())}}}
  }`,
		`module.exports={
   metadata:{name:"counter",displayName:"Trade counter",tag:"count-1",events:["Trade"]},
   create({helpers}){let step=0;return {onTrade(){helpers.log("counter",++step)}}}
  }`,
	} {
		if _, err := loader.Store(t.Context(), []byte(src), js.Upload{}); err != nil {
			t.Fatal(err)
		}
	}
	return loader.Root()
}

// Even a browser request made directly to the fixture cannot cause a network
// fetch or access another checkout. Git still reads a real local commit.
type localOnly struct{ url string }

func (f localOnly) Fetch(ctx context.Context, o marketplace.Origin) (marketplace.Snapshot, error) {
	if f.url != o.RepositoryURL {
		return marketplace.Snapshot{}, errors.New("only this test repository is available")
	}
	return (gitmarket.Fetcher{}).Fetch(ctx, o)
}

func newDistribution(t *testing.T) marketfixture.Repo {
	t.Helper()
	repo := marketfixture.NewRepo(t)
	a := marketfixture.Script{Name: "pulse-index", Tag: "first", Aliases: []string{"first"}, Contract: 2, Code: "\ufeff" + `module.exports={
  metadata:{name:"pulse-index",displayName:"Pulse recorder",tag:"native",events:["Trade"],config:[]},
  create({helpers}){let sequence=0;return {onTrade(_,event){helpers.log(event.symbol,sequence++)}}}
 }` + "\r\n"}
	b := a
	b.Contract = 1
	b.Tag, b.Aliases = "second", []string{"latest", "second", "stable"}
	b.Code = strings.Replace(a.Code, "sequence++", "sequence+=2", 1)
	other := marketfixture.Script{Name: "observer", Tag: "shared", Aliases: []string{"latest", "shared"}, Contract: 1, Code: `module.exports={
  metadata:{name:"observer",displayName:"Another observer",tag:"preview",events:["Trade"]},
  create({helpers}){return {onTrade(_,event){helpers.log("alternative",event.symbol)}}}
 }`}
	future := marketfixture.Script{Name: "future-probe", Tag: "next", Aliases: []string{"latest"}, Contract: 3, Code: `module.exports={
  metadata:{name:"future-probe",displayName:"Next contract",tag:"next",events:["Trade"]},
  create(){throw Error("unsupported contract must not execute")}
 }`}
	marketfixture.Write(t, repo.Dir, "Workshop pack", a, b, other, future)
	repo.Commit(t)
	return repo
}

func TestConsoleSourceLifecycle(t *testing.T) {
	repo := newDistribution(t)
	token := uuid.NewString()
	api := newConsole(t, t.Context(), token, repo.URL, consoleScenario{})
	request := consoleRequest(t, api, token)
	control := func() string {
		var reply struct{ Revision string }
		request("GET", "/control/revision", nil, "", 200, &reply)
		return reply.Revision
	}
	var source marketplace.Source
	request("POST", "/strategies/sources", map[string]string{"repositoryUrl": repo.URL}, control(), 201, &source)
	prefix := "/strategies/sources/" + source.ID
	request("POST", prefix+"/sync", map[string]int{"syncRevision": 0}, control(), 200, &source)
	if source.Commit != repo.Git(t, "rev-parse", "HEAD") {
		t.Fatal("not the fixture commit")
	}
	var view struct {
		Revisions        []js.Offer
		RegistryRevision string
	}
	request("GET", prefix+"/snapshot", nil, "", 200, &view)
	var selected []marketplace.Selection
	for _, row := range view.Revisions {
		if row.Name == "pulse-index" && row.Compatible && row.Conflict == nil && !row.Registered {
			selected = append(selected, row.Selection)
		}
	}
	if len(selected) != 2 {
		t.Fatal(view)
	}
	review := control()
	data := map[string]any{"commit": source.Commit, "syncRevision": source.SyncRevision, "registryRevision": view.RegistryRevision, "revisions": selected}
	var plan js.RegistrationReview
	request("POST", prefix+"/review", data, review, 200, &plan)
	data["key"] = plan.Key
	request("POST", prefix+"/register", data, review, 200, nil)
	request("GET", "/strategies/modules/pulse-index", nil, "", 404, nil)
	request("POST", "/strategies/refresh", map[string]string{"registryRevision": plan.NextRegistryRevision}, control(), 200, nil)
	var created struct {
		Running  bool
		OriginID string
		Strategy struct {
			Hash, Tag string
			Config    map[string]any
		}
	}
	request("POST", "/strategy/instances", map[string]any{"id": "new-probe", "strategy": map[string]any{"identifier": "pulse-index", "config": map[string]any{}}, "scope": map[string]any{"fixture-books": map[string]any{"symbols": []string{"BTC-USDT"}}}}, control(), 201, &created)
	if created.Running || created.OriginID == "" || created.Strategy.Tag != "second" || created.Strategy.Hash == "" || created.Strategy.Config["dry_run"] != true {
		t.Fatal(created)
	}
	beforeRemoval := control()
	request("DELETE", prefix+"?syncRevision=1", json.RawMessage("null"), beforeRemoval, 400, nil)
	request("GET", prefix+"/snapshot", nil, "", 200, nil)
	request("DELETE", prefix+"?syncRevision=1", nil, beforeRemoval, 204, nil)
	var pinned struct {
		OriginID string
		Strategy struct{ Hash string }
	}
	request("GET", "/strategy/instances/new-probe", nil, "", 200, &pinned)
	if pinned.OriginID != created.OriginID || pinned.Strategy.Hash != created.Strategy.Hash {
		t.Fatal(pinned)
	}
}
