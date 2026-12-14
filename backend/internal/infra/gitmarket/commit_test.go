package gitmarket

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coachpo/meltica/internal/domain/marketplace"
	"github.com/coachpo/meltica/internal/testutil/marketfixture"
	"github.com/google/uuid"
)

func sample() marketfixture.Script {
	return marketfixture.Script{Name: "工具 小组", Tag: "v1", Aliases: []string{"v1", "latest"}, Contract: 1, Code: "\ufeff// verify CRLF and BOM\r\nthrow new Error('not initialized by sync');\r\n"}
}

func TestFetchExactTree(t *testing.T) {
	repo := marketfixture.NewRepo(t)
	item := sample()
	marketfixture.Write(t, repo.Dir, "First", item)
	first := repo.Commit(t)
	repo.Git(t, "tag", "-a", "stable", "-m", "release")
	repo.Git(t, "branch", "stable")
	item2 := item
	item2.Code += "// second\r\n"
	item2.Contract = 2
	marketfixture.Write(t, repo.Dir, "Second", item2)
	second := repo.Commit(t)
	marketfixture.Write(t, repo.Dir, "Uncommitted", item)
	// These settings would disable the transport or break discovery if inherited.
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(repo.Dir, "missing.conf"))
	t.Setenv("GIT_DIR", t.TempDir())
	t.Setenv("GIT_ALLOW_PROTOCOL", "https")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.file:///not-a-source.insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", repo.URL)

	fetcher := Fetcher{}
	origin := marketplace.Origin{Kind: "git", ID: uuid.NewString(), RepositoryURL: repo.URL}
	for _, tc := range []struct {
		in, ref, commit, title string
		script                 marketfixture.Script
	}{
		{"", "HEAD", second, "Second", item2}, {"main", "refs/heads/main", second, "Second", item2},
		{"refs/heads/stable", "refs/heads/stable", first, "First", item},
		{"refs/tags/stable", "refs/tags/stable", first, "First", item},
		{strings.ToUpper(first), first, first, "First", item},
	} {
		origin.Ref = tc.in
		result, err := fetcher.Fetch(t.Context(), origin)
		if err != nil {
			t.Fatalf("%q: %v", tc.in, err)
		}
		if got := result.Source; got.Commit != tc.commit || got.Name != tc.title || got.Ref != tc.ref || !got.ValidGit() {
			t.Fatal(got)
		}
		if len(result.Revisions) != 1 {
			t.Fatal("expected one revision")
		}
		row := result.Revisions[0]
		if row.Selection != tc.script.Selection() || int(row.Contract) != tc.script.Contract || string(row.Body) != tc.script.Code || strings.Join(row.Aliases, ",") != "latest,v1" {
			t.Fatalf("unexpected revision %v", row)
		}
	}
	for ref, detail := range map[string]string{"stable": "ambiguous", "missing": "not found", "refs/notes/a": "invalid Git", strings.Repeat("a", 40): "Git"} {
		origin.Ref = ref
		if _, err := fetcher.Fetch(t.Context(), origin); err == nil || !strings.Contains(err.Error(), detail) {
			t.Fatalf("%q: %v", ref, err)
		}
	}
	origin.Ref = ""
	origin.RepositoryURL = "file:///absent/private-output-must-not-leak"
	if _, err := fetcher.Fetch(t.Context(), origin); err == nil || strings.Contains(err.Error(), "private-output") {
		t.Fatalf("unredacted error: %v", err)
	}
	origin.RepositoryURL = "file:relative"
	if _, err := fetcher.Fetch(t.Context(), origin); !errors.Is(err, marketplace.ErrAddress) {
		t.Fatal(err)
	}
}

func TestFetchRejectsInvalidTree(t *testing.T) {
	repo := marketfixture.NewRepo(t)
	item := sample()
	marketfixture.Write(t, repo.Dir, "Test", item)
	origin := marketplace.Origin{Kind: "git", ID: uuid.NewString(), RepositoryURL: repo.URL}
	file := filepath.Join(repo.Dir, item.Path())
	reject := func(detail string) {
		t.Helper()
		repo.Commit(t)
		got, err := (Fetcher{}).Fetch(t.Context(), origin)
		var problems marketplace.Problems
		if !errors.As(err, &problems) || !strings.Contains(err.Error(), detail) || got.Source.Commit != "" || len(got.Revisions) != 0 {
			t.Fatalf("expected %q, got %v", detail, err)
		}
	}
	for _, tc := range []struct{ data, reason string }{
		{"different", "SHA-256"}, {strings.Repeat("x", marketplace.MaxFileBytes+1), "1 MiB"},
	} {
		if err := os.WriteFile(file, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		reject(tc.reason)
	}
	item.Code = "const = 4"
	marketfixture.Write(t, repo.Dir, "Bad syntax", item)
	reject("invalid JavaScript")
	item.Contract = 0
	marketfixture.Write(t, repo.Dir, "No contract", item)
	reject("contract")
	item = sample()
	marketfixture.Write(t, repo.Dir, "No symlinks", item)
	if err := os.Rename(file, file+".other"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(file)+".other", file); err != nil {
		t.Fatal(err)
	}
	reject("regular file")
	if err := os.Rename(filepath.Join(repo.Dir, item.Name), filepath.Join(repo.Dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("alias", filepath.Join(repo.Dir, item.Name)); err != nil {
		t.Fatal(err)
	}
	reject("regular file")
}

func TestDedicatedConfigurationAndCancellation(t *testing.T) {
	repo := marketfixture.NewRepo(t)
	marketfixture.Write(t, repo.Dir, "Scoped", sample())
	repo.Commit(t)
	origin := marketplace.Origin{Kind: "git", ID: uuid.NewString(), RepositoryURL: "file:///meltica-test-mapping"}
	config := filepath.Join(t.TempDir(), "source.config")
	fetcher := Fetcher{ConfigFile: config}
	if _, err := fetcher.Fetch(t.Context(), origin); err == nil || strings.Contains(err.Error(), config) {
		t.Fatal("missing dedicated configuration")
	}
	if err := os.WriteFile(config, []byte("[url \""+repo.URL+"\"]\n\tinsteadOf = "+origin.RepositoryURL+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := fetcher.Fetch(t.Context(), origin); err != nil || got.Source.Name != "Scoped" {
		t.Fatal(got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := fetcher.Fetch(ctx, origin); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, message := range []string{"authentication failed", "certificate error", "host key verification failed", "not our ref", "other"} {
		if err := transportError(message + " example text from host"); strings.Contains(err.Error(), "example text") {
			t.Fatal(message)
		}
	}
}
