package strategies

import (
	"fmt"
	"strings"

	"github.com/coachpo/meltica/internal/domain/market"
	"github.com/coachpo/meltica/internal/domain/marketplace"
)

// SettingError exposes only the invalid field name to refresh receipts.
type SettingError struct {
	Field string
	cause error
}

func (e *SettingError) Error() string { return e.cause.Error() }

// Unwrap returns the reason the setting did not satisfy its declaration.
func (e *SettingError) Unwrap() error { return e.cause }

// ValidateSettings applies the pinned script API, not the current latest.
// Numeric input from an existing instance can still be submitted unchanged;
// decimal text is the only way to preserve precision beyond a JS number.
func ValidateSettings(meta Metadata, contract int32, config map[string]any) error {
	for _, field := range meta.Config {
		decimal := contract == marketplace.QuoteContract && strings.EqualFold(field.Type, "decimal")
		if !decimal && !strings.EqualFold(field.Type, "duration") {
			continue
		}
		raw, present := config[field.Name]
		if !present {
			if field.Required {
				return &SettingError{Field: field.Name, cause: fmt.Errorf("%s is required", field.Name)}
			}
			continue
		}
		if decimal {
			var value string
			switch v := raw.(type) {
			case int, int64, float64:
				value = fmt.Sprint(v)
			case string:
				value = strings.TrimSpace(v)
			}
			if _, ok := market.Decimal(value); !ok {
				return &SettingError{Field: field.Name, cause: fmt.Errorf("%s: expected a decimal number", field.Name)}
			}
			continue
		}
		if _, err := DurationMillis(raw); err != nil {
			return &SettingError{Field: field.Name, cause: fmt.Errorf("%s: %w", field.Name, err)}
		}
	}
	return nil
}
