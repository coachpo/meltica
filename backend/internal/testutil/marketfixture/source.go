// Package marketfixture builds temporary strategy distributions from test
// programs. It does not read a shipping registry or a network repository.
package marketfixture

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coachpo/meltica/internal/domain/marketplace"
	json "github.com/goccy/go-json"
)

// Script describes exactly one synthetic revision and its source aliases.
type Script struct {
	Name, Tag, Code string
	Aliases         []string
	Contract        int
}

// Selection computes the content address from the exact fixture bytes.
func (s Script) Selection() marketplace.Selection {
	return marketplace.Selection{Name: s.Name, Hash: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(s.Code)))}
}

// Path is the slash-separated path used in the test commit.
func (s Script) Path() string {
	return s.Name + "/" + strings.TrimPrefix(s.Selection().Hash, "sha256:") + "/" + s.Name + ".js"
}

// Write creates or replaces the manifests and writes the listed scripts.
func Write(t testing.TB, dir, display string, items ...Script) {
	t.Helper()
	write := func(name string, body []byte) {
		t.Helper()
		dest := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	marshal := func(data any) []byte {
		t.Helper()
		b, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	type entry struct {
		Tags   map[string]string `json:"tags"`
		Hashes map[string]any    `json:"hashes"`
	}
	registry := map[string]entry{}
	for _, s := range items {
		e, ok := registry[s.Name]
		if !ok {
			e = entry{Tags: map[string]string{}, Hashes: map[string]any{}}
		}
		hash := s.Selection().Hash
		for _, tag := range s.Aliases {
			e.Tags[tag] = hash
		}
		e.Hashes[hash] = map[string]any{"tag": s.Tag, "path": s.Path(), "contract": s.Contract}
		write(s.Path(), []byte(s.Code))
		registry[s.Name] = e
	}
	write("registry.json", marshal(registry))
	write("marketplace.json", marshal(map[string]string{"name": display}))
}

// Repo is always a newly initialized repository under a test's own directory.
type Repo struct{ Dir, URL string }

// NewRepo initializes an isolated Git repository with no remotes.
func NewRepo(t testing.TB) Repo {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var u url.URL
	u.Scheme, u.Path = "file", dir
	repo := Repo{Dir: dir, URL: u.String()}
	repo.Git(t, "init", "-q", "--initial-branch=main")
	return repo
}

// Git runs a local fixture operation with deterministic test author metadata.
func (r Repo) Git(t testing.TB, args ...string) string {
	t.Helper()
	switch args[0] {
	case "init", "add", "commit", "rev-parse", "branch", "tag":
	default:
		t.Fatalf("unsupported fixture operation: %q", args[0])
	}
	cmd := exec.CommandContext(t.Context(), "git", "--literal-pathspecs")
	cmd.Args = append(cmd.Args, args...)
	cmd.Dir = r.Dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ALLOW_PROTOCOL=file", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Fixture", "GIT_COMMITTER_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_EMAIL=fixture@example.invalid"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture git %s: %v: %s", args[0], err, out)
	}
	return strings.TrimSpace(string(out))
}

// Commit captures only the generated worktree.
func (r Repo) Commit(t testing.TB) string {
	t.Helper()
	r.Git(t, "add", "--all", "--", ".")
	r.Git(t, "commit", "-qm", "test: publish fixture")
	return r.Git(t, "rev-parse", "HEAD")
}
