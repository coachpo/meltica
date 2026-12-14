package schema

import "strings"

var (
	sensitiveFragments = []string{
		"secret",
		"passphrase",
		"apikey",
		"privatekey",
		"privkey",
		"token",
		"password",
		"accesskey",
	}

	settingReplacer = strings.NewReplacer("-", "", "_", "", " ", "")
)

// RedactConfig removes credential fields from operator-visible JSON while
// preserving nulls, empty collections and array positions.
func RedactConfig(cfg map[string]any) map[string]any {
	clean := make(map[string]any, len(cfg))
	for key, value := range cfg {
		if !SensitiveKey(key) {
			clean[key] = redactedValue(value)
		}
	}
	return clean
}

func redactedValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		return RedactConfig(v)
	case []any:
		clean := make([]any, len(v))
		for i, item := range v {
			clean[i] = redactedValue(item)
		}
		return clean
	case []string:
		return append([]string{}, v...)
	default:
		return value
	}
}

// SensitiveKey reports whether a configuration key is sensitive.
func SensitiveKey(key string) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return false
	}
	normalized := strings.ToLower(trimmed)
	normalized = settingReplacer.Replace(normalized)
	for _, fragment := range sensitiveFragments {
		if strings.Contains(normalized, fragment) {
			return true
		}
	}
	return false
}

// ContainsSecrets checks the full operator settings tree, including arrays.
func ContainsSecrets(cfg map[string]any) bool {
	if len(cfg) == 0 {
		return false
	}
	for key, value := range cfg {
		if SensitiveKey(key) {
			return true
		}
		if containsSecret(value) {
			return true
		}
	}
	return false
}

func containsSecret(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		return ContainsSecrets(v)
	case []any:
		for _, item := range v {
			if containsSecret(item) {
				return true
			}
		}
	}
	return false
}
