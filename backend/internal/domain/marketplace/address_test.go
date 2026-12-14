package marketplace

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestSourceAddress(t *testing.T) {
	for address, protocol := range map[string]string{
		"https://git.example/market.git": "https", "ssh://git@git.example:9922/market": "ssh", "ssh://git.example/path": "ssh", "git@git.example:team/market.git": "ssh", "git@[::1]:repo": "ssh", "file:///tmp/one%20market": "file",
	} {
		if got, err := Transport(address); err != nil || got != protocol {
			t.Errorf("%s: %q, %v", address, got, err)
		}
	}
	for _, invalid := range []string{"", "git://host/file", "http://host/q", "https://user@host/q", "https://a:b@host/q", "ssh://git:pass@host/q", "ssh://u%3Ap@host/q", "host:my-source", "a:b@host:r", "-o@host:path", "a@host:path?ref=a", "https://host/path#tag", "file://host/a", "file:/a", "file:relative", "file:///tmp/%00a", "file:///tmp/a#", "https://host/?", "git@host:\na", "git@host:", "ssh://-v/path", "ssh://a@@host/a", "ssh://user@host:0/repo", "https://git.example.invalid:99999/demo", "ssh://host:/repo", "ssh://[x]/path", "file:///tmp/%0a"} {
		if _, err := Transport(invalid); err == nil || err != ErrAddress {
			t.Errorf("accepted invalid repository address")
		}
	}
}
func TestRef(t *testing.T) {
	for _, ref := range []string{"", "HEAD", "main", "rc/1", "refs/heads/feat/x", "refs/tags/中文", strings.Repeat("a", 40), strings.Repeat("b", 64)} {
		if !ValidRef(ref) {
			t.Errorf("invalid %s", ref)
		}
	}
	for _, ref := range []string{"refs/notes/a", "-t", "a:b", "refs/heads/", "foo^", "refs/tags/*", "x..y", "a/.lock", "a b", "a.lock/x", "fix@{y}", "bad.", "abc//xyz", "/path"} {
		if ValidRef(ref) {
			t.Errorf("accepted %q", ref)
		}
	}
	a := Origin{ID: uuid.NewString(), Kind: "git", Name: "Desk", RepositoryURL: "file:///tmp/repo", Commit: strings.Repeat("a", 40), Ref: "refs/heads/main"}
	b := a
	b.ID = uuid.NewString()
	b.Name = "renamed"
	b.Commit = strings.Repeat("b", 64)
	if !a.ValidGit() || !b.ValidGit() || !a.SamePublisher(b) || a.SamePublisher(Local()) {
		t.Fatal(a, b)
	}
	b.Ref = "refs/tags/main"
	if a.SamePublisher(b) {
		t.Fatal("tag claimed branch")
	}
	b.Ref = "other"
	if b.ValidGit() {
		t.Fatal("unresolved short ref")
	}
}
