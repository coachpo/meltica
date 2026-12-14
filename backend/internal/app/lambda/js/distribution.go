package js

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"unicode/utf8"

	"github.com/coachpo/meltica/internal/domain/marketplace"
	"github.com/coachpo/meltica/internal/infra/jsondoc"
)

// Distribution files cannot declare gateway ownership or provenance.
type distributionEntry struct {
	Tags   map[string]string `json:"tags"`
	Hashes map[string]struct {
		Tag      string `json:"tag"`
		Path     string `json:"path"`
		Contract int32  `json:"contract"`
	} `json:"hashes"`
}

// ReadDistribution validates the index, alias graph and exact bytes from a
// single tree. Parsing syntax must not initialize third-party JavaScript.
func ReadDistribution(ctx context.Context, read marketplace.ReadFile) (marketplace.Distribution, error) {
	var result marketplace.Distribution
	var problems marketplace.Problems
	issue := func(path, message string) {
		problems = append(problems, marketplace.Problem{Path: path, Message: message})
	}
	file := func(path string) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("read source: %w", err)
		}
		data, err := read(path)
		var p marketplace.Problem
		if errors.As(err, &p) {
			problems = append(problems, p)
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read distribution file: %w", err)
		}
		if len(data) > marketplace.MaxFileBytes {
			issue(path, "exceeds 1 MiB")
			return nil, nil
		}
		if len(data) == 0 || !utf8.Valid(data) {
			issue(path, "expected nonempty UTF-8")
			return nil, nil
		}
		return data, nil
	}
	var index struct {
		Name string `json:"name"`
	}
	data, err := file(marketplace.Index)
	if err != nil {
		return result, err
	}
	if data != nil {
		if err := jsondoc.Decode(data, &index); err != nil {
			issue(marketplace.Index, err.Error())
		} else if !marketplace.CheckDisplayName(index.Name) {
			issue(marketplace.Index, "name must be a nonempty single line of up to 128 bytes without surrounding whitespace")
		}
	}
	const manifest = "registry.json"
	data, err = file(manifest)
	if err != nil {
		return result, err
	}
	var registry map[string]distributionEntry
	if data != nil {
		if err := jsondoc.Decode(data, &registry); err != nil {
			issue(manifest, err.Error())
			return result, problems
		}
	}
	total := 0
	revisions := make([]marketplace.Revision, 0)
	seen := make(map[string]string)
	for _, name := range slices.Sorted(maps.Keys(registry)) {
		entry := registry[name]
		if !validName(name) {
			issue(manifest, fmt.Sprintf("invalid strategy name %q", name))
			continue
		}
		if len(entry.Hashes) == 0 || entry.Tags["latest"] == "" {
			issue(manifest, fmt.Sprintf("%s requires revisions and latest", name))
			continue
		}
		aliases := make(map[string][]string)
		for _, tag := range slices.Sorted(maps.Keys(entry.Tags)) {
			target := entry.Tags[tag]
			if _, ok := entry.Hashes[target]; !ok || !validAlias(name, tag) {
				issue(manifest, fmt.Sprintf("invalid alias %s:%s", name, tag))
				continue
			}
			aliases[target] = append(aliases[target], tag)
		}
		for _, hash := range slices.Sorted(maps.Keys(entry.Hashes)) {
			loc := entry.Hashes[hash]
			if !isHashIdentifier(hash) || normalizeHash(hash) != hash || !validAlias(name, loc.Tag) || loc.Path != revisionPath(name, hash) || loc.Contract <= 0 {
				issue(manifest, fmt.Sprintf("invalid hash, path, tag or contract for %s@%s", name, hash))
				continue
			}
			if first, ok := seen[hash]; ok {
				issue(loc.Path, "hash is already assigned to "+first)
				continue
			}
			seen[hash] = name
			body, err := file(loc.Path)
			if err != nil {
				return result, err
			}
			if body == nil {
				continue
			}
			total += len(body)
			if total > marketplace.MaxSnapshotBytes {
				issue(manifest, "combined script size exceeds 64 MiB")
				return result, problems
			}
			if sourceHash(body) != hash {
				issue(loc.Path, "script SHA-256 does not match the manifest")
				continue
			}
			if marketplace.Supports(loc.Contract) {
				if _, err := compileScript(loc.Path, body); err != nil {
					issue(loc.Path, "invalid JavaScript for this contract")
					continue
				}
			}
			revisions = append(revisions, marketplace.Revision{Selection: marketplace.Selection{Name: name, Hash: hash}, Tag: loc.Tag, Contract: loc.Contract, Aliases: append([]string{}, aliases[hash]...), Body: body})
		}
	}
	if len(problems) > 0 {
		return result, problems
	}
	result.Name, result.Revisions = index.Name, revisions
	return result, nil
}
