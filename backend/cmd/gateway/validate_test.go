package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coachpo/meltica/internal/domain/marketplace"
	"github.com/coachpo/meltica/internal/testutil/marketfixture"
	json "github.com/goccy/go-json"
)

func TestValidateMarketplace(t *testing.T) {
	t.Setenv(configPathEnvVar, "missing-config.yaml")
	dir := t.TempDir()
	script := marketfixture.Script{Name: "gamma", Tag: "v1", Aliases: []string{"latest", "audit"}, Contract: 1, Code: "\ufeffthrow new Error('validation must not run this');\r\n"}
	marketfixture.Write(t, dir, "Workshop", script)
	index := filepath.Join(dir, marketplace.Index)
	check := func(expected int, args ...string) {
		t.Helper()
		var out, diagnostics bytes.Buffer
		if code := validateSource(args, &out, &diagnostics); code != expected {
			t.Fatalf("code %d: %s %s", code, &out, &diagnostics)
		}
		if expected == 2 {
			if out.Len() != 0 || diagnostics.Len() == 0 {
				t.Fatal("unreadable paths need diagnostics only")
			}
			return
		}
		if len(args) == 1 {
			if out.Len() == 0 {
				t.Fatal("missing validation output")
			}
			return
		}
		var reply struct {
			Valid    bool                  `json:"valid"`
			Problems []marketplace.Problem `json:"problems"`
		}
		if err := json.Unmarshal(out.Bytes(), &reply); err != nil || reply.Problems == nil || reply.Valid != (expected == 0) || (len(reply.Problems) == 0) != reply.Valid {
			t.Fatalf("invalid result %v: %s", err, &out)
		}
	}
	check(0, dir)
	check(0, index, "--json")
	check(0, "--json", dir)
	check(2, dir+"/missing", "--json")
	check(2)
	check(2, "--json", "--json")
	check(2, index, "--bad")
	for _, bad := range []string{`{"Name":"x"}`, `{"name":"a","na\u006de":"b"}`, `{"name":"x","url":"not permitted"}`, `{"name":" "}`, `{"name":"x"} {}`, strings.Repeat("x", marketplace.MaxFileBytes+1)} {
		if err := os.WriteFile(index, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		check(1, "--json", dir)
	}
	marketfixture.Write(t, dir, "Example", script)
	if err := os.WriteFile(filepath.Join(dir, script.Path()), []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	check(1, dir)
	check(1, index, "--json")
	if err := os.Rename(filepath.Join(dir, "gamma"), filepath.Join(dir, "renamed")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("renamed", filepath.Join(dir, "gamma")); err != nil {
		t.Fatal(err)
	}
	check(1, "--json", index)
}
