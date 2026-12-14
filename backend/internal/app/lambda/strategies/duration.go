package strategies

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// DurationMillis parses one nonnegative setting. The helper is identical
// in the live VM and the sandbox, including compound and fractional units.
// Numeric JSON settings represent milliseconds, as in helpers.sleep.
func DurationMillis(raw any) (float64, error) {
	switch x := raw.(type) {
	case string:
		if d, err := time.ParseDuration(strings.TrimSpace(x)); err == nil && d >= 0 {
			return float64(d) / float64(time.Millisecond), nil
		}
	case int:
		return DurationMillis(float64(x))
	case int64:
		return DurationMillis(float64(x))
	case float64:
		if x >= 0 && x < float64(math.MaxInt64)/float64(time.Millisecond) {
			return x, nil
		}
	}
	return 0, fmt.Errorf("expected a nonnegative duration such as 1m30s")
}
