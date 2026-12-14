package strategies

import (
	"testing"
	"time"
)

func TestStrictIntervals(t *testing.T) {
	for _, tc := range []struct {
		raw any
		ms  float64
	}{{"1m30s", 90_000}, {"1.5h2.5s10ms", 5402510}, {"0", 0}, {"100µs", 0.1}, {250, 250}, {3.5, 3.5}} {
		n, err := DurationMillis(tc.raw)
		if err != nil || n != tc.ms {
			t.Fatal(tc.raw, n, err)
		}
	}
	for _, raw := range []any{"1m junk", "", nil, -1, "3d", "-1ms", map[string]any{}, time.Duration(-1)} {
		if _, err := DurationMillis(raw); err == nil {
			t.Errorf("%v accepted", raw)
		}
	}
}
