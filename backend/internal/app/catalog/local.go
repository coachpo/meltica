// Package catalog validates strategy sources and coordinates explicit
// synchronization, independently from installation into the runtime.
package catalog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/coachpo/meltica/internal/app/lambda/js"
	"github.com/coachpo/meltica/internal/domain/marketplace"
)

// Validate reads a publisher's working directory, including uncommitted
// changes. It never uses Git, executes modules or writes the registry.
func Validate(ctx context.Context, target string) error {
	info, err := os.Lstat(target)
	if err != nil {
		return fmt.Errorf("inspect marketplace path: %w", err)
	}
	dir := target
	if !info.IsDir() {
		if filepath.Base(target) != marketplace.Index {
			return fmt.Errorf("expected a directory or %s", marketplace.Index)
		}
		dir = filepath.Dir(target)
	}
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("inspect marketplace directory: %w", err)
	}
	if !dirInfo.IsDir() {
		return fmt.Errorf("expected a real marketplace directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open marketplace directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	_, err = js.ReadDistribution(ctx, func(name string) ([]byte, error) { return localFile(root, name) })
	if err != nil {
		return fmt.Errorf("validate source: %w", err)
	}
	return nil
}

func localFile(root *os.Root, name string) ([]byte, error) {
	current := "."
	for part := range strings.SplitSeq(name, "/") {
		parent := current
		current = filepath.Join(parent, part)
		info, err := root.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, marketplace.Problem{Path: name, Message: "not found"}
		}
		if err != nil {
			return nil, fmt.Errorf("inspect source file: %w", err)
		}
		if current == filepath.FromSlash(name) && !info.Mode().IsRegular() || current != filepath.FromSlash(name) && !info.IsDir() {
			return nil, marketplace.Problem{Path: name, Message: "expected a regular file without symbolic links"}
		}
		exact, err := checkCase(root, parent, part)
		if err != nil {
			return nil, err
		}
		if !exact {
			return nil, marketplace.Problem{Path: name, Message: "path case differs from the directory entry"}
		}
	}
	file, err := root.Open(current)
	if err != nil {
		return nil, fmt.Errorf("open distribution file: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, marketplace.MaxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read distribution file: %w", err)
	}
	return data, nil
}

// A case-insensitive worktree can resolve a misspelling Git will reject.
// Leave other platform-specific normalization (e.g. HFS Unicode) intact.
func checkCase(root *os.Root, parent, part string) (bool, error) {
	d, err := root.Open(parent)
	if err != nil {
		return false, fmt.Errorf("open containing directory: %w", err)
	}
	defer func() { _ = d.Close() }()
	entries, err := d.Readdirnames(-1)
	if err != nil {
		return false, fmt.Errorf("list source directory: %w", err)
	}
	variant := false
	for _, entry := range entries {
		if entry == part {
			return true, nil
		}
		if strings.EqualFold(entry, part) {
			variant = true
		}
	}
	return !variant, nil
}
