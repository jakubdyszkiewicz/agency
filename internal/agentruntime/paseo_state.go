package agentruntime

import (
	"context"
	"errors"
	"sync"

	paseo "github.com/jakubdyszkiewicz/paseo-go-sdk"
)

// ErrAgentNotFound reports that the runtime has no session with the requested ID.
var ErrAgentNotFound = errors.New("agent not found")

// AgentSnapshot is the runtime's view of one agent session.
type AgentSnapshot struct {
	ID                 string
	Status             string
	Archived           bool
	PendingPermissions []string
}

// AgentResult preserves failures for individual agents in a shared session.
type AgentResult struct {
	Snapshot AgentSnapshot
	Err      error
}

// InspectAgents fetches exact agent snapshots over one daemon connection,
// several at a time. Agents on another host are left out; the caller compares
// the returned server ID with each agent's host.
func (Paseo) InspectAgents(ctx context.Context, ids map[string]string) (string, map[string]AgentResult, error) {
	var serverID string
	results := make(map[string]AgentResult)
	err := withPaseo(ctx, func(ctx context.Context, c *paseo.Client) error {
		serverID = c.ServerID()
		var mu sync.Mutex
		var wg sync.WaitGroup
		slots := make(chan struct{}, 16)
		for id, host := range ids {
			if host != serverID {
				continue
			}
			wg.Add(1)
			slots <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-slots }()
				result := inspectAgent(ctx, c, id)
				mu.Lock()
				results[id] = result
				mu.Unlock()
			}()
		}
		wg.Wait()
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	return serverID, results, nil
}

func inspectAgent(ctx context.Context, c *paseo.Client, id string) AgentResult {
	a, err := c.FetchAgent(ctx, id)
	switch {
	case errors.Is(err, paseo.ErrNotFound):
		return AgentResult{Err: ErrAgentNotFound}
	case err != nil:
		var rpc *paseo.RPCError
		if errors.As(err, &rpc) {
			return AgentResult{Err: errors.New(rpc.Message)}
		}
		return AgentResult{Err: err}
	}
	snapshot := AgentSnapshot{ID: a.Id, Status: string(a.Status), Archived: paseo.Value(a.ArchivedAt) != ""}
	for _, p := range a.PendingPermissions {
		name := p.Name
		if name == "" {
			name = "unknown"
		}
		snapshot.PendingPermissions = append(snapshot.PendingPermissions, name)
	}
	return AgentResult{Snapshot: snapshot}
}
