package schema

import (
	"fmt"
	"strconv"
)

// ScriptContract is an optional wire pin. Its zero value represents
// omission only; an explicitly supplied version must be positive.
type ScriptContract int32

// UnmarshalJSON distinguishes a missing expected API from a malformed one.
func (v *ScriptContract) UnmarshalJSON(data []byte) error {
	n, err := strconv.ParseInt(string(data), 10, 32)
	if err != nil || n <= 0 {
		return fmt.Errorf("script contract must be a positive integer")
	}
	*v = ScriptContract(n)
	return nil
}
