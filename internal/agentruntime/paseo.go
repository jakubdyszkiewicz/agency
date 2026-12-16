package agentruntime

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	paseo "github.com/jakubdyszkiewicz/paseo-go-sdk"

	"agency/internal/tracing"

	"github.com/jakubdyszkiewicz/paseo-go-sdk/protocol"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Paseo runs agents on a Paseo daemon, which it reaches over the daemon's
// WebSocket protocol at AGENCY_SERVER_PASEO_HOST with AGENCY_SERVER_PASEO_PASSWORD.
// The ambient PASEO_HOST and PASEO_PASSWORD of an agent session never apply.
type Paseo struct{}

// paseoTimeout bounds one runtime operation, as the CLI calls it replaced did.
// It is a variable so tests can shorten it.
var paseoTimeout = 60 * time.Second

func paseoHost() string {
	if host := os.Getenv("AGENCY_SERVER_PASEO_HOST"); host != "" {
		return host
	}
	return paseo.DefaultEndpoint
}

// withPaseo runs fn on a fresh daemon connection, bounded by paseoTimeout.
// A connection costs a round trip, so operations do not share one and
// survive daemon restarts.
func withPaseo(ctx context.Context, fn func(context.Context, *paseo.Client) error) error {
	return withPaseoFor(ctx, paseoTimeout, fn)
}

// withPaseoFor is withPaseo with another budget for the whole operation.
func withPaseoFor(ctx context.Context, budget time.Duration, fn func(context.Context, *paseo.Client) error) error {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	c, err := dialPaseo(ctx)
	if err != nil {
		traceConnectFailure(ctx, err)
		return err
	}
	defer c.Close()
	tracePaseoIDs(ctx, c.ServerID(), "", "")
	return fn(ctx, c)
}

// dialPaseo connects to the daemon within paseoTimeout. The connection itself
// outlives that budget, so callers bound each later operation.
func dialPaseo(ctx context.Context) (*paseo.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, paseoTimeout)
	defer cancel()
	c, err := paseo.Dial(ctx, paseo.Options{Endpoint: paseoHost(), Password: os.Getenv("AGENCY_SERVER_PASEO_PASSWORD"), ClientID: "agency-server"})
	if err != nil {
		var rejected *paseo.HelloRejectedError
		if errors.As(err, &rejected) {
			return nil, fmt.Errorf("Paseo authentication rejected: %s (set AGENCY_SERVER_PASEO_PASSWORD if required)", rejected.Reason)
		}
		return nil, fmt.Errorf("connect to Paseo: %w", err)
	}
	if c.ServerID() == "" {
		c.Close()
		return nil, errors.New("Paseo did not return a stable host ID")
	}
	return c, nil
}

// paseoWorkspace is a workspace as Agency uses it.
type paseoWorkspace struct {
	ID, Directory string
	Local         bool // in the project's checkout rather than a worktree
	Background    bool
}

func toWorkspace(w protocol.WorkspaceDescriptorPayload) paseoWorkspace {
	return paseoWorkspace{
		ID: w.Id, Directory: paseo.Value(w.WorkspaceDirectory),
		Local:      w.WorkspaceKind != protocol.WorkspaceDescriptorPayloadWorkspaceKindWorktree,
		Background: paseo.Value(w.Background),
	}
}

func listWorkspaces(ctx context.Context, c *paseo.Client, filter paseo.WorkspaceFilter) ([]paseoWorkspace, error) {
	list, err := c.ListWorkspaces(ctx, filter)
	if err != nil {
		return nil, err
	}
	out := make([]paseoWorkspace, 0, len(list))
	for _, w := range list {
		out = append(out, toWorkspace(w))
	}
	return out, nil
}

func findWorkspace(workspaces []paseoWorkspace, id string) (paseoWorkspace, bool) {
	for _, w := range workspaces {
		if w.ID == id {
			return w, true
		}
	}
	return paseoWorkspace{}, false
}

