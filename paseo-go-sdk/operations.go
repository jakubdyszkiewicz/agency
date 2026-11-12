package paseo

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/jakubdyszkiewicz/paseo-go-sdk/protocol"
)

// ErrNotFound reports that the daemon has no agent with the requested ID.
var ErrNotFound = errors.New("paseo: not found")

// ParentAgentIDLabel is the agent label that names the agent which started
// it, as `paseo inspect` reports in ParentAgentId.
const ParentAgentIDLabel = "paseo.parent-agent-id"

// pageLimit matches the page size the paseo CLI requests.
const pageLimit = 200

// Alloc points *p at a new zero value and returns it. It fills the optional
// nested structs of generated request types, which have no type names:
//
//	Alloc(&req.Filter).Labels = &labels
func Alloc[T any](p **T) *T {
	*p = new(T)
	return *p
}

// Ptr returns a pointer to v, for optional fields of generated types.
func Ptr[T any](v T) *T { return &v }

// Value returns *p, or the zero value when p is nil.
func Value[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

// Projects

// ListProjects lists the projects registered with the daemon.
func (c *Client) ListProjects(ctx context.Context) ([]protocol.WorkspaceProjectDescriptorPayload, error) {
	req := protocol.ProjectListRequestMessage{Type: protocol.ProjectListRequestMessageTypeProjectListRequest, RequestId: newRequestID()}
	var resp protocol.ProjectListResponseMessage
	if err := c.Call(ctx, req.RequestId, req, string(protocol.ProjectListResponseMessageTypeProjectListResponse), &resp); err != nil {
		return nil, err
	}
	return resp.Payload.Projects, nil
}

// AddProject registers the repository or directory at cwd, a path on the
// daemon's host.
func (c *Client) AddProject(ctx context.Context, cwd string) (*protocol.WorkspaceProjectDescriptorPayload, error) {
	req := protocol.ProjectAddRequest{Type: protocol.ProjectAddRequestTypeProjectAddRequest, RequestId: newRequestID(), Cwd: cwd}
	var resp protocol.ProjectAddResponse
	if err := c.Call(ctx, req.RequestId, req, string(protocol.ProjectAddResponseTypeProjectAddResponse), &resp); err != nil {
		return nil, err
	}
	if err := responseError(string(req.Type), resp.Payload.Error); err != nil {
		return nil, err
	}
	if resp.Payload.Project == nil {
		return nil, errors.New("paseo: project.add returned no project")
	}
	return resp.Payload.Project, nil
}

// RemoveProject unregisters a project.
func (c *Client) RemoveProject(ctx context.Context, projectID string) error {
	req := protocol.ProjectRemoveRequest{Type: protocol.ProjectRemoveRequestTypeProjectRemoveRequest, RequestId: newRequestID(), ProjectId: projectID}
	var resp protocol.ProjectRemoveResponse
	if err := c.Call(ctx, req.RequestId, req, string(protocol.ProjectRemoveResponseTypeProjectRemoveResponse), &resp); err != nil {
		return err
	}
	if err := responseError(string(req.Type), resp.Payload.Error); err != nil {
		return err
	}
	if !resp.Payload.Accepted {
		return &RPCError{RequestType: string(req.Type), Message: "the daemon did not accept the removal"}
	}
	return nil
}

// Workspaces

// WorkspaceFilter selects workspaces for ListWorkspaces.
type WorkspaceFilter struct {
	// IncludeBackground also returns background workspaces.
	IncludeBackground bool
	// Query matches workspace IDs, titles and paths, as the daemon defines it.
	Query string
	// ProjectID limits the result to one project.
	ProjectID string
}

// ListWorkspaces returns every workspace that matches filter, following pages.
func (c *Client) ListWorkspaces(ctx context.Context, filter WorkspaceFilter) ([]protocol.WorkspaceDescriptorPayload, error) {
	var all []protocol.WorkspaceDescriptorPayload
	var cursor *string
	for {
		req := protocol.FetchWorkspacesRequestMessage{Type: protocol.FetchWorkspacesRequestMessageTypeFetchWorkspacesRequest, RequestId: newRequestID()}
		if filter.IncludeBackground || filter.Query != "" || filter.ProjectID != "" {
			f := Alloc(&req.Filter)
			if filter.IncludeBackground {
				f.IncludeBackground = Ptr(true)
			}
			if filter.Query != "" {
				f.Query = Ptr(filter.Query)
			}
			if filter.ProjectID != "" {
				f.ProjectId = Ptr(filter.ProjectID)
			}
		}
		page := Alloc(&req.Page)
		page.Limit, page.Cursor = pageLimit, cursor
		var resp protocol.FetchWorkspacesResponseMessage
		if err := c.Call(ctx, req.RequestId, req, string(protocol.FetchWorkspacesResponseMessageTypeFetchWorkspacesResponse), &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.Payload.Entries...)
		if !resp.Payload.PageInfo.HasMore || resp.Payload.PageInfo.NextCursor == nil {
			return all, nil
		}
		cursor = resp.Payload.PageInfo.NextCursor
	}
}

// DirectorySource places a new workspace in an existing directory, such as a
// project's checkout.
func DirectorySource(path, projectID string) protocol.WorkspaceCreateRequest_Source {
	var source protocol.WorkspaceCreateRequest_Source
	v := protocol.WorkspaceCreateRequestSource0{Kind: protocol.WorkspaceCreateRequestSource0KindDirectory, Path: path}
	if projectID != "" {
		v.ProjectId = Ptr(projectID)
	}
	_ = source.FromWorkspaceCreateRequestSource0(v)
	return source
}

// WorktreeSource places a new workspace in a Git worktree of the repository
// at cwd, on newBranch created from baseBranch.
func WorktreeSource(cwd, projectID, baseBranch, newBranch string) protocol.WorkspaceCreateRequest_Source {
	var source protocol.WorkspaceCreateRequest_Source
	v := protocol.WorkspaceCreateRequestSource1{
		Kind:   protocol.WorkspaceCreateRequestSource1KindWorktree,
		Action: Ptr(protocol.WorkspaceCreateRequestSource1ActionBranchOff),
		Cwd:    Ptr(cwd), BaseBranch: Ptr(baseBranch), BranchName: Ptr(newBranch),
	}
	if projectID != "" {
		v.ProjectId = Ptr(projectID)
	}
	_ = source.FromWorkspaceCreateRequestSource1(v)
	return source
}

// CreateWorkspace creates a workspace and waits until the daemon has finished
// preparing it. Type and RequestId are filled in; an empty IdempotencyKey gets
// a random one, so pass a stable key to make retries safe.
func (c *Client) CreateWorkspace(ctx context.Context, req protocol.WorkspaceCreateRequest) (*protocol.WorkspaceDescriptorPayload, error) {
	req.Type, req.RequestId = protocol.WorkspaceCreateRequestTypeWorkspaceCreateRequest, newRequestID()
	if req.IdempotencyKey == nil {
		req.IdempotencyKey = Ptr(rand.Text())
	}
	if req.Subscribe == nil {
		// Like the CLI: the response follows the creation's completion.
		req.Subscribe = Ptr(true)
	}
	var resp protocol.WorkspaceCreateResponse
	if err := c.Call(ctx, req.RequestId, req, string(protocol.WorkspaceCreateResponseTypeWorkspaceCreateResponse), &resp); err != nil {
		return nil, err
	}
	if err := responseError(string(req.Type), resp.Payload.Error); err != nil {
		return nil, err
	}
	if resp.Payload.Workspace == nil {
		return nil, errors.New("paseo: workspace.create returned no workspace")
	}
	return resp.Payload.Workspace, nil
}

// ArchiveWorkspace archives a workspace and stops its agents.
func (c *Client) ArchiveWorkspace(ctx context.Context, workspaceID string) error {
	req := protocol.ArchiveWorkspaceRequest{Type: protocol.ArchiveWorkspaceRequestTypeArchiveWorkspaceRequest, RequestId: newRequestID(), WorkspaceId: workspaceID}
	var resp protocol.ArchiveWorkspaceResponseMessage
	if err := c.Call(ctx, req.RequestId, req, string(protocol.ArchiveWorkspaceResponseMessageTypeArchiveWorkspaceResponse), &resp); err != nil {
		return err
	}
	return responseError(string(req.Type), resp.Payload.Error)
}

// Agents

// FetchAgent returns an agent, including an archived one, or ErrNotFound.
func (c *Client) FetchAgent(ctx context.Context, agentID string) (*protocol.AgentSnapshotPayload, error) {
	req := protocol.FetchAgentRequestMessage{Type: protocol.FetchAgentRequestMessageTypeFetchAgentRequest, RequestId: newRequestID(), AgentId: agentID}
	var resp protocol.FetchAgentResponseMessage
	if err := c.Call(ctx, req.RequestId, req, string(protocol.FetchAgentResponseMessageTypeFetchAgentResponse), &resp); err != nil {
		return nil, err
	}
	if err := responseError(string(req.Type), resp.Payload.Error); err != nil {
		return nil, err
	}
	if resp.Payload.Agent == nil || resp.Payload.Agent.Id != agentID {
		return nil, fmt.Errorf("agent %s: %w", agentID, ErrNotFound)
	}
	return resp.Payload.Agent, nil
}

// AgentFilter selects agents for ListAgents.
type AgentFilter struct {
	// Labels must all match.
	Labels map[string]string
	// IncludeArchived also returns archived agents.
	IncludeArchived bool
	// IncludeBackground also returns agents of background workspaces.
	IncludeBackground bool
}

// ListAgents returns every agent that matches filter, newest first,
// following pages.
func (c *Client) ListAgents(ctx context.Context, filter AgentFilter) ([]protocol.AgentSnapshotPayload, error) {
	var all []protocol.AgentSnapshotPayload
	var cursor *string
	for {
		req := protocol.FetchAgentsRequestMessage{Type: protocol.FetchAgentsRequestMessageTypeFetchAgentsRequest, RequestId: newRequestID()}
		if len(filter.Labels) > 0 || filter.IncludeArchived || filter.IncludeBackground {
			f := Alloc(&req.Filter)
			if len(filter.Labels) > 0 {
				f.Labels = Ptr(filter.Labels)
			}
			if filter.IncludeArchived {
				f.IncludeArchived = Ptr(true)
			}
			if filter.IncludeBackground {
				f.IncludeBackground = Ptr(true)
			}
		}
		sort := Alloc(&req.Sort)
		*sort = append(*sort, struct {
			Direction protocol.FetchAgentsRequestMessageSortDirection `json:"direction"`
			Key       protocol.FetchAgentsRequestMessageSortKey       `json:"key"`
		}{Direction: protocol.FetchAgentsRequestMessageSortDirectionDesc, Key: protocol.FetchAgentsRequestMessageSortKeyCreatedAt})
		page := Alloc(&req.Page)
		page.Limit, page.Cursor = pageLimit, cursor
		var resp protocol.FetchAgentsResponseMessage
		if err := c.Call(ctx, req.RequestId, req, string(protocol.FetchAgentsResponseMessageTypeFetchAgentsResponse), &resp); err != nil {
			return nil, err
		}
		for _, entry := range resp.Payload.Entries {
			all = append(all, entry.Agent)
		}
		if !resp.Payload.PageInfo.HasMore || resp.Payload.PageInfo.NextCursor == nil {
			return all, nil
		}
		cursor = resp.Payload.PageInfo.NextCursor
	}
}

// CreateAgent starts an agent and waits until the daemon has created it and
// handed it any initial prompt; it does not wait for the agent's turn. Type
// and RequestId are filled in; an empty IdempotencyKey gets a random one, so
// pass a stable key to make retries safe.
func (c *Client) CreateAgent(ctx context.Context, req protocol.AgentCreateRequest) (*protocol.AgentSnapshotPayload, error) {
	req.Type, req.RequestId = protocol.AgentCreateRequestTypeAgentCreateRequest, newRequestID()
	if req.IdempotencyKey == nil {
		req.IdempotencyKey = Ptr(rand.Text())
	}
	if req.Subscribe == nil {
		req.Subscribe = Ptr(true)
	}
	var resp protocol.AgentCreateResponse
	if err := c.Call(ctx, req.RequestId, req, string(protocol.AgentCreateResponseTypeAgentCreateResponse), &resp); err != nil {
		return nil, err
	}
	if err := responseError(string(req.Type), resp.Payload.Error); err != nil {
		return nil, err
	}
	if resp.Payload.Agent == nil || resp.Payload.Agent.Id == "" {
		return nil, errors.New("paseo: agent.create returned no agent")
	}
	return resp.Payload.Agent, nil
}

// SendAgentMessage sends text to an agent. behavior says what happens when the
// agent is in a turn: steer it or interrupt it.
func (c *Client) SendAgentMessage(ctx context.Context, agentID, text string, behavior protocol.SendAgentMessageRequestActiveTurnBehavior) error {
	req := protocol.SendAgentMessageRequest{
		Type: protocol.SendAgentMessageRequestTypeSendAgentMessageRequest, RequestId: newRequestID(),
		AgentId: agentID, Text: text, MessageId: Ptr(rand.Text()),
	}
	if behavior != "" {
		req.ActiveTurnBehavior = Ptr(behavior)
	}
	var resp protocol.SendAgentMessageResponseMessage
	if err := c.Call(ctx, req.RequestId, req, string(protocol.SendAgentMessageResponseMessageTypeSendAgentMessageResponse), &resp); err != nil {
		return err
	}
	if err := responseError(string(req.Type), resp.Payload.Error); err != nil {
		return err
	}
	if !resp.Payload.Accepted {
		return &RPCError{RequestType: string(req.Type), Message: "the agent did not accept the message"}
	}
	return nil
}

// CancelAgent cancels the agent's running turn, if it has one.
func (c *Client) CancelAgent(ctx context.Context, agentID string) error {
	req := protocol.CancelAgentRequestMessage{Type: protocol.CancelAgentRequestMessageTypeCancelAgentRequest, RequestId: Ptr(newRequestID()), AgentId: agentID}
	var resp protocol.CancelAgentResponseMessage
	if err := c.Call(ctx, *req.RequestId, req, string(protocol.CancelAgentResponseMessageTypeCancelAgentResponse), &resp); err != nil {
		return err
	}
	return responseError(string(req.Type), resp.Payload.Error)
}

// ArchiveAgent archives an agent, stopping it first if it runs.
func (c *Client) ArchiveAgent(ctx context.Context, agentID string) error {
	req := protocol.ArchiveAgentRequestMessage{Type: protocol.ArchiveAgentRequestMessageTypeArchiveAgentRequest, RequestId: newRequestID(), AgentId: agentID}
	return c.Call(ctx, req.RequestId, req, string(protocol.AgentArchivedMessageTypeAgentArchived), nil)
}

// FetchAgentTimeline returns part of an agent's timeline. Type and RequestId
// are filled in.
func (c *Client) FetchAgentTimeline(ctx context.Context, req protocol.FetchAgentTimelineRequestMessage) (*protocol.FetchAgentTimelineResponseMessage, error) {
	req.Type, req.RequestId = protocol.FetchAgentTimelineRequestMessageTypeFetchAgentTimelineRequest, newRequestID()
	var resp protocol.FetchAgentTimelineResponseMessage
	if err := c.Call(ctx, req.RequestId, req, string(protocol.FetchAgentTimelineResponseMessageTypeFetchAgentTimelineResponse), &resp); err != nil {
		return nil, err
	}
	if err := responseError(string(req.Type), resp.Payload.Error); err != nil {
		return nil, err
	}
	return &resp, nil
}

// Terminals

// Terminal is a terminal the daemon created.
type Terminal struct {
	ID, Name, Cwd, WorkspaceID string
}

// CreateTerminal opens a shell terminal in a workspace, at cwd.
func (c *Client) CreateTerminal(ctx context.Context, workspaceID, cwd, name string) (Terminal, error) {
	req := protocol.CreateTerminalRequest{Type: protocol.CreateTerminalRequestTypeCreateTerminalRequest, RequestId: newRequestID(), Cwd: cwd}
	if workspaceID != "" {
		req.WorkspaceId = Ptr(workspaceID)
	}
	if name != "" {
		req.Name = Ptr(name)
	}
	var resp protocol.CreateTerminalResponse
	if err := c.Call(ctx, req.RequestId, req, string(protocol.CreateTerminalResponseTypeCreateTerminalResponse), &resp); err != nil {
		return Terminal{}, err
	}
	if err := responseError(string(req.Type), resp.Payload.Error); err != nil {
		return Terminal{}, err
	}
	t := resp.Payload.Terminal
	if t == nil || t.Id == "" {
		return Terminal{}, errors.New("paseo: create_terminal returned no terminal")
	}
	terminal := Terminal{ID: t.Id, Name: t.Name, Cwd: t.Cwd}
	if t.WorkspaceId != nil {
		terminal.WorkspaceID = *t.WorkspaceId
	}
	return terminal, nil
}

// SendTerminalInput types data into a terminal, as if pasted. The daemon does
// not acknowledge input.
func (c *Client) SendTerminalInput(terminalID, data string) error {
	var input protocol.TerminalInput_Message
	if err := input.FromTerminalInputMessage0(protocol.TerminalInputMessage0{Type: protocol.TerminalInputMessage0TypeInput, Data: data}); err != nil {
		return err
	}
	return c.Notify(protocol.TerminalInput{Type: protocol.TerminalInputTypeTerminalInput, TerminalId: terminalID, Message: input})
}

// Capture is a terminal's text.
type Capture struct {
	Lines      []string
	TotalLines int
}

// CaptureTerminal returns a terminal's text without ANSI escapes, from line
// start (0 is the oldest scrollback line) to the end.
func (c *Client) CaptureTerminal(ctx context.Context, terminalID string, start int) (Capture, error) {
	req := protocol.CaptureTerminalRequest{
		Type: protocol.CaptureTerminalRequestTypeCaptureTerminalRequest, RequestId: newRequestID(),
		TerminalId: terminalID, Start: Ptr(start), StripAnsi: Ptr(true),
	}
	var resp protocol.CaptureTerminalResponse
	if err := c.Call(ctx, req.RequestId, req, string(protocol.CaptureTerminalResponseTypeCaptureTerminalResponse), &resp); err != nil {
		return Capture{}, err
	}
	return Capture{Lines: resp.Payload.Lines, TotalLines: resp.Payload.TotalLines}, nil
}

// KillTerminal closes a terminal and its processes.
func (c *Client) KillTerminal(ctx context.Context, terminalID string) error {
	req := protocol.KillTerminalRequest{Type: protocol.KillTerminalRequestTypeKillTerminalRequest, RequestId: newRequestID(), TerminalId: terminalID}
	var resp protocol.KillTerminalResponse
	if err := c.Call(ctx, req.RequestId, req, string(protocol.KillTerminalResponseTypeKillTerminalResponse), &resp); err != nil {
		return err
	}
	if !resp.Payload.Success {
		return &RPCError{RequestType: string(req.Type), Message: "the terminal was not killed"}
	}
	return nil
}
