package httpserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/coachpo/meltica/internal/app/catalog"
	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/domain/marketplace"
	"github.com/coachpo/meltica/internal/infra/config"
	"github.com/coachpo/meltica/internal/infra/gitmarket"
	"github.com/coachpo/meltica/internal/infra/persistence/postgres"
	"github.com/coachpo/meltica/internal/testutil/marketfixture"
	"github.com/coachpo/meltica/internal/testutil/testpostgres"
	json "github.com/goccy/go-json"
)

const sourceTestToken = "source-control-test"

type sourceHarness struct {
	t       *testing.T
	handler http.Handler
}

func (h sourceHarness) current() string {
	h.t.Helper()
	var reply struct{ Revision string }
	h.send("GET", "/control/revision", nil, "", 200, &reply)
	if reply.Revision == "" {
		h.t.Fatal("no control revision")
	}
	return reply.Revision
}
func (h sourceHarness) send(method, path string, body any, revision string, status int, result any) string {
	h.t.Helper()
	var text string
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		text = string(data)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(text))
	if revision != "" {
		req.Header.Set(revisionHeader, revision)
	}
	req.Header.Set("Authorization", "Bearer "+sourceTestToken)
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, req)
	if w.Code != status {
		h.t.Fatalf("%s %s: expected %d; got %d: %s", method, path, status, w.Code, w.Body)
	}
	if result != nil {
		if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
			h.t.Fatal(err)
		}
	}
	return w.Body.String()
}

func (h sourceHarness) subscribe(repo marketfixture.Repo) string {
	h.t.Helper()
	var src marketplace.Source
	h.send("POST", sourcePath, map[string]string{"repositoryUrl": repo.URL, "ref": "main"}, h.current(), 201, &src)
	if src.Commit != "" || src.SyncRevision != 0 || src.Name != "" || src.SyncedAt != 0 || !validRecordID(src.ID) {
		h.t.Fatal("add implicitly synced", src)
	}
	return sourcePath + "/" + src.ID
}

func (h sourceHarness) sync(item string, revision int64) marketplace.Source {
	h.t.Helper()
	var src marketplace.Source
	h.send("POST", item+"/sync", map[string]int64{"syncRevision": revision}, h.current(), 200, &src)
	if src.SyncRevision != revision+1 || src.SyncedAt == 0 || src.SyncError != "" || !src.ValidGit() {
		h.t.Fatal("invalid source receipt", src)
	}
	return src
}

type sourceView struct {
	Source           marketplace.Source
	Contracts        []int32
	RegistryRevision string
	Revisions        []js.Offer
}

func (h sourceHarness) view(item string) sourceView {
	h.t.Helper()
	var result sourceView
	h.send("GET", item+"/snapshot", nil, "", 200, &result)
	if !slices.Equal(result.Contracts, []int32{1, 2}) || result.RegistryRevision == "" || result.Revisions == nil {
		h.t.Fatal("incomplete view", result)
	}
	return result
}

func (h sourceHarness) review(item string, view sourceView, script marketfixture.Script, status int) (js.RegistrationReview, map[string]any) {
	h.t.Helper()
	request := map[string]any{"syncRevision": view.Source.SyncRevision, "commit": view.Source.Commit, "registryRevision": view.RegistryRevision, "revisions": []marketplace.Selection{script.Selection()}}
	var plan js.RegistrationReview
	before := h.current()
	body := h.send("POST", item+"/review", request, before, status, &plan)
	if status == 200 {
		if plan.ControlRevision != before || h.current() != before || plan.Key == "" || plan.Source != view.Source || len(plan.Revisions) != 1 || plan.Revisions[0].Selection != script.Selection() {
			h.t.Fatalf("wrong plan: %s", body)
		}
		request["key"] = plan.Key
	}
	return plan, request
}

