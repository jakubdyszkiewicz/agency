// Package testenv keeps tests independent of the caller's environment.
package testenv

import (
	"os"
	"strings"
	"testing"
)

// Run unsets every AGENCY_*, legacy AWF_* and PASEO_* variable, then runs the tests. Call it
// from TestMain so an Agency agent session's variables never reach the tests;
// tests set what they read with t.Setenv.
func Run(m *testing.M) int {
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "AGENCY_") || strings.HasPrefix(name, "AWF_") || strings.HasPrefix(name, "PASEO_") {
			os.Unsetenv(name)
		}
	}
	return m.Run()
}
