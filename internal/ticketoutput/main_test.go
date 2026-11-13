package ticketoutput_test

import (
	"os"
	"testing"

	"awf/internal/testenv"
)

// Tests must not inherit an AWF agent session's server, token or Paseo daemon.
func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }
