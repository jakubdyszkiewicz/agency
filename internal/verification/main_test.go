package verification_test

import (
	"os"
	"testing"

	"agency/internal/testenv"
)

// Tests must not inherit an Agency agent session's server, token or Paseo daemon.
func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }
