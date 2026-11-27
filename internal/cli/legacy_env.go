package cli

import (
	"os"
	"strings"
)

// ApplyLegacyEnv sets each AGENCY_* variable that is unset or empty from the
// AWF_* variable of the same name, used before the project was renamed from
// AWF. Deployments and agent sessions configured with the old names keep
// working; a nonempty AGENCY_* value always wins. An empty one counts as unset,
// as it does everywhere the variables are read.
func ApplyLegacyEnv() {
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		rest, ok := strings.CutPrefix(name, "AWF_")
		if !ok {
			continue
		}
		current := "AGENCY_" + strings.ReplaceAll(rest, "AWF", "AGENCY")
		if os.Getenv(current) == "" {
			os.Setenv(current, value)
		}
	}
}
