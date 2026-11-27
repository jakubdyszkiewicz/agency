package cli

import (
	"testing"
	"time"
)

// `agency ticket transition` waits while the server runs checks whose timeouts
// may add up to the 2h total verification limit.
func TestTransitionWaitsForTheLongestVerification(t *testing.T) {
	if d := requestTimeout("transition"); d <= 2*time.Hour {
		t.Fatalf("transition request timeout %v ends before checks adding up to 2h", d)
	}
}
