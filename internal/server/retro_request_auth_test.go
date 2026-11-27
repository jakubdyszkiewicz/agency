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

// A stage agent session that Agency asked for a retro may submit it after it was
// released, and may do nothing else. Admins ask again; leads and workers cannot.
func TestRetroRequestAuthorization(t *testing.T) {
	h := newLeadHarness(t)
	data, err := os.ReadFile("../../examples/agency-workflow-lead.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := workflow.Parse(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	c.Spec.Retro = &workflow.Retro{Enabled: true}
	if _, err := h.store.Apply(h.ctx, c); err != nil {
		t.Fatal(err)
	}
	own := h.own.ID
	for _, stage := range []string{"implement", "done"} {
		if _, err := h.store.TransitionAs(h.ctx, own, stage, "dev-example-project"); err != nil {
			t.Fatal(err)
		}
	}
	// A pending retro request does not block taking the ticket over; the
	// original developer session is released and has only been asked.
	if _, err := h.store.Claim(h.ctx, own, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "ws", AgentID: "dev-2", Handoff: true, AuthSessionID: "binding-2"}); err != nil {
		t.Fatal(err)
	}
	ownPath := fmt.Sprintf("/api/v1/tickets/%d", own)
	asked := h.workerToken
	other, err := tickets.AgentToken("other", h.foreign.ID, "developer", "binding-other")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, token, method, path, body string
		status                          int
	}{
		{"asked released session cannot read the ticket", asked, "GET", ownPath, "", 403},
		{"asked released session cannot list retros", asked, "GET", ownPath + "/retros", "", 403},
		{"asked released session cannot transition", asked, "POST", ownPath + "/transitions", `{}`, 403},
		{"asked released session cannot ask", asked, "POST", ownPath + "/questions", `{"body":"x"}`, 403},
		{"asked released session cannot request retros", asked, "POST", ownPath + "/retros/requests", "", 403},
		{"worker of another ticket cannot submit", other, "POST", ownPath + "/retros", `{"body":"x"}`, 403},
		{"lead cannot request retros", h.leadToken, "POST", ownPath + "/retros/requests", "", 403},
		{"asked released session submits", asked, "POST", ownPath + "/retros", `{"body":"The prompt omitted the test command."}`, 201},
		{"asked session submits again", asked, "POST", ownPath + "/retros", `{"body":"One more thing."}`, 201},
		{"admin asks again", h.adminToken, "POST", ownPath + "/retros/requests", "", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := h.do(tc.token, tc.method, tc.path, tc.body)
			if code != tc.status {
				t.Fatalf("status %d want %d: %s", code, tc.status, body)
			}
		})
	}
	get := func(token string) api.Ticket {
		code, body := h.do(token, "GET", ownPath, "")
		var v api.Ticket
		if code != 200 || json.Unmarshal(body, &v) != nil {
			t.Fatalf("get: %d %s", code, body)
		}
		return v
	}
	for name, token := range map[string]string{"admin": h.adminToken, "lead": h.leadToken} {
		v := get(token)
		if v.RetroRequests == nil || len(*v.RetroRequests) != 1 || (*v.RetroRequests)[0].AgentName != "developer" || len((*v.RetroRequests)[0].Retros) != 2 || (*v.RetroRequests)[0].Status != api.RetroRequestStatusPending {
			t.Fatalf("%s sees the requests: %+v", name, v.RetroRequests)
		}
	}
	if _, err := h.store.Archive(h.ctx, own, true); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ token, path string }{"asked session submits": {asked, "/retros"}, "admin asks": {h.adminToken, "/retros/requests"}} {
		method, body := "POST", `{"body":"x"}`
		if strings.HasSuffix(tc.path, "requests") {
			body = ""
		}
		code, out := h.do(tc.token, method, ownPath+tc.path, body)
		if code != 403 && code != 409 {
			t.Fatalf("%s after archive: %d %s", name, code, out)
		}
	}
}