func sourceScript(name string, n int) marketfixture.Script {
	return marketfixture.Script{Name: name, Tag: fmt.Sprintf("edition-%d", n), Aliases: []string{"latest", fmt.Sprintf("version-%d", n)}, Contract: 1,
		Code: fmt.Sprintf("\ufeffmodule.exports={metadata:{name:%q,tag:'embedded',displayName:'Archive probe',events:['Trade'],config:[]},create(){let count=%d;return {onTrade(){count+=2}}}};\r\n", name, n)}
}

func (h sourceHarness) checkByteRanges(path, original string) {
	h.t.Helper()
	download := func(value string, status int) *httptest.ResponseRecorder {
		h.t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+sourceTestToken)
		req.Header.Set("Range", "bytes="+value)
		w := httptest.NewRecorder()
		h.handler.ServeHTTP(w, req)
		if w.Code != status || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			h.t.Fatalf("range %s: %d %v", value, w.Code, w.Header())
		}
		if status == http.StatusPartialContent && (w.Header().Get("Accept-Ranges") != "bytes" ||
			w.Header().Get("Cache-Control") != "private, no-store" ||
			!strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment")) {
			h.t.Fatalf("missing source headers: %v", w.Header())
		}
		return w
	}

	// A byte range can split the UTF-8 signature. Do not repair or decode it.
	single := download("0-1", http.StatusPartialContent)
	if single.Body.String() != original[:2] || single.Header().Get("Content-Range") != fmt.Sprintf("bytes 0-1/%d", len(original)) ||
		single.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		h.t.Fatal("incorrect source prefix", single.Header())
	}
	multiple := download("0-2,-2", http.StatusPartialContent)
	kind, params, err := mime.ParseMediaType(multiple.Header().Get("Content-Type"))
	if err != nil || kind != "multipart/byteranges" || params["boundary"] == "" {
		h.t.Fatal("missing range boundary", multiple.Header(), err)
	}
	reader := multipart.NewReader(multiple.Body, params["boundary"])
	for _, interval := range [][2]int{{0, 3}, {len(original) - 2, len(original)}} {
		part, err := reader.NextPart()
		if err != nil {
			h.t.Fatal(err)
		}
		start, end := interval[0], interval[1]
		want := fmt.Sprintf("bytes %d-%d/%d", start, end-1, len(original))
		b, err := io.ReadAll(part)
		if err != nil || part.Header.Get("Content-Range") != want || string(b) != original[start:end] {
			h.t.Fatal("wrong bytes for", want, err)
		}
	}
	if _, err := reader.NextPart(); !errors.Is(err, io.EOF) {
		h.t.Fatal("unexpected continuation", err)
	}
	missing := download(fmt.Sprintf("%d-", len(original)), http.StatusRequestedRangeNotSatisfiable)
	if missing.Header().Get("Content-Range") != fmt.Sprintf("bytes */%d", len(original)) ||
		missing.Header().Get("Content-Type") != "text/plain; charset=utf-8" || missing.Body.Len() == 0 {
		h.t.Fatal("expected a plain-text range error", missing.Header())
	}
}

