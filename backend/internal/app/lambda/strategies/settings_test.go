package strategies

import "testing"

func TestDecimalSettingsBelongToTheirDeclaredAPI(t *testing.T) {
	meta := Metadata{Config: []ConfigField{{Name: "distance", Type: "decimal", Required: true}}}
	for _, raw := range []any{"0.00000000000000001", "1e-8", 0.5, 50, " 0 "} {
		if err := ValidateSettings(meta, 2, map[string]any{"distance": raw}); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range []any{nil, true, "NaN", "999e-999999", "", map[string]any{}, "0.1%"} {
		if err := ValidateSettings(meta, 2, map[string]any{"distance": raw}); err == nil {
			t.Fatal("accepted invalid decimal", raw)
		}
		if err := ValidateSettings(meta, 1, map[string]any{"distance": raw}); err != nil {
			t.Fatal("reinterpreted a contract 1 field", err)
		}
	}
	if err := ValidateSettings(meta, 2, map[string]any{}); err == nil {
		t.Fatal("missing explicit required input")
	}
}
