package jsondoc

import (
	"strconv"
	"strings"
)

// FitsNumber reports whether a control number retains its decimal value
// after decoding and a round trip through a JS client. This check is for
// numeric literals, never for opaque IDs or exact decimal strings.
func FitsNumber(raw string, value float64) bool {
	const safe = 1<<53 - 1
	if !(value >= -safe && value <= safe) {
		return false
	}
	output := strconv.FormatFloat(value, 'g', -1, 64)
	if raw == output {
		return true
	}
	digits, power := numberParts(raw)
	result, exp := numberParts(output)
	return digits != "" && digits == result && power == exp
}

// Compare the significant digits and decimal exponent without expanding
// powers of ten. The outer decoder has already checked the syntax.
func numberParts(text string) (string, int64) {
	base, suffix, found := strings.Cut(strings.ToLower(text), "e")
	sign := ""
	if strings.HasPrefix(base, "-") {
		sign = "-"
	}
	whole, frac, _ := strings.Cut(strings.TrimLeft(base, "+-"), ".")
	raw := whole + frac
	if raw == "" || strings.Trim(raw, "0123456789") != "" {
		return "", 0
	}
	digits := strings.TrimLeft(raw, "0")
	if digits == "" {
		return "0", 0
	}
	var power int64
	if found {
		n, err := strconv.ParseInt(suffix, 10, 32)
		if err != nil {
			return "", 0
		}
		power = n
	}
	coefficient := strings.TrimRight(digits, "0")
	return sign + coefficient, power - int64(len(frac)) + int64(len(digits)-len(coefficient))
}
