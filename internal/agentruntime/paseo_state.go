package agentruntime

import (
	"context"
	"errors"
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

// ServerID identifies the local Paseo host. Agents on other hosts cannot be inspected.
func (Paseo) ServerID(ctx context.Context) (string, error) {
	var status struct {
		ID string `json:"serverId"`
	}
	if err := paseoCommand(ctx, &status, "status", "--json"); err != nil {
		return "", err
	}
	if status.ID == "" {
		return "", errors.New("Paseo did not report a server ID")
	}
	return status.ID, nil
}

// InspectAgent reads the lifecycle status and pending permissions of one local agent.
func (Paseo) InspectAgent(ctx context.Context, agentID string) (AgentSnapshot, error) {
	var agent struct {
		ID                 string `json:"Id"`
		Status             string `json:"Status"`
		Archived           bool   `json:"Archived"`
		PendingPermissions []struct {
			Tool string `json:"tool"`
		} `json:"PendingPermissions"`
	}
	if err := paseoCommand(ctx, &agent, "inspect", agentID, "--json"); err != nil {
		var failure *PaseoError
		if errors.As(err, &failure) && failure.Code == "AGENT_NOT_FOUND" {
			return AgentSnapshot{}, ErrAgentNotFound
		}
		return AgentSnapshot{}, err
	}
	if agent.ID != agentID {
		return AgentSnapshot{}, ErrAgentNotFound
	}
	snapshot := AgentSnapshot{ID: agent.ID, Status: agent.Status, Archived: agent.Archived}
	for _, p := range agent.PendingPermissions {
		snapshot.PendingPermissions = append(snapshot.PendingPermissions, p.Tool)
	}
	return snapshot, nil
}
