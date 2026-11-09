package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"time"

	"golang.org/x/net/websocket"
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

// InspectAgents fetches exact agent snapshots over one daemon connection.
func (Paseo) InspectAgents(ctx context.Context, ids map[string]string) (string, map[string]AgentResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := openPaseo(ctx)
	if err != nil {
		return "", nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	pending := make(map[string]string)
	results := make(map[string]AgentResult)
	serverID := ""
	var queue []string
	next := 0
	fill := func() error {
		for next < len(queue) && len(pending) < 16 {
			id := queue[next]
			requestID := fmt.Sprintf("awf-agent-%d", next)
			next++
			pending[requestID] = id
			msg := map[string]any{"type": "session", "message": map[string]string{"type": "fetch_agent_request", "requestId": requestID, "agentId": id}}
			if err := websocket.JSON.Send(conn, msg); err != nil {
				return fmt.Errorf("request Paseo agent: %w", err)
			}
		}
		return nil
	}
	for {
		var envelope struct {
			Type    string `json:"type"`
			Reason  string `json:"reason"`
			Message struct {
				Type    string `json:"type"`
				Payload struct {
					Status    string `json:"status"`
					ServerID  string `json:"serverId"`
					RequestID string `json:"requestId"`
					Error     string `json:"error"`
					Agent     *struct {
						ID                 string  `json:"id"`
						Status             string  `json:"status"`
						ArchivedAt         *string `json:"archivedAt"`
						PendingPermissions []struct {
							Name string `json:"name"`
						} `json:"pendingPermissions"`
					} `json:"agent"`
				} `json:"payload"`
			} `json:"message"`
		}
		if err := websocket.JSON.Receive(conn, &envelope); err != nil {
			return "", nil, fmt.Errorf("receive Paseo agent states: %w", err)
		}
		if envelope.Type == "hello.rejected" {
			return "", nil, fmt.Errorf("Paseo authentication rejected: %s", envelope.Reason)
		}
		if envelope.Type != "session" {
			continue
		}
		m := envelope.Message
		if m.Type == "status" && m.Payload.Status == "server_info" && serverID == "" {
			serverID = m.Payload.ServerID
			if serverID == "" {
				return "", nil, errors.New("Paseo did not report a server ID")
			}
			for id, host := range ids {
				if host == serverID {
					queue = append(queue, id)
				}
			}
			if err := fill(); err != nil {
				return "", nil, err
			}
			if len(pending) == 0 {
				return serverID, results, nil
			}
			continue
		}
		id, ok := pending[m.Payload.RequestID]
		if !ok || serverID == "" {
			continue
		}
		if m.Type != "fetch_agent_response" && m.Type != "rpc_error" {
			continue
		}
		var result AgentResult
		switch {
		case m.Payload.Error != "":
			result.Err = errors.New(m.Payload.Error)
		case m.Type == "rpc_error":
			result.Err = errors.New("Paseo agent request failed")
		case m.Payload.Agent == nil || m.Payload.Agent.ID != id:
			result.Err = ErrAgentNotFound
		default:
			a := m.Payload.Agent
			result.Snapshot = AgentSnapshot{ID: a.ID, Status: a.Status, Archived: a.ArchivedAt != nil && *a.ArchivedAt != ""}
			for _, p := range a.PendingPermissions {
				name := p.Name
				if name == "" {
					name = "unknown"
				}
				result.Snapshot.PendingPermissions = append(result.Snapshot.PendingPermissions, name)
			}
		}
		results[id] = result
		delete(pending, m.Payload.RequestID)
		if err := fill(); err != nil {
			return "", nil, err
		}
		if len(pending) == 0 {
			return serverID, results, nil
		}
	}
}
