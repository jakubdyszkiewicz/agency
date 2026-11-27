package cli

import (
	"testing"
	"time"

	"agency/internal/server"
)

// `agency ticket transition` waits while the server runs checks whose timeouts
// may add up to the 2h total verification limit.
func TestTransitionWaitsForTheLongestVerification(t *testing.T) {
	if d := requestTimeout("transition"); d <= 2*time.Hour {
		t.Fatalf("transition request timeout %v ends before checks adding up to 2h", d)
	}
}

// `agency apply` may stop the project's lead; the CLI must not give up while
// the server still works within its budget.
func TestApplyWaitsForTheServersBudget(t *testing.T) {
	if d := requestTimeout("apply"); d < server.WriteBudget("ApplyProject") {
		t.Fatalf("apply request timeout %v ends before the server's %v", d, server.WriteBudget("ApplyProject"))
	}
}
