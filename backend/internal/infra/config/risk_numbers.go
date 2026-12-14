package config

import (
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/coachpo/meltica/internal/domain/schema"
	"github.com/coachpo/meltica/internal/infra/jsondoc"
)

// yaml.v3 can assign a fractional scalar to an integer, truncating it.
// Preserve the original scalar for the same precision check as HTTP.
func validateRiskNumbers(risk schema.RiskConfig, fields map[string]yaml.Node) error {
	for _, field := range []struct {
		key   string
		value float64
	}{
		{"orderThrottle", risk.OrderThrottle}, {"orderBurst", float64(risk.OrderBurst)},
		{"maxConcurrentOrders", float64(risk.MaxConcurrentOrders)}, {"maxRiskBreaches", float64(risk.MaxRiskBreaches)},
		{"priceBandPercent", risk.PriceBandPercent},
	} {
		if n, ok := fields[field.key]; ok && !jsondoc.FitsNumber(riskScalar(n), field.value) {
			return fmt.Errorf("risk %s loses precision", field.key)
		}
	}
	if breaker, ok := fields["circuitBreaker"]; ok {
		var options map[string]yaml.Node
		if err := breaker.Decode(&options); err != nil {
			return fmt.Errorf("read circuit breaker fields: %w", err)
		}
		if n, present := options["threshold"]; present && !jsondoc.FitsNumber(riskScalar(n), float64(risk.CircuitBreaker.Threshold)) {
			return fmt.Errorf("risk circuitBreaker.threshold loses precision")
		}
	}
	return nil
}

func riskScalar(n yaml.Node) string {
	if n.Kind == yaml.AliasNode {
		n = *n.Alias
	}
	text := strings.ReplaceAll(n.Value, "_", "")
	if n.ShortTag() == "!!int" {
		// Leave the YAML decoder's supported integer bases intact.
		if v, err := strconv.ParseInt(text, 0, 64); err == nil {
			return strconv.FormatInt(v, 10)
		}
	}
	return text
}
