package agentruntime

import (
	"os"
	"testing"

	"awf/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }
