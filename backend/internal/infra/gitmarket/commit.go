package gitmarket

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/domain/marketplace"
)

// Fetcher has no credentials, trading dependencies or persistent checkout.
// ConfigFile is an optional absolute path to the dedicated Git configuration.
type Fetcher struct{ ConfigFile string }

// Fetch resolves a selector, fetches one shallow commit and validates its
// declared files. It does not publish the result or execute the scripts.
func (f Fetcher) Fetch(ctx context.Context, origin marketplace.Origin) (marketplace.Snapshot, error) {
	var empty marketplace.Snapshot
	protocol, err := marketplace.Transport(origin.RepositoryURL)
	if err != nil {
		return empty, fmt.Errorf("strategy source: %w", err)
	}
	if !marketplace.ValidRef(origin.Ref) {
		return empty, marketplace.ErrRef
	}
	if f.ConfigFile != "" {
		info, err := os.Stat(f.ConfigFile)
		if err != nil || !filepath.IsAbs(f.ConfigFile) || !info.Mode().IsRegular() {
			return empty, marketplace.Diagnostic{Message: "gateway Git configuration is unavailable"}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	dir, err := os.MkdirTemp("", "meltica-source-")
	if err != nil {
		return empty, marketplace.Diagnostic{Message: "cannot create temporary Git repository"}
	}
	defer func() { _ = os.RemoveAll(dir) }()
	repo := repository{dir: dir, env: environment(dir, protocol, f.ConfigFile)}
	url := origin.RepositoryURL
	if _, rest, ok := strings.Cut(url, "://"); ok {
		url = protocol + "://" + rest
	}
	ref, format, err := repo.resolve(ctx, url, origin.Ref)
	if err != nil {
		return empty, err
	}
	if _, err := repo.run(ctx, "init", "--bare", "--quiet", "--template=", "--object-format="+format); err != nil {
		return empty, err
	}
	if _, err := repo.run(ctx, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-auto-maintenance", "--depth=1", "--", url, ref); err != nil {
		return empty, err
	}
	head, err := repo.run(ctx, "rev-parse", "--verify", "FETCH_HEAD^{commit}")
	if err != nil {
		return empty, err
	}
	commit := strings.TrimSpace(string(head))
	if marketplace.ObjectFormat(commit) != format || marketplace.ObjectFormat(ref) != "" && ref != commit {
		return empty, marketplace.Diagnostic{Message: "unexpected Git commit"}
	}
	content, err := js.ReadDistribution(ctx, func(name string) ([]byte, error) { return repo.blob(ctx, commit, name) })
	if err != nil {
		return empty, fmt.Errorf("invalid source snapshot: %w", err)
	}
	origin.Name, origin.Ref, origin.Commit = content.Name, ref, commit
	var result marketplace.Snapshot
	result.Source.Origin = origin
	result.Revisions = content.Revisions
	return result, nil
}

func (r repository) resolve(ctx context.Context, url, ref string) (string, string, error) {
	if format := marketplace.ObjectFormat(ref); format != "" {
		return strings.ToLower(ref), format, nil
	}
	if ref == "" {
		ref = "HEAD"
	}
	names := []string{ref}
	if ref != "HEAD" && !strings.HasPrefix(ref, "refs/") {
		names = []string{"refs/heads/" + ref, "refs/tags/" + ref}
	}
	data, err := r.run(ctx, append([]string{"ls-remote", "--", url}, names...)...)
	if err != nil {
		return "", "", err
	}
	var matched, format string
	for line := range strings.SplitSeq(string(data), "\n") {
		id, name, _ := strings.Cut(line, "\t")
		// ls-remote also accepts suffix patterns. Never use a partial match.
		if !slices.Contains(names, name) {
			continue
		}
		if matched != "" {
			return "", "", marketplace.Diagnostic{Message: "ambiguous Git ref; use refs/heads/ or refs/tags/"}
		}
		matched, format = name, marketplace.ObjectFormat(id)
	}
	if matched == "" {
		return "", "", marketplace.Diagnostic{Message: "requested Git ref not found"}
	}
	if format == "" {
		return "", "", marketplace.Diagnostic{Message: "unsupported Git object format"}
	}
	return matched, format, nil
}

func (r repository) blob(ctx context.Context, commit, name string) ([]byte, error) {
	entry, err := r.run(ctx, "ls-tree", "-zl", "--full-tree", commit, "--", name)
	if err != nil {
		return nil, err
	}
	meta, actual, _ := strings.Cut(string(entry), "\t")
	fields := strings.Fields(meta)
	if actual != name+"\x00" || len(fields) != 4 || (fields[0] != "100644" && fields[0] != "100755") || fields[1] != "blob" || marketplace.ObjectFormat(fields[2]) == "" {
		return nil, marketplace.Problem{Path: name, Message: "expected a regular file in this commit"}
	}
	size, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil || size < 0 || size > marketplace.MaxFileBytes {
		return nil, marketplace.Problem{Path: name, Message: "exceeds 1 MiB"}
	}
	data, err := r.run(ctx, "cat-file", "blob", fields[2])
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != size {
		return nil, marketplace.Diagnostic{Message: "incomplete Git object"}
	}
	return data, nil
}