// ArchiveWorkspace targets the saved workspace ID even when its agent is already
// archived or missing. The active list includes background workspaces.
func (Paseo) ArchiveWorkspace(ctx context.Context, hostID, workspaceID string) (string, *LeftBehind, error) {
	if workspaceID == "" {
		return "not_linked", nil, nil
	}
	status := ""
	var kept *LeftBehind
	err := withPaseoSpan(ctx, "paseo.workspace.archive", tracing.PaseoAgent(hostID, workspaceID, ""), func(ctx context.Context, c *paseo.Client) error {
		if c.ServerID() != hostID {
			return errors.New("the linked workspace is not on the local Paseo host")
		}
		workspaces, err := listWorkspaces(ctx, c, paseo.WorkspaceFilter{IncludeBackground: true})
		if err != nil {
			return err
		}
		if _, ok := findWorkspace(workspaces, workspaceID); !ok {
			status = "not_active"
			return nil
		}
		if kept, err = archiveWorkspace(ctx, c, workspaceID); err != nil {
			var rpc *paseo.RPCError
			if errors.As(err, &rpc) && strings.HasPrefix(rpc.Message, "Workspace not found:") {
				status = "not_active"
				return nil
			}
			return err
		}
		status = "archived"
		return nil
	})
	return status, kept, err
}

// LeftBehind is a directory that Paseo kept when it archived a workspace, for
// example a worktree with uncommitted changes.
type LeftBehind struct {
	Path   string
	Reason string
}

// archiveWorkspace archives a workspace without Force, so Paseo keeps a
// worktree with uncommitted changes, and reports the directory it kept. The
// SDK's ArchiveWorkspace discards that part of the response.
func archiveWorkspace(ctx context.Context, c *paseo.Client, workspaceID string) (*LeftBehind, error) {
	req := protocol.ArchiveWorkspaceRequest{Type: protocol.ArchiveWorkspaceRequestTypeArchiveWorkspaceRequest, RequestId: "agency-" + rand.Text(), WorkspaceId: workspaceID}
	var resp protocol.ArchiveWorkspaceResponseMessage
	if err := c.Call(ctx, req.RequestId, req, string(protocol.ArchiveWorkspaceResponseMessageTypeArchiveWorkspaceResponse), &resp); err != nil {
		return nil, err
	}
	if e := resp.Payload.Error; e != nil && *e != "" {
		return nil, &paseo.RPCError{RequestType: string(req.Type), Message: *e}
	}
	if d := resp.Payload.DirectoryLeftBehind; d != nil {
		trace.SpanFromContext(ctx).SetAttributes(attribute.String("agency.paseo.workspace.directory_left_behind", d.Path), attribute.String("agency.paseo.workspace.directory_left_behind.reason", d.Reason))
		return &LeftBehind{Path: d.Path, Reason: d.Reason}, nil
	}
	return nil, nil
}

// Notify sends a message to an agent's session. Messages use plain agency
// commands: the session has AGENCY_SERVER and AGENCY_TOKEN from its launch
// environment, which Paseo 0.15+ re-applies when it resumes the agent, and
// Paseo itself sets PASEO_AGENT_ID.
func (Paseo) Notify(ctx context.Context, hostID, agentID, message string) error {
	return withPaseoSpan(ctx, "paseo.agent.message", append(tracing.PaseoAgent(hostID, "", agentID), attribute.String("agency.paseo.message.behavior", "steer")), func(ctx context.Context, c *paseo.Client) error {
		if c.ServerID() != hostID {
			return errors.New("the assigned agent is not on the local Paseo host")
		}
		agent, err := c.FetchAgent(ctx, agentID)
		if err != nil && !errors.Is(err, paseo.ErrNotFound) {
			return err
		}
		if agent == nil || agent.ArchivedAt != nil {
			return errors.New("the assigned Paseo agent is unavailable or archived")
		}
		return c.SendAgentMessage(ctx, agentID, message, protocol.AgentActiveTurnBehaviorSteer)
	})
}

