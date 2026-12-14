package config

import (
	"strings"
	"unicode"
)

// Environment identifies the runtime environment where Meltica operates.
type Environment string

// Provider identifies a configured provider name in the application config.
type Provider string

const (
	// EnvDev marks the development environment.
	EnvDev Environment = "dev"
	// EnvStaging marks the staging environment.
	EnvStaging Environment = "staging"
	// EnvProd marks the production environment.
	EnvProd Environment = "prod"
	// EnvCI marks the continuous integration environment.
	EnvCI Environment = "ci"
)

func normalizeAdapterIdentifier(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func normalizeProviderName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}

	if strings.ContainsAny(trimmed, "-_/") {
		return strings.ToLower(trimmed)
	}

	if trimmed == strings.ToUpper(trimmed) {
		return trimmed
	}

	runes := []rune(trimmed)
	runes[0] = unicode.ToLower(runes[0])
	return string(runes)
}

// ResourceKey is for uniqueness and baseline membership only. Use exact
// names for routing and persistence. SimpleFold cycles through a class in
// ascending order and wraps to its smallest rune, matching strings.EqualFold.
func ResourceKey(name string) string {
	return strings.Map(func(r rune) rune {
		n := unicode.SimpleFold(r)
		for n > r {
			n = unicode.SimpleFold(n)
		}
		return n
	}, strings.TrimSpace(name))
}
