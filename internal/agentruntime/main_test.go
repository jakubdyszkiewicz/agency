package agentruntime

import (
	"os"
	"testing"

	"agency/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }
