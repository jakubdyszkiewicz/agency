package agentruntime

import "context"

type Request struct {
	Token      string
	AgentName  string
	HandoffID  string
	DispatchID string
	TicketID   int64
	Project    string
	Title      string
	Base       string
	ServerURL  string
	Prompt     string
	ProjectKey string
	Provider   string
	Model      string
	Thinking   string
	Mode       string
}

type Workspace struct {
	ID        string `json:"workspace_id" yaml:"workspace_id"`
	Directory string `json:"directory" yaml:"directory"`
	Branch    string `json:"branch" yaml:"branch"`
	HostID    string `json:"host_id" yaml:"host_id"`
	// Base is where the worktree starts; set by Prepare.
	Base ResolvedBase `json:"-" yaml:"-"`
}

type Agent struct {
	ID string `json:"agent_id" yaml:"agent_id"`
}

// Implementations own runtime-specific placement and launch details.
type Runtime interface {
	Prepare(context.Context, Request) (Workspace, error)
	Launch(context.Context, Request, Workspace) (Agent, error)
	Stop(context.Context, string) error
}