func (Paseo) Prepare(ctx context.Context, in Request) (Workspace, error) {
	if len(in.DispatchID) < 8 {
		return Workspace{}, errors.New("dispatch ID is missing or invalid")
	}
	var w Workspace
	err := withPaseoSpanFor(ctx, "paseo.workspace.create", nil, prepareTimeout(), func(ctx context.Context, c *paseo.Client) error {
		project, err := findProject(ctx, c, in.ProjectKey)
		if err != nil {
			return err
		}
		branch := fmt.Sprintf("agency/%s-%d-%s", in.Project, in.TicketID, strings.ToLower(in.DispatchID[:8]))
		checkoutID, _, err := projectWorkspace(ctx, c, project, "Agency: "+project.Key)
		if err != nil {
			return err
		}
		base, err := resolveBase(ctx, c, checkoutID, project.Path, in.Base)
		if err != nil {
			return err
		}
		paseoRef := base.FullRef
		if paseoRef == "" {
			paseoRef = base.Ref
		}
		created, err := c.CreateWorkspace(ctx, protocol.WorkspaceCreateRequest{
			Title:      paseo.Ptr(fmt.Sprintf("Agency #%d: %s", in.TicketID, in.Title)),
			Background: paseo.Ptr(false),
			Source:     paseo.WorktreeSource(project.Path, project.ID, paseoRef, branch),
		})
		if err != nil {
			return err
		}
		w = Workspace{ID: created.Id, Directory: paseo.Value(created.WorkspaceDirectory), Branch: branch, HostID: c.ServerID(), Base: base}
		tracePaseoIDs(ctx, w.HostID, w.ID, "")
		if w.ID == "" || !filepath.IsAbs(w.Directory) {
			return errors.New("Paseo returned an incomplete workspace; inspect the created workspace before retrying")
		}
		return nil
	})
	return w, err
}

func (Paseo) Launch(ctx context.Context, in Request, w Workspace) (Agent, error) {
	labels := map[string]string{
		"agency-ticket": strconv.FormatInt(in.TicketID, 10), "agency-project": in.Project, "agency-dispatch": in.DispatchID, "agency-server": in.ServerURL,
	}
	if in.AgentName != "" {
		labels["agency-agent"] = in.AgentName
	}
	if in.HandoffID != "" {
		labels["agency-handoff"] = in.HandoffID
	}
	env := map[string]string{
		"AGENCY_SERVER": in.ServerURL, "AGENCY_PASEO_HOST_ID": w.HostID, "AGENCY_PASEO_WORKSPACE_ID": w.ID, "AGENCY_DISPATCH_ID": in.DispatchID,
	}
	if in.Token != "" {
		env["AGENCY_TOKEN"] = in.Token
	}
	return launch(ctx, launchSpec{
		workspace: w, title: fmt.Sprintf("Agency #%d: %s", in.TicketID, in.Title), prompt: in.Prompt, env: env, labels: labels,
		provider: in.Provider, model: in.Model, thinking: in.Thinking, mode: in.Mode,
	})
}

// launchSpec is an agent to start in a workspace.
type launchSpec struct {
	workspace                       Workspace
	title, prompt                   string
	env, labels                     map[string]string
	provider, model, thinking, mode string
}

