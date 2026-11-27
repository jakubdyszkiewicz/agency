package cli

import (
	"os"
	"strings"
)

// ApplyLegacyEnv sets each AGENCY_* variable that is unset from the AWF_*
// variable of the same name, used before the project was renamed from AWF.
// Deployments and agent sessions configured with the old names keep working;
// an AGENCY_* value always wins.
func ApplyLegacyEnv() {
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		rest, ok := strings.CutPrefix(name, "AWF_")
		if !ok {
			continue
		}
		current := "AGENCY_" + strings.ReplaceAll(rest, "AWF", "AGENCY")
		if _, set := os.LookupEnv(current); !set {
			os.Setenv(current, value)
		}
	}
}