func TestStrategySourceOperatorWorkflow(t *testing.T) {
	_, providers, manager := newContextBackupRestoreServer(t)
	db := testpostgres.New(t)
	store := postgres.NewContextStore(db, func(ctx context.Context) error { return ctx.Err() })
	services := Services{Instances: manager, Providers: providers, Sources: catalog.New(store, gitmarket.Fetcher{})}
	cfg := config.AppConfig{APIServer: config.APIServerConfig{AuthToken: sourceTestToken}}
	h := sourceHarness{t, NewHandler(cfg, services)}
	if got := serveJSONRequest(NewHandler(config.AppConfig{}, services), "GET", sourcePath, "", ""); got.Code != 403 {
		t.Fatal(got.Code)
	}
	for _, method := range []string{"GET", "POST"} {
		assertAuthRequired(t, serveJSONRequest(h.handler, method, sourcePath, "{}", ""))
	}
	h.send("POST", sourcePath, map[string]string{"repositoryUrl": "file:///test"}, "", 428, nil)
	h.send("POST", sourcePath, map[string]string{"repositoryUrl": "file:///test"}, "stale", 412, nil)
	h.send("POST", sourcePath, map[string]string{"repositoryUrl": "https://user@host/repo"}, h.current(), 422, nil)
	h.send("POST", sourcePath, map[string]string{"repositoryUrl": "file:///test", "ref": "a:b"}, h.current(), 422, nil)
	h.send("POST", sourcePath, map[string]string{"repositoryUrl": "file:///test", "token": "unexpected"}, h.current(), 400, nil)
	repo := marketfixture.NewRepo(t)
	script := sourceScript("scope-counter", 1)
	future := sourceScript("future-contract", 2)
	future.Contract = 3
	marketfixture.Write(t, repo.Dir, "First publisher", script, future)
	initial := repo.Commit(t)
	item := h.subscribe(repo)
	if snapshot := h.view(item); snapshot.Source.Commit != "" || len(snapshot.Revisions) != 0 {
		t.Fatal(snapshot)
	}
	assertAuthRequired(t, serveJSONRequest(h.handler, "GET", item+"/snapshot", "", ""))
	h.send("POST", item+"/sync", map[string]any{}, h.current(), 428, nil)
	synced := h.sync(item, 0)
	if synced.Commit != initial || synced.Name != "First publisher" || synced.Ref != "refs/heads/main" {
		t.Fatal(synced)
	}
	h.send("POST", item+"/sync", map[string]int{"syncRevision": 0}, h.current(), 409, nil)
	before := h.view(item)
	if len(before.Revisions) != 2 || before.Revisions[0].Compatible || !before.Revisions[1].Compatible || before.Revisions[1].Registered || len(before.Revisions[1].Aliases) != 2 {
		t.Fatal(before)
	}
	h.review(item, before, future, 422)
	getCode := item + "/script?" + url.Values{"name": {script.Name}, "hash": {script.Selection().Hash}, "commit": {initial}}.Encode()
	assertAuthRequired(t, serveJSONRequest(h.handler, "GET", getCode, "", ""))
	if text := h.send("GET", getCode, nil, "", 200, nil); text != script.Code {
		t.Fatal("source preview changed bytes")
	}
	h.checkByteRanges(getCode, script.Code)
	observe, request := h.review(item, before, script, 200)
	if len(observe.Claims) != 1 || observe.Claims[0] != script.Name || observe.Revisions[0].Tag != "edition-1" {
		t.Fatal(observe)
	}
	if reg := h.send("GET", strategyRegistryPath, nil, "", 200, nil); strings.Contains(reg, script.Name) {
		t.Fatal("preview published code")
	}
	h.send("GET", strategyModulePrefix+script.Name, nil, "", 404, nil)
	// A new remote commit alone does not change the stored snapshot.
	changed := sourceScript("scope-counter", 2)
	marketfixture.Write(t, repo.Dir, "New display name", changed)
	second := repo.Commit(t)
	if h.view(item).Source != synced {
		t.Fatal("implicit resync")
	}
	updated := h.sync(item, 1)
	if updated.Commit != second {
		t.Fatal(updated)
	}
	h.send("GET", getCode, nil, "", 409, nil)
	h.send("POST", item+"/register", request, observe.ControlRevision, 409, nil)
	if reg := h.send("GET", strategyRegistryPath, nil, "", 200, nil); strings.Contains(reg, script.Name) {
		t.Fatal("stale registration succeeded")
	}
	view := h.view(item)
	oldPlan, oldInput := h.review(item, view, changed, 200)
	// A separate control change invalidates both the old header and any
	// attempt to silently upgrade its key to a new header.
	third := marketfixture.NewRepo(t)
	thirdItem := h.subscribe(third)
	h.send("POST", item+"/register", oldInput, oldPlan.ControlRevision, 412, nil)
	h.send("POST", item+"/register", oldInput, h.current(), 409, nil)
	plan, input := h.review(item, view, changed, 200)
	h.send("POST", item+"/register", input, plan.ControlRevision, 200, nil)
	if !h.view(item).Revisions[0].Registered {
		t.Fatal("installed file not reported")
	}
	if len(manager.Instances()) != 0 {
		t.Fatal("registration created instance")
	}
	h.send("GET", strategyModulePrefix+script.Name, nil, "", 404, nil)
	h.send("POST", strategyRefreshPath, map[string]any{"registryRevision": plan.NextRegistryRevision}, h.current(), 200, nil)
	path := strategyModulePrefix + script.Name
	var module js.ModuleSummary
	h.send("GET", path, nil, "", 200, &module)
	if module.Origin != updated.Origin || module.Contract != 1 || module.Tag != changed.Tag || module.Hash != changed.Selection().Hash || module.Revisions[0].Origin != updated.Origin {
		t.Fatal(module)
	}
	for _, target := range []string{strategyRegistryPath, strategyModulesPath, path} {
		res := serveJSONRequest(h.handler, "GET", target, "", "")
		if res.Code != 200 || strings.Contains(res.Body.String(), repo.URL) || !strings.Contains(res.Body.String(), second) {
			t.Fatalf("public receipt %s", target)
		}
	}
	assertAuthRequired(t, serveJSONRequest(h.handler, "GET", path+"/source", "", ""))
	if code := h.send("GET", path+"/source", nil, "", 200, nil); code != changed.Code {
		t.Fatal("installed source changed bytes")
	}

	h.checkByteRanges(path+"@"+module.Hash+"/source", changed.Code)
	file := filepath.Join(manager.StrategyDirectory(), module.Path)
	if err := os.Rename(file, file+".held"); err != nil {
		t.Fatal(err)
	}
	assertAuthRequired(t, serveJSONRequest(h.handler, "GET", path+"/source", "", ""))
	if body := h.send("GET", path+"/source", nil, "", 500, nil); strings.Contains(body, file) {
		t.Fatal("exposed local path")
	}
	if err := os.Rename(file+".held", file); err != nil {
		t.Fatal(err)
	}

	// Failure retains the successful commit while invalidating a prior review.
	preFail, oldInput := h.review(item, h.view(item), changed, 200)
	if err := os.WriteFile(filepath.Join(repo.Dir, marketplace.Index), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	repo.Commit(t)
	var fail struct{ Source marketplace.Source }
	h.send("POST", item+"/sync", map[string]int{"syncRevision": 2}, h.current(), 422, &fail)
	if fail.Source.Commit != second || fail.Source.SyncRevision != 3 || fail.Source.SyncedAt != updated.SyncedAt || fail.Source.SyncError == "" {
		t.Fatal(fail)
	}
	h.send("POST", item+"/register", oldInput, preFail.ControlRevision, 409, nil)
	if current := h.view(item); current.Source != fail.Source || !current.Revisions[0].Registered {
		t.Fatal(current)
	}
	h.send("DELETE", item+"?syncRevision=2", nil, h.current(), 409, nil)
	h.send("DELETE", item+"?syncRevision=3", map[string]bool{"confirm": false}, h.current(), 400, nil)
	if h.view(item).Source != fail.Source {
		t.Fatal("an unexpected command body removed the source")
	}
	h.send("DELETE", item+"?syncRevision=3", nil, h.current(), 204, nil)
	h.send("GET", item+"/snapshot", nil, "", 404, nil)
	if code := h.send("GET", path+"/source", nil, "", 200, nil); code != changed.Code {
		t.Fatal("source removal affected installed revision")
	}

	// A local edit of a Git name is a local revision, not permission to
	// publish a copy of the script to anonymous readers.
	copyBody, err := json.Marshal(map[string]string{"source": changed.Code})
	if err != nil {
		t.Fatal(err)
	}
	anonymous := serveJSONRequest(NewHandler(config.AppConfig{}, services), "POST", strategyModulesPath+"?preview=true", string(copyBody), "")
	if anonymous.Code != 200 || strings.Contains(anonymous.Body.String(), repo.URL) {
		t.Fatal("unprotected address in upload receipt", anonymous.Code)
	}
	edit := map[string]any{"source": changed.Code + "// edit\n"}
	var preview struct {
		Review js.UploadReview
		Module struct{ Hash string }
	}
	h.send("PUT", path+"?preview=true", edit, "", 200, &preview)
	h.send("PUT", path+"?review="+preview.Review.Key, edit, "", 200, nil)
	h.send("POST", strategyRefreshPath, map[string]string{"registryRevision": manifestRevision(t, h.handler)}, h.current(), 200, nil)
	edited := path + "@" + preview.Module.Hash
	h.send("GET", edited, nil, "", 200, &module)
	if module.Origin.Kind != "local" || !module.SourceRestricted {
		t.Fatal("local edit made Git bytes public")
	}
	assertAuthRequired(t, serveJSONRequest(h.handler, "GET", edited+"/source", "", ""))
	if code := h.send("GET", edited+"/source", nil, "", 200, nil); code != edit["source"] {
		t.Fatal("local copy could not be inspected")
	}

	// Distinct names may be installed from the second repository. The name
	// that already belongs to the removed source is still visibly reserved.
	own := sourceScript("flow-counter", 4)
	marketfixture.Write(t, third.Dir, "Another publisher", own, script)
	third.Commit(t)
	h.sync(thirdItem, 0)
	view = h.view(thirdItem)
	if len(view.Revisions) != 2 || view.Revisions[1].Conflict == nil || view.Revisions[1].Conflict.RepositoryURL != repo.URL {
		t.Fatal(view)
	}
	_, collision := h.review(thirdItem, view, script, 409)
	collision["key"] = "not-authorized"
	msg := h.send("POST", thirdItem+"/register", collision, h.current(), 409, nil)
	if !strings.Contains(msg, repo.URL) || !strings.Contains(msg, "New display name") {
		t.Fatal("missing original owner", msg)
	}
	plan, input = h.review(thirdItem, view, own, 200)
	h.send("POST", thirdItem+"/register", input, plan.ControlRevision, 200, nil)
	h.send("POST", strategyRefreshPath, map[string]any{"registryRevision": plan.NextRegistryRevision}, h.current(), 200, nil)
	h.send("GET", strategyModulePrefix+own.Name, nil, "", 200, &module)
	if module.Origin.RepositoryURL != third.URL || module.Hash != own.Selection().Hash {
		t.Fatal(module)
	}
}

type heldFetch struct{ entered, finish chan struct{} }

func (f heldFetch) Fetch(ctx context.Context, _ marketplace.Origin) (marketplace.Snapshot, error) {
	close(f.entered)
	select {
	case <-f.finish:
	case <-ctx.Done():
	}
	return marketplace.Snapshot{}, errors.New("private output")
}

func TestStrategySourceNetworkDoesNotHoldControlLock(t *testing.T) {
	_, providers, manager := newContextBackupRestoreServer(t)
	store := postgres.NewContextStore(testpostgres.New(t), func(ctx context.Context) error { return ctx.Err() })
	remote := heldFetch{entered: make(chan struct{}), finish: make(chan struct{})}
	services := Services{Instances: manager, Providers: providers, Sources: catalog.New(store, remote)}
	h := sourceHarness{t, NewHandler(config.AppConfig{APIServer: config.APIServerConfig{AuthToken: sourceTestToken}}, services)}
	item := h.subscribe(marketfixture.NewRepo(t))
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- serveJSONRequest(h.handler, "POST", item+"/sync", `{"syncRevision":0}`, sourceTestToken)
	}()
	select {
	case <-remote.entered:
	case response := <-done:
		t.Fatalf("no fetch: %d", response.Code)
	}
	if body := h.send("POST", item+"/sync", map[string]int{"syncRevision": 0}, h.current(), 409, nil); !strings.Contains(body, "already in progress") {
		t.Fatal(body)
	}
	h.send("DELETE", item+"?syncRevision=0", nil, h.current(), 204, nil)
	close(remote.finish)
	if response := <-done; response.Code != 412 || strings.Contains(response.Body.String(), "private output") {
		t.Fatal(response.Code, response.Body)
	}
	h.send("GET", item+"/snapshot", nil, "", 404, nil)
}