// launch starts an agent without waiting for its turn. An agent starts in its
// workspace's directory, looked up when the caller does not know it.
func launch(ctx context.Context, s launchSpec) (Agent, error) {
	var a Agent
	err := withPaseoSpan(ctx, "paseo.agent.create", tracing.PaseoAgent(s.workspace.HostID, s.workspace.ID, ""), func(ctx context.Context, c *paseo.Client) error {
		if s.workspace.HostID != "" && c.ServerID() != s.workspace.HostID {
			return errors.New("the workspace is on another Paseo host")
		}
		dir := s.workspace.Directory
		if dir == "" {
			workspaces, err := listWorkspaces(ctx, c, paseo.WorkspaceFilter{Query: s.workspace.ID, IncludeBackground: true})
			if err != nil {
				return err
			}
			w, ok := findWorkspace(workspaces, s.workspace.ID)
			if !ok || w.Directory == "" {
				return fmt.Errorf("Paseo workspace %s is not available", s.workspace.ID)
			}
			dir = w.Directory
		}
		var req protocol.AgentCreateRequest
		req.Config.Provider, req.Config.Cwd, req.Config.Title = s.provider, dir, paseo.Ptr(s.title)
		if s.model != "" {
			req.Config.Model = paseo.Ptr(s.model)
		}
		if s.thinking != "" {
			req.Config.ThinkingOptionId = paseo.Ptr(s.thinking)
		}
		if s.mode != "" {
			req.Config.ModeId = paseo.Ptr(s.mode)
		}
		req.WorkspaceId = paseo.Ptr(s.workspace.ID)
		req.Env, req.Labels = paseo.Ptr(s.env), paseo.Ptr(s.labels)
		req.InitialPrompt = paseo.Ptr(s.prompt)
		agent, err := c.CreateAgent(ctx, req)
		if err != nil {
			return err
		}
		a.ID = agent.Id
		tracePaseoIDs(ctx, c.ServerID(), s.workspace.ID, a.ID)
		return nil
	})
	if err == nil && a.ID == "" {
		err = errors.New("Paseo did not return an agent ID")
	}
	return a, err
}

// Stop cancels the agent's running turn.
func (Paseo) Stop(ctx context.Context, id string) error {
	return withPaseoSpan(ctx, "paseo.agent.cancel", tracing.PaseoAgent("", "", id), func(ctx context.Context, c *paseo.Client) error { return c.CancelAgent(ctx, id) })
}

// findLabeled returns the one active agent with the label, or "" when none
// has it.
func findLabeled(ctx context.Context, hostID, key, value, otherHost, duplicate string) (string, error) {
	var id string
	err := withPaseoSpan(ctx, "paseo.agent.list", tracing.PaseoAgent(hostID, "", ""), func(ctx context.Context, c *paseo.Client) error {
		if c.ServerID() != hostID {
			return errors.New(otherHost)
		}
		agents, err := c.ListAgents(ctx, paseo.AgentFilter{Labels: map[string]string{key: value}})
		if err != nil {
			return err
		}
		if len(agents) > 1 {
			return errors.New(duplicate)
		}
		if len(agents) == 1 {
			id = agents[0].Id
		}
		return nil
	})
	return id, err
}

// FindHandoffAgent reconciles a create whose response was lost. Labels are scoped
// to the durable handoff ID; no session-status/idle check is involved.
func (Paseo) FindHandoffAgent(ctx context.Context, hostID, handoffID string) (string, error) {
	return findLabeled(ctx, hostID, "agency-handoff", handoffID, "handoff workspace is on another Paseo host",
		"multiple Paseo sessions match the handoff; resolve the duplicate before retrying")
}

func (p Paseo) CreateHandoffAgent(ctx context.Context, in Request, hostID, workspaceID string) (string, error) {
	if hostID == "" {
		return "", errors.New("handoff workspace is on another Paseo host")
	}
	if workspaceID == "" {
		return "", errors.New("handoff requires a workspace ID")
	}
	in.Prompt = "Agency is preparing a ticket handoff for you. Do not claim a ticket, run commands, or change files yet. End this turn. Agency will send your assignment after recording ownership."
	if in.Mode == "" && in.Provider == "codex" {
		in.Mode = "auto-review"
	}
	in.Title = in.AgentName + ": " + in.Title
	a, err := p.Launch(ctx, in, Workspace{ID: workspaceID, HostID: hostID})
	return a.ID, err
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
