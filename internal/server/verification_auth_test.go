package server_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"agency/internal/api"
	"agency/internal/tickets"
	"agency/internal/workflow"
)

// A ticket's verification is readable by whoever may read the ticket: the
// worker sees its own ticket's current stage and history, never the project.
func TestVerificationVisibilityAuthorization(t *testing.T) {
	h := newLeadHarness(t)
	data, err := os.ReadFile("../../examples/agency-workflow-lead.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := workflow.Parse(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	w := c.Spec.Workflows["feature"]
	w.Stages[0].Verification = workflow.Verification{Execution: "worker-workspace", Checks: []workflow.Check{{Name: "tests", Kind: "command", Command: &workflow.Command{Run: "mise run test", Timeout: "20s"}}}}
	c.Spec.Workflows["feature"] = w
	if _, err := h.store.Apply(h.ctx, c.Normalized()); err != nil {
		t.Fatal(err)
	}
	foreignWorker, err := tickets.AgentToken("other", h.foreign.ID, "developer", "binding-other")
	if err != nil {
		t.Fatal(err)
	}
	ticket := fmt.Sprintf("/api/v1/tickets/%d", h.own.ID)
	foreign := fmt.Sprintf("/api/v1/tickets/%d", h.foreign.ID)
	for _, tc := range []struct {
		name, token, path string
		status            int
		stageChecks       bool
	}{
		{"worker reads its ticket with the stage verification", h.workerToken, ticket, 200, true},
		{"worker reads its verification history", h.workerToken, ticket + "/verifications", 200, false},
		{"worker cannot read the project configuration", h.workerToken, "/api/v1/projects/example-project", 403, false},
		{"worker of another ticket cannot read the ticket", foreignWorker, ticket, 403, false},
		{"worker of another ticket cannot read its history", foreignWorker, ticket + "/verifications", 403, false},
		{"lead reads the ticket", h.leadToken, ticket, 200, true},
		{"lead reads the history", h.leadToken, ticket + "/verifications", 200, false},
		{"lead gets not found for another project's ticket", h.leadToken, foreign, 404, false},
		{"lead gets not found for another project's history", h.leadToken, foreign + "/verifications", 404, false},
		{"admin reads the ticket", h.adminToken, ticket, 200, true},
		{"admin reads the history", h.adminToken, ticket + "/verifications", 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := h.do(tc.token, "GET", tc.path, "")
			if code != tc.status {
				t.Fatalf("status %d want %d: %s", code, tc.status, body)
			}
			if code != 200 {
				return
			}
			if strings.HasSuffix(tc.path, "/verifications") {
				var list api.VerificationList
				if err := json.Unmarshal(body, &list); err != nil {
					t.Fatalf("history: %s %v", body, err)
				}
				return
			}
			var got api.Ticket
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			if !tc.stageChecks {
				return
			}
			sv := got.StageVerification
			if sv == nil || sv.Checks == nil || len(*sv.Checks) != 1 || (*sv.Checks)[0].Name != "tests" || (*sv.Checks)[0].Command == nil || (*sv.Checks)[0].Command.Run != "mise run test" || *(*sv.Checks)[0].Command.Timeout != "20s" {
				t.Fatalf("stage_verification: %s", body)
			}
		})
	}
}
