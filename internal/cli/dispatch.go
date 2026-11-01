package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"awf/internal/agentruntime"
	"awf/internal/tickets"
	"awf/internal/workflow"
)

type dispatchOptions struct{ Runtime, Provider, Model, Thinking, Mode, Base string }

type dispatchReceipt struct {
	TicketID     int64                  `json:"ticket_id" yaml:"ticket_id"`
	DispatchID   string                 `json:"dispatch_id" yaml:"dispatch_id"`
	AgentRuntime string                 `json:"agent_runtime" yaml:"agent_runtime"`
	Status       string                 `json:"status" yaml:"status"`
	AgentID      string                 `json:"agent_id" yaml:"agent_id"`
	Workspace    agentruntime.Workspace `json:"workspace" yaml:"workspace"`
}

func runtimeRequest(config workflow.Config, workflowName string, options dispatchOptions) (agentruntime.Request, agentruntime.Runtime, error) {
	runtime := config.Spec.AgentRuntime
	if runtime == nil || runtime.Paseo == nil {
		return agentruntime.Request{}, nil, errors.New("configure spec.agentRuntime.paseo.projectKey in the project workflow before dispatching")
	}
	name := options.Runtime
	if name == "" {
		name = runtime.Type
	}
	if name != "paseo" {
		return agentruntime.Request{}, nil, fmt.Errorf("unsupported agent runtime %q; available: paseo", name)
	}
	if runtime.Paseo.Host != "" {
		return agentruntime.Request{}, nil, errors.New("remote Paseo dispatch is not supported yet; use a project on the local Paseo daemon")
	}
	p := runtime.Paseo
	w, ok := config.Spec.Workflows[workflowName]
	if !ok {
		return agentruntime.Request{}, nil, fmt.Errorf("workflow %q does not exist", workflowName)
	}
	stage := w.StageDefinition(w.StartStage)
	a, ok := config.Agent(stage.Agent)
	if !ok {
		return agentruntime.Request{}, nil, fmt.Errorf("start stage %q must reference a configured agent before dispatching", w.StartStage)
	}
	settings := a.Provider.Settings()
	in := agentruntime.Request{ProjectKey: p.ProjectKey, AgentName: a.Name, Provider: a.Provider.Kind, Model: settings.Model, Thinking: settings.Thinking, Mode: settings.Mode, Base: options.Base}
	if options.Provider != "" {
		in.Provider = options.Provider
	}
	if options.Model != "" {
		in.Model = options.Model
	}
	if options.Thinking != "" {
		in.Thinking = options.Thinking
	}
	if options.Mode != "" {
		in.Mode = options.Mode
	}
	if in.Provider == "" {
		in.Provider = "codex"
	}
	if in.Mode == "" && strings.Split(in.Provider, "/")[0] == "codex" {
		in.Mode = "auto-review"
	}
	if in.Base == "" {
		return in, nil, errors.New("--base must name a Git revision")
	}
	return in, agentruntime.Paseo{}, nil
}

