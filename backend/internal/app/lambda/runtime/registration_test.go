package runtime

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/domain/marketplace"
	"github.com/coachpo/meltica/internal/infra/bus/eventbus"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/testutil/marketfixture"
	"github.com/google/uuid"
)

func stageLatest(ctx context.Context, m *Manager, code []byte, target string) (js.ModuleResolution, error) {
	request := js.Upload{Target: target, MoveLatest: true, Preview: true}
	preview, err := m.UpsertStrategy(ctx, code, request)
	if err != nil {
		return js.ModuleResolution{}, err
	}
	request.Preview, request.Review = false, preview.Review.Key
	return m.UpsertStrategy(ctx, code, request)
}

func TestRegistrationApprovesOnlyActualFloatingDefinitions(t *testing.T) {
	ctx := t.Context()
	manager := newTestManager(t)
	manager.providers = testProviderCatalog{}
	manager.bus = eventbus.NewMemoryBus(eventbus.MemoryConfig{})
	t.Cleanup(manager.bus.Close)
	initial, err := manager.UpsertStrategy(ctx, []byte(managerTagModule), js.Upload{})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.RefreshJavaScriptStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	owners := make(map[string]string)
	for name, selector := range map[string]string{
		"open": "tagdemo", "idle": "tagdemo:latest", "fixed": "tagdemo@" + initial.Hash, "version": "tagdemo:v1.0.0",
	} {
		spec := baseLambdaSpec()
		spec.ID = name
		spec.Strategy = config.LambdaStrategySpec{Identifier: "tagdemo", Selector: selector}
		row, err := manager.Create(spec)
		if err != nil {
			t.Fatal(err)
		}
		owners[name] = row.OriginID
	}
	code := marketfixture.Script{Name: "tagdemo", Code: strings.ReplaceAll(managerTagModule, "v1.0.0", "v2.0.0")}
	src := marketplace.Source{Origin: marketplace.Origin{Kind: "git", Name: "Market A", ID: uuid.NewString(), RepositoryURL: "file:///market", Ref: "HEAD", Commit: strings.Repeat("3", 40)}, SyncRevision: 1}
	snap := marketplace.Snapshot{Source: src, Revisions: []marketplace.Revision{{Selection: code.Selection(), Tag: "release", Contract: 1, Aliases: []string{"latest", "release"}, Body: []byte(code.Code)}}}
	reg, _, err := manager.RegistryExport()
	if err != nil {
		t.Fatal(err)
	}
	input := js.Registration{Commit: src.Commit, SyncRevision: 1, RegistryRevision: reg.Revision(), Revisions: []marketplace.Selection{code.Selection()}}
	plan, err := manager.ReviewRegistration(snap, input)
	if err != nil || len(plan.Affected) != 0 || len(plan.Kept) != 1 {
		t.Fatal(plan, err)
	}
	input.MoveLatest = []string{"tagdemo"}
	if _, err := manager.RegisterRevisions(ctx, snap, input, plan.Key, ctx.Err); !errors.Is(err, js.ErrStaleReview) {
		t.Fatal("changed latest decision", err)
	}
	before, err := manager.ReviewRegistration(snap, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(ctx, "open"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Stop("open") })
	if _, err := manager.RegisterRevisions(ctx, snap, input, before.Key, ctx.Err); !errors.Is(err, js.ErrStaleReview) {
		t.Fatal("accepted changed instance set", err)
	}
	approved, err := manager.ReviewRegistration(snap, input)
	if err != nil || len(approved.Affected) != 2 {
		t.Fatal(approved, err)
	}
	for _, a := range approved.Affected {
		if a.ID != "open" && a.ID != "idle" || a.Running != (a.ID == "open") || a.OriginID != owners[a.ID] || a.Hash != initial.Hash || a.NextHash != code.Selection().Hash || !a.DryRun {
			t.Fatal(a)
		}
	}
	if _, err := manager.RegisterRevisions(ctx, snap, input, approved.Key, ctx.Err); err != nil {
		t.Fatal(err)
	}
	for _, row := range manager.Instances() {
		if row.StrategyHash != initial.Hash || row.OriginID != owners[row.ID] || row.Running != (row.ID == "open") {
			t.Fatal("staging changed a definition", row)
		}
	}
	if err := manager.RefreshJavaScriptStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	for _, row := range manager.Instances() {
		moved := row.ID == "open" || row.ID == "idle"
		if (row.StrategyHash == code.Selection().Hash) != moved || (row.OriginID != owners[row.ID]) != moved || row.Running != (row.ID == "open") {
			t.Fatal("wrong definition refreshed", row)
		}
	}
}
