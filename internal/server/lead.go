package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"time"

	"awf/internal/agentruntime"
	"awf/internal/api"
	"awf/internal/apimapping"
	"awf/internal/tickets"
	"awf/internal/workflow"
)

func (s *handler) GetLead(ctx context.Context, r api.GetLeadRequestObject) (api.GetLeadResponseObject, error) {
	v, err := s.store.Lead(ctx, r.Project)
	if err != nil {
		return nil, err
	}
	return api.GetLead200JSONResponse(apimapping.ToLeadState(v)), nil
}

func (s *handler) StopLead(ctx context.Context, r api.StopLeadRequestObject) (api.StopLeadResponseObject, error) {
	v, err := s.store.StopLead(ctx, r.Project, actorSubject(ctx))
	if err != nil {
		return nil, err
	}
	stopLeadAgent(v)
	return api.StopLead200JSONResponse(apimapping.ToLeadSession(v)), nil
}

func actorSubject(ctx context.Context) string {
	if p, ok := ctx.Value(principalKey{}).(principal); ok {
		return p.claims.Subject
	}
	return ""
}

// stopLeadAgent stops an ended lead's Paseo agent. The workspace is the
// project's main directory, shared with the admin, and is never archived. The
// session is already ended, so the agent's credential is dead; a failure here
// leaves an idle agent that the admin can stop in Paseo.
func stopLeadAgent(l tickets.LeadSession) {
	if l.Runtime != "paseo" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), leadStopTimeout)
	defer cancel()
	p := agentruntime.Paseo{}
	agentID := l.AgentID
	if agentID == "" && l.HostID != "" {
		// A launch whose outcome was never confirmed: find it by its label.
		id, err := p.FindLeadAgent(ctx, l.HostID, l.ID)
		if err != nil {
			slog.Warn("find lead agent to stop", "session", l.ID, "error", err)
			return
		}
		agentID = id
	}
	if agentID == "" {
		return
	}
	if err := p.Stop(ctx, agentID); err != nil {
		slog.Warn("stop lead agent", "session", l.ID, "agent", agentID, "error", err)
	}
}

// leadRequest turns the lead's agent definition into a launch request. The
// lead's provider, model, thinking and mode come from the configuration only.
func leadRequest(config workflow.Config, session tickets.LeadSession, serverURL string) (agentruntime.LeadRequest, error) {
	rt := config.Spec.AgentRuntime
	if rt == nil || rt.Paseo == nil {
		return agentruntime.LeadRequest{}, errors.New("configure spec.agentRuntime (type paseo) before starting the lead")
	}
	if rt.Paseo.Host != "" {
		return agentruntime.LeadRequest{}, errors.New("a lead on a remote Paseo host is not supported yet; use a project on the local Paseo daemon")
	}
	if config.Spec.Lead == nil {
		return agentruntime.LeadRequest{}, errors.New("the project has no spec.lead")
	}
	a, ok := config.Agent(config.Spec.Lead.Agent)
	if !ok {
		return agentruntime.LeadRequest{}, fmt.Errorf("lead agent %q is not configured", config.Spec.Lead.Agent)
	}
	settings := a.Provider.Settings()
	in := agentruntime.LeadRequest{Project: config.Metadata.Project, ProjectKey: config.PaseoProjectKey(), AgentName: a.Name, SessionID: session.ID, ServerURL: serverURL,
		Provider: a.Provider.PaseoName(), Model: settings.Model, Thinking: settings.Thinking, Mode: settings.Mode}
	if in.Provider == "" {
		in.Provider = "codex"
	}
	if in.Mode == "" && a.Provider.Kind == "codex" {
		in.Mode = "auto-review"
	}
	return in, nil
}

// leadStopTimeout bounds stopping an ended lead's Paseo agent.
const leadStopTimeout = 60 * time.Second

// leadStartBudget bounds how long starting a lead may take to respond.
const leadStartBudget = 10 * time.Minute

func (s *handler) StartLead(ctx context.Context, r api.StartLeadRequestObject) (api.StartLeadResponseObject, error) {
	project := r.Project
	serverURL := r.Body.ServerUrl
	if s.agentServerURL != "" {
		serverURL = s.agentServerURL
	}
	replace := r.Body.Replace != nil && *r.Body.Replace
	config, err := s.store.Project(ctx, project)
	if err != nil {
		return nil, err
	}
	if _, err := leadRequest(config, tickets.LeadSession{}, serverURL); err != nil {
		return nil, fmt.Errorf("%w: %v", tickets.ErrInvalid, err)
	}
	if _, err := exec.LookPath("paseo"); err != nil {
		return nil, dispatchFailure("Paseo CLI is required to start the lead: %v", err)
	}
	reservation, err := s.store.ReserveLead(ctx, project, actorSubject(ctx), serverURL, replace)
	if err != nil {
		return nil, err
	}
	session := reservation.Session
	if reservation.Replaced != nil {
		stopLeadAgent(*reservation.Replaced)
	}
	preparing := true
	defer func() {
		if preparing {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = s.store.FailLead(cleanup, session.ID, "lead preparation did not complete")
		}
	}()
	in, err := leadRequest(reservation.Project, session, serverURL)
	if err != nil {
		return nil, err
	}
	if in.Token, err = tickets.LeadToken(project, in.AgentName, session.ID); err != nil {
		return nil, dispatchFailure("issue lead credential: %v", err)
	}
	instructions := tickets.LeadInstructions(reservation.Project, serverURL)
	runtime := agentruntime.Paseo{}
	workspace, err := runtime.PrepareLead(ctx, in)
	if err != nil {
		return nil, dispatchFailure("prepare lead: %v (created workspace, if any: %s)", err, workspace.ID)
	}
	if err := s.store.MarkLeadLaunching(ctx, session.ID, workspace.HostID, workspace.ID); err != nil {
		return nil, err
	}
	preparing = false
	in.Prompt = "AWF is preparing your assignment as the project lead. Do not run commands or change files yet. End this turn and wait for AWF to send your instructions."
	agent, err := runtime.LaunchLead(ctx, in, workspace)
	if err != nil {
		return nil, dispatchFailure("lead launch outcome could not be confirmed: %v; lead session %s remains reserved to prevent duplicates; inspect Paseo workspace %s, then start again with --replace", err, session.ID, workspace.ID)
	}
	activateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.store.ActivateLead(activateCtx, session.ID, workspace.HostID, workspace.ID, agent.ID); err != nil {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer stopCancel()
		stopErr := runtime.Stop(stopCtx, agent.ID)
		return nil, dispatchFailure("agent %s launched but the lead session was not activated: %v; stop result: %v", agent.ID, err, stopErr)
	}
	notifyCtx, notifyCancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
	defer notifyCancel()
	if err := runtime.NotifyLeadWithCLI(notifyCtx, workspace.HostID, agent.ID, serverURL, instructions); err != nil {
		return nil, dispatchFailure("lead agent %s is active but its instructions could not be delivered: %v; start again with --replace", agent.ID, err)
	}
	receipt := api.LeadReceipt{Project: project, SessionId: session.ID, AgentRuntime: "paseo", Status: "active", AgentId: agent.ID}
	receipt.Workspace.WorkspaceId, receipt.Workspace.Directory, receipt.Workspace.HostId = workspace.ID, workspace.Directory, workspace.HostID
	return api.StartLead200JSONResponse(receipt), nil
}
