package tickets

import (
	"testing"
	"time"

	"agency/internal/workflow"
)

// A stage that applies is never cut off before its checks' own timeouts: the
// verification budget covers every check's timeout plus the Paseo work around
// them, such as the reviewed stage's Git snapshot (up to 60s).
func TestVerificationBudgetCoversEveryCheckTimeout(t *testing.T) {
	check := func(name, timeout string) workflow.Check {
		return workflow.Check{Name: name, Kind: "command", Command: &workflow.Command{Run: "true", Timeout: timeout}}
	}
	for name, spec := range map[string]workflow.Verification{
		// This project's own implement stage: 65m of checks in total.
		"checks adding up to 65m":   {Execution: "worker-workspace", Checks: []workflow.Check{check("check", "10m"), check("test", "15m"), check("docs", "10m"), check("integration", "30m")}},
		"one 30m check with review": {Execution: "worker-workspace", Checks: []workflow.Check{check("integration", "30m")}, Review: &workflow.Review{Reviewers: []workflow.Reviewer{{Name: "reviewer", Agent: "reviewer"}}}},
		"default timeouts":          {Execution: "worker-workspace", Checks: []workflow.Check{check("a", ""), check("b", ""), check("c", ""), check("d", "")}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := spec.Validate(); err != nil {
				t.Fatalf("the stage must apply: %v", err)
			}
			var checks time.Duration
			for _, c := range spec.Checks {
				d, err := c.Command.Duration()
				if err != nil {
					t.Fatal(err)
				}
				checks += d
			}
			if budget := verificationBudget(spec); budget < checks+time.Minute {
				t.Fatalf("verification budget %v cuts off checks whose timeouts add up to %v, before the overhead allowance", budget, checks)
			}
		})
	}
}
