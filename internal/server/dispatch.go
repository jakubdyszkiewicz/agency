package server

import (
	"agency/internal/agentruntime"
	"agency/internal/api"
	"agency/internal/ticketoutput"
	"agency/internal/tickets"
	"agency/internal/tracing"
	"agency/internal/workflow"
	"bytes"
	"context"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"strings"
	"time"
)

type dispatchError struct{ message string }

func (e *dispatchError) Error() string { return e.message }
func dispatchFailure(format string, args ...any) error {
	return &dispatchError{fmt.Sprintf(format, args...)}
}

func value(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
func runtimeRequest(config workflow.Config, workflowName string, options api.LaunchDispatchRequest) (agentruntime.Request, agentruntime.Runtime, error) {
	runtime := config.Spec.AgentRuntime
	if runtime == nil || runtime.Paseo == nil {
		return agentruntime.Request{}, nil, errors.New("configure spec.agentRuntime (type paseo) in the project workflow before dispatching")
	}
	name := value(options.Runtime)
	if name == "" {
		name = runtime.Type
	}
	if name != "paseo" {
		return agentruntime.Request{}, nil, fmt.Errorf("unsupported agent runtime %q; available: paseo", name)
	}
	if runtime.Paseo.Host != "" {
		return agentruntime.Request{}, nil, errors.New("remote Paseo dispatch is not supported yet; use a project on the local Paseo daemon")
	}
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
	in := agentruntime.Request{ProjectKey: config.PaseoProjectKey(), AgentName: a.Name, Provider: a.Provider.PaseoName(), Model: settings.Model, Thinking: settings.Thinking, Mode: settings.Mode, Base: options.Base}
	providerKind := a.Provider.Kind
	if value(options.Provider) != "" {
		in.Provider = value(options.Provider)
		// Known provider overrides carry their own kind. An arbitrary Paseo
		// name has no family information, so retain the configured kind.
		switch kind := strings.Split(in.Provider, "/")[0]; kind {
		case "codex", "claude", "opencode", "mock":
			providerKind = kind
		}
	}
	if value(options.Model) != "" {
		in.Model = value(options.Model)
	}
	if value(options.Thinking) != "" {
		in.Thinking = value(options.Thinking)
	}
	if value(options.Mode) != "" {
		in.Mode = value(options.Mode)
	}
	if in.Provider == "" {
		in.Provider = "codex"
	}
	if in.Mode == "" && providerKind == "codex" {
		in.Mode = "auto-review"
	}
	if in.Base == "" {
		return in, nil, errors.New("--base must name a Git revision")
	}
	return in, agentruntime.Paseo{}, nil
}

// dispatchServerURL is the Agency URL a dispatched worker gets with its
// credential. The advertised URL wins. A lead's dispatch uses the URL the admin
// started the lead with and ignores the requested one; a lead could otherwise
// send a worker's token to another server.
func (s *handler) dispatchServerURL(ctx context.Context, requested string) (string, error) {
	if s.agentServerURL != "" {
		return s.agentServerURL, nil
	}
	project, ok := leadProject(ctx)
	if !ok {
		return requested, nil
	}
	url, err := s.store.LeadServerURL(ctx, project, leadSessionID(ctx))
	if err != nil {
		return "", err
	}
	if url == "" {
		return "", fmt.Errorf("%w: this lead session has no recorded server URL; restart it with agency project lead start --replace", tickets.ErrConflict)
	}
	return url, nil
}

// dispatchInstructions is what the dispatched agent is told to do.
//
// claimed is the ticket as Claim returned it: already in the workflow's first
// stage, so its guidance holds that stage's prompts (the agent's standing
// prompt first).
func dispatchInstructions(claimed tickets.Ticket) (string, error) {
	var instructions bytes.Buffer
	// The instructions are for the dispatched agent, not for whoever started
	// the server: none of the server's environment applies.
	if err := ticketoutput.PrintTicketFor(&instructions, "markdown", "instructions", "", claimed, ticketoutput.Viewer{}); err != nil {
		return "", err
	}
	return instructions.String(), nil
}

func (s *handler) LaunchDispatch(ctx context.Context, r api.LaunchDispatchRequestObject) (api.LaunchDispatchResponseObject, error) {
	id, err := ticketID(r.Id)
	if err != nil {
		return nil, err
	}
	// The dispatch span outlives nothing: it covers the launch. Its context is
	// stored on the dispatch row for the reconciler.
	ctx, dspan := tracing.Start(ctx, "dispatch")
	dispatchStatus := "failed"
	var retErr error
	defer func() {
		dspan.SetAttributes(attribute.String("agency.dispatch.status", dispatchStatus))
		tracing.End(dspan, retErr)
	}()
	resp, err := func() (api.LaunchDispatchResponseObject, error) {
		options := *r.Body
		if _, ok := leadProject(ctx); ok {
			// A lead dispatches with the configured agent only: it cannot start a
			// worker with a costlier model or a more permissive mode.
			if value(options.Provider) != "" || value(options.Model) != "" || value(options.Thinking) != "" || value(options.Mode) != "" || value(options.Runtime) != "" {
				return nil, fmt.Errorf("%w: a project lead may set --base only; provider, model, thinking, mode and runtime come from the configuration", tickets.ErrInvalid)
			}
		}
		if options.ServerUrl, err = s.dispatchServerURL(ctx, options.ServerUrl); err != nil {
			return nil, err
		}
		ticket, err := s.store.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		if ticket.Project == "" || ticket.Stage != "backlog" || ticket.Agent != nil {
			return nil, fmt.Errorf("%w: dispatch requires an unclaimed backlog ticket with a project workflow", tickets.ErrInvalid)
		}
		config, err := s.store.Project(ctx, ticket.Project)
		if err != nil {
			return nil, err
		}
		if _, _, err = runtimeRequest(config, ticket.Workflow, options); err != nil {
			return nil, fmt.Errorf("%w: %v", tickets.ErrInvalid, err)
		}
		dispatch, err := s.store.BeginDispatchWithBase(ctx, id, options.Base)
		if err != nil {
			return nil, err
		}
		dspan.SetAttributes(attribute.String("agency.dispatch.id", dispatch.ID))
		// From here Agency finishes or fails the dispatch whether or not the client
		// stays: paseoTimeout bounds each Paseo operation. A dispatch left
		// unconfirmed is resolved by reconciliation.
		ctx = context.WithoutCancel(ctx)
		defer s.store.ReleaseDispatch(dispatch.ID)
		preparing := true
		defer func() {
			if preparing {
				cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = s.store.UpdateDispatch(cleanup, id, dispatch.ID, "failed", "dispatch preparation did not complete")
			}
		}()
		in, runtime, err := runtimeRequest(dispatch.Project, dispatch.Ticket.Workflow, options)
		if err != nil {
			return nil, err
		}
		in.DispatchID, in.TicketID, in.Project, in.Title, in.ServerURL = dispatch.ID, id, dispatch.Ticket.Project, dispatch.Ticket.Title, options.ServerUrl
		in.Token, err = tickets.AgentToken(in.Project, id, in.AgentName, dispatch.ID)
		if err != nil {
			return nil, dispatchFailure("issue agent credential: %v", err)
		}
		workspace, err := runtime.Prepare(ctx, in)
		if err != nil {
			return nil, dispatchFailure("prepare dispatch: %v (created workspace, if any: %s)", err, workspace.ID)
		}
		if err = s.store.RecordDispatchBase(ctx, id, dispatch.ID, workspace.Base.Commit); err != nil {
			return nil, err
		}
		if err = s.store.DispatchLaunching(ctx, id, dispatch.ID, workspace.HostID, workspace.ID); err != nil {
			return nil, err
		}
		preparing = false
		in.Prompt = "Agency is preparing your ticket assignment. Do not run commands or change files yet. End this turn and wait for Agency to send your assignment."
		agent, err := runtime.Launch(ctx, in, workspace)
		if err != nil {
			// Paseo may have created the agent. The dispatch stays reserved so that a
			// retry cannot launch a duplicate; Agency looks for the agent by its label.
			_ = s.store.UpdateDispatch(ctx, id, dispatch.ID, "unconfirmed", err.Error())
			dispatchStatus = "unconfirmed"
			return nil, dispatchFailure("launch outcome could not be confirmed: %v; dispatch %s remains reserved to prevent duplicates; Agency reconciles it with Paseo, or archive the ticket to abandon it (Paseo workspace %s)", err, dispatch.ID, workspace.ID)
		}
		claimCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		claimed, err := s.store.Claim(claimCtx, id, tickets.ClaimInput{Runtime: "paseo", HostID: workspace.HostID, WorkspaceID: workspace.ID, AgentID: agent.ID, DispatchID: dispatch.ID, AuthSessionID: dispatch.ID})
		if err != nil {
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer stopCancel()
			stopErr := runtime.Stop(stopCtx, agent.ID)
			_ = s.store.UpdateDispatch(ctx, id, dispatch.ID, "unconfirmed", "agent association was not confirmed: "+err.Error())
			dispatchStatus = "unconfirmed"
			return nil, dispatchFailure("agent %s launched but association was not confirmed: %v; stop result: %v; inspect dispatch %s before retrying", agent.ID, err, stopErr, dispatch.ID)
		}
		instructionsForAgent, err := dispatchInstructions(claimed)
		if err != nil {
			return nil, dispatchFailure("agent %s was assigned but its instructions could not be built: %v; inspect dispatch %s", agent.ID, err, dispatch.ID)
		}
		// Delivery runs several Paseo CLI commands and is not retried, so it gets its
		// own budget instead of what is left of the claim's.
		notifyCtx, notifyCancel := context.WithTimeout(ctx, 60*time.Second)
		defer notifyCancel()
		if err := (agentruntime.Paseo{}).Notify(notifyCtx, workspace.HostID, agent.ID, instructionsForAgent); err != nil {
			return nil, dispatchFailure("agent %s was assigned but its instructions could not be delivered: %v; inspect dispatch %s", agent.ID, err, dispatch.ID)
		}
		dispatchStatus = "launched"
		dspan.SetAttributes(tracing.PaseoAgent(workspace.HostID, workspace.ID, agent.ID)...)
		dspan.SetAttributes(attribute.String(tracing.KeyAgentName, in.AgentName))
		receipt := api.LaunchDispatchReceipt{TicketId: id, DispatchId: dispatch.ID, AgentRuntime: "paseo", Status: "launched", AgentId: agent.ID}
		receipt.Workspace.WorkspaceId, receipt.Workspace.Directory, receipt.Workspace.Branch, receipt.Workspace.HostId = workspace.ID, workspace.Directory, workspace.Branch, workspace.HostID
		receipt.Base.Requested, receipt.Base.Ref, receipt.Base.Commit, receipt.Base.Warning = options.Base, workspace.Base.Ref, workspace.Base.Commit, workspace.Base.Warning
		return api.LaunchDispatch200JSONResponse(receipt), nil
	}()
	retErr = err
	return resp, err
}
