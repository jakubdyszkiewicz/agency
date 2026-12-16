package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	paseo "github.com/jakubdyszkiewicz/paseo-go-sdk"

	"agency/internal/tracing"

	"go.opentelemetry.io/otel/trace"
)

// DispatchAgent is an active agent that carries a dispatch's label.
type DispatchAgent struct {
	ID, Cwd string
}

// DispatchRef identifies a dispatch to reconcile with Paseo. HostID and
// WorkspaceID are empty for a dispatch recorded before they were stored.
type DispatchRef struct {
	DispatchID, Project string
	TicketID            int64
	HostID, WorkspaceID string
}

// dispatchBranch is the branch Prepare creates for a dispatch.
func dispatchBranch(project string, ticketID int64, dispatchID string) string {
	if len(dispatchID) < 8 {
		return ""
	}
	return fmt.Sprintf("agency/%s-%d-%s", project, ticketID, strings.ToLower(dispatchID[:8]))
}

// FindDispatchAgents lists the active agents labelled with the dispatch, which
// only Launch creates, and returns the host they were found on. Archived agents
// are not active and are ignored.
func (Paseo) FindDispatchAgents(ctx context.Context, dispatchID string) (string, []DispatchAgent, error) {
	var host string
	var found []DispatchAgent
	err := withPaseoSpan(ctx, "paseo.agent.list", nil, func(ctx context.Context, c *paseo.Client) error {
		host = c.ServerID()
		agents, err := c.ListAgents(ctx, paseo.AgentFilter{Labels: map[string]string{"agency-dispatch": dispatchID}, IncludeBackground: true})
		for _, a := range agents {
			if a.ArchivedAt == nil {
				found = append(found, DispatchAgent{ID: a.Id, Cwd: a.Cwd})
			}
		}
		return err
	})
	return host, found, err
}

// DispatchWorkspace returns the ID of the active workspace of the dispatch: the
// recorded one, or else the one that holds the agent's directory or the
// dispatch's deterministic branch. It returns "" when there is none.
func (Paseo) DispatchWorkspace(ctx context.Context, d DispatchRef, directory string) (string, error) {
	id := ""
	err := withPaseoSpan(ctx, "paseo.workspace.list", tracing.PaseoAgent(d.HostID, d.WorkspaceID, ""), func(ctx context.Context, c *paseo.Client) error {
		var err error
		id, err = dispatchWorkspace(ctx, c, d, directory)
		return err
	})
	return id, err
}

func dispatchWorkspace(ctx context.Context, c *paseo.Client, d DispatchRef, directory string) (string, error) {
	if d.HostID != "" && c.ServerID() != d.HostID {
		return "", errors.New("the dispatch's workspace is not on the local Paseo host")
	}
	workspaces, err := c.ListWorkspaces(ctx, paseo.WorkspaceFilter{IncludeBackground: true})
	if err != nil {
		return "", err
	}
	branch := dispatchBranch(d.Project, d.TicketID, d.DispatchID)
	slug := strings.ReplaceAll(branch, "/", "-")
	for _, w := range workspaces {
		dir := paseo.Value(w.WorkspaceDirectory)
		switch {
		case d.WorkspaceID != "" && w.Id == d.WorkspaceID:
			return w.Id, nil
		case directory != "" && samePath(dir, directory):
			return w.Id, nil
		case d.WorkspaceID == "" && branch != "" && (w.GitRuntime != nil && paseo.Value(w.GitRuntime.CurrentBranch) == branch || filepath.Base(dir) == slug):
			return w.Id, nil
		}
	}
	return "", nil
}

// AbandonDispatch archives what an abandoned or failed dispatch created: its
// active agents, then its workspace. An agent that Paseo creates later is
// stopped with the workspace. It reports whether anything was archived.
func (Paseo) AbandonDispatch(ctx context.Context, d DispatchRef) (bool, error) {
	archived := false
	err := withPaseoSpan(ctx, "paseo.dispatch.abandon", tracing.PaseoAgent(d.HostID, d.WorkspaceID, ""), func(ctx context.Context, c *paseo.Client) error {
		if d.HostID != "" && c.ServerID() != d.HostID {
			return errors.New("the dispatch's workspace is not on the local Paseo host")
		}
		agents, err := c.ListAgents(ctx, paseo.AgentFilter{Labels: map[string]string{"agency-dispatch": d.DispatchID}, IncludeBackground: true})
		if err != nil {
			return err
		}
		var workspace, directory string
		for _, a := range agents {
			if a.ArchivedAt != nil {
				continue
			}
			_, aspan := tracing.Start(ctx, "paseo.agent.archive", trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(tracing.PaseoAgent(c.ServerID(), d.WorkspaceID, a.Id)...))
			aerr := c.ArchiveAgent(ctx, a.Id)
			if errors.Is(aerr, paseo.ErrNotFound) {
				aerr = nil
			}
			tracing.End(aspan, aerr)
			if aerr != nil {
				return aerr
			}
			archived, directory = true, a.Cwd
		}
		if workspace, err = dispatchWorkspace(ctx, c, d, directory); err != nil || workspace == "" {
			return err
		}
		_, wspan := tracing.Start(ctx, "paseo.workspace.archive", trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(tracing.PaseoAgent(c.ServerID(), workspace, "")...))
		_, werr := archiveWorkspace(trace.ContextWithSpan(ctx, wspan), c, workspace)
		tracing.End(wspan, werr)
		if werr != nil {
			var rpc *paseo.RPCError
			if errors.As(werr, &rpc) && strings.HasPrefix(rpc.Message, "Workspace not found:") {
				return nil
			}
			return werr
		}
		archived = true
		return nil
	})
	return archived, err
}