func dispatchTicket(ctx context.Context, id int64, serverURL string, options dispatchOptions, format outputFormat, out, stderr io.Writer) error {
	ticketID := strconv.FormatInt(id, 10)
	var ticket tickets.Ticket
	if err := apiCall(ctx, serverURL, "get", ticketID, "", nil, http.StatusOK, &ticket); err != nil {
		return err
	}
	if ticket.Project == "" || ticket.Stage != "backlog" || ticket.Agent != nil {
		return errors.New("dispatch requires an unclaimed backlog ticket with a project workflow")
	}
	var config workflow.Config
	if err := apiCall(ctx, serverURL, "project", ticket.Project, "", nil, http.StatusOK, &config); err != nil {
		return err
	}
	if _, _, err := runtimeRequest(config, ticket.Workflow, options); err != nil {
		return err
	}
	if _, err := exec.LookPath("paseo"); err != nil {
		return fmt.Errorf("Paseo CLI is required for dispatch: %w", err)
	}
	var dispatch tickets.Dispatch
	if err := apiCall(ctx, serverURL, "beginDispatch", ticketID, "", nil, http.StatusCreated, &dispatch); err != nil {
		return err
	}
	preparing := true
	defer func() {
		if preparing {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = apiCall(cleanup, serverURL, "updateDispatch", ticketID, dispatch.ID, map[string]string{"status": "failed", "error": "dispatch preparation did not complete"}, http.StatusNoContent, nil)
		}
	}()
	in, runtime, err := runtimeRequest(dispatch.Project, dispatch.Ticket.Workflow, options)
	if err != nil {
		return err
	}
	in.DispatchID, in.TicketID, in.Project, in.Title, in.ServerURL = dispatch.ID, id, dispatch.Ticket.Project, dispatch.Ticket.Title, serverURL
	var instructions bytes.Buffer
	if err := printTicket(&instructions, "markdown", "instructions", serverURL, dispatch.Ticket); err != nil {
		return err
	}
	in.Prompt = instructions.String()
	start := dispatch.Project.Spec.Workflows[dispatch.Ticket.Workflow].StartStage
	worker := dispatch.Project.Spec.Workflows[dispatch.Ticket.Workflow].StageDefinition(start)
	if a, ok := dispatch.Project.Agent(worker.Agent); ok && a.Prompt != "" {
		in.Prompt = a.Prompt + "\n\n" + in.Prompt
	}
	fmt.Fprintf(stderr, "Preparing a new Paseo worktree for ticket %d…\n", id)
	workspace, err := runtime.Prepare(ctx, in)
	if err != nil {
		return fmt.Errorf("prepare dispatch: %w (created workspace, if any: %s)", err, workspace.ID)
	}
	if err := apiCall(ctx, serverURL, "updateDispatch", ticketID, dispatch.ID, map[string]string{"status": "launching"}, http.StatusNoContent, nil); err != nil {
		return err
	}
	preparing = false
	fmt.Fprintf(stderr, "Starting the agent in workspace %s…\n", workspace.ID)
	agent, err := runtime.Launch(ctx, in, workspace)
	if err != nil {
		return fmt.Errorf("launch outcome could not be confirmed: %w; dispatch %s remains reserved to prevent duplicates; inspect Paseo workspace %s before retrying", err, dispatch.ID, workspace.ID)
	}
	claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var linked tickets.Ticket
	err = apiCall(claimCtx, serverURL, "claim", ticketID, "", tickets.ClaimInput{Runtime: "paseo", HostID: workspace.HostID, WorkspaceID: workspace.ID, AgentID: agent.ID, DispatchID: dispatch.ID}, http.StatusOK, &linked)
	if err != nil {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer stopCancel()
		stopErr := runtime.Stop(stopCtx, agent.ID)
		return fmt.Errorf("agent %s launched but association was not confirmed: %w; stop result: %v; inspect dispatch %s before retrying", agent.ID, err, stopErr, dispatch.ID)
	}
	receipt := dispatchReceipt{TicketID: id, DispatchID: dispatch.ID, AgentRuntime: "paseo", Status: "launched", AgentID: agent.ID, Workspace: workspace}
	if format == "json" {
		return json.NewEncoder(out).Encode(receipt)
	}
	return printMarkdown(out, map[string]any{"kind": "dispatch", "ticket_id": id, "dispatch_id": dispatch.ID, "agent_runtime": "paseo", "status": "launched", "agent_id": agent.ID, "workspace": workspace}, fmt.Sprintf("# Ticket %d dispatched\n\nStarted an independent Paseo agent in a new worktree and sent its AWF instructions.\n\nThe handoff instructs the agent to transition from backlog to %s. Open AWF Board to follow progress or jump to the agent thread.\n", id, dispatch.Project.Spec.Workflows[dispatch.Ticket.Workflow].StartStage))
}
