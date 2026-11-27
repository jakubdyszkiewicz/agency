package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"agency/internal/api"
	"agency/internal/apimapping"
	"agency/internal/tickets"
	"agency/internal/workflow"
)

func newAPI(base string, timeout time.Duration) (*api.Client, error) {
	u, e := url.Parse(base)
	if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("server must be an http or https URL without a query or fragment")
	}
	token := os.Getenv("AGENCY_TOKEN")
	return api.NewClient(strings.TrimRight(base, "/"),
		api.WithHTTPClient(&http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}),
		api.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			return nil
		}),
	)
}

// requestTimeout is how long the CLI waits for the server to answer op.
func requestTimeout(op string) time.Duration {
	switch op {
	case "transition":
		return workflow.MaxTransitionDuration
	case "launchDispatch":
		return workflow.MaxVerificationDuration + 30*time.Second
	case "archive":
		return tickets.WorkspaceArchiveTimeout + 30*time.Second
	}
	return 10 * time.Second
}

func apiCall(ctx context.Context, base, op, id, extra string, input any, status int, output any) error {
	c, e := newAPI(base, requestTimeout(op))
	if e != nil {
		return e
	}
	var resp *http.Response
	switch op {
	case "apply":
		body := apimapping.ToConfig(input.(workflow.Config))
		resp, e = c.ApplyProject(ctx, body)
	case "project":
		resp, e = c.GetProject(ctx, id)
	case "create":
		body := func() api.CreateTicket {
			v := input.(tickets.CreateInput)
			return api.CreateTicket{Title: v.Title, Description: v.Description, Project: v.Project, Workflow: v.Workflow}
		}()
		resp, e = c.CreateTicket(ctx, body)
	case "get":
		resp, e = c.GetTicket(ctx, id)
	case "delete":
		resp, e = c.DeleteTicket(ctx, id)
	case "archive":
		resp, e = c.ArchiveTicket(ctx, id, &api.ArchiveTicketParams{Force: apimapping.Opt(input.(bool))})
	case "accept":
		body := api.AcceptTicket{ApprovalId: input.(map[string]string)["approval_id"]}
		resp, e = c.AcceptTicket(ctx, id, body)
	case "claim":
		body := func() api.ClaimTicket {
			v := input.(tickets.ClaimInput)
			return api.ClaimTicket{Runtime: api.ClaimTicketRuntime(v.Runtime), HostId: v.HostID, AgentId: v.AgentID, WorkspaceId: v.WorkspaceID, Handoff: v.Handoff, DispatchId: v.DispatchID}
		}()
		resp, e = c.ClaimTicket(ctx, id, body)
	case "transition":
		body := api.TransitionTicket{AgentId: apimapping.Opt(input.(map[string]string)["agent_id"])}
		resp, e = c.TransitionTicket(ctx, id, body)
	case "launchDispatch":
		resp, e = c.LaunchDispatch(ctx, id, input.(api.LaunchDispatchRequest))
	case "beginDispatch":
		resp, e = c.BeginDispatch(ctx, id)
	case "updateDispatch":
		body := func() api.UpdateDispatch {
			v := input.(map[string]string)
			return api.UpdateDispatch{Status: api.UpdateDispatchStatus(v["status"]), Error: v["error"]}
		}()
		resp, e = c.UpdateDispatch(ctx, id, extra, body)
	default:
		return fmt.Errorf("unknown API operation %q", op)
	}
	if e != nil {
		return fmt.Errorf("contact agency server: %w", e)
	}
	defer resp.Body.Close()
	return decodeAPIResponse(resp, status, output)
}
func decodeAPIResponse(resp *http.Response, status int, output any) error {
	if resp.StatusCode != status {
		var failure struct {
			Error        string                      `json:"error"`
			Verification *tickets.VerificationResult `json:"verification"`
		}
		if e := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&failure); e == nil && failure.Error != "" {
			if failure.Verification != nil {
				return &tickets.VerificationFailure{Result: *failure.Verification}
			}
			return fmt.Errorf("server returned %s: %s", resp.Status, failure.Error)
		}
		return fmt.Errorf("server returned %s", resp.Status)
	}
	if output != nil {
		if e := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(output); e != nil {
			return fmt.Errorf("decode server response: %w", e)
		}
	}
	return nil
}
