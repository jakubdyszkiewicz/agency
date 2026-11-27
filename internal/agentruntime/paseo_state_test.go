package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func TestInspectAgentsUsesOneSession(t *testing.T) {
	sessions := 0
	requests := 0
	server := httptest.NewServer(websocket.Handler(func(conn *websocket.Conn) {
		sessions++
		defer conn.Close()
		var hello map[string]any
		if err := websocket.JSON.Receive(conn, &hello); err != nil {
			return
		}
		caps, ok := hello["capabilities"].(map[string]any)
		if !ok || caps["all_providers"] != true {
			return
		}
		_ = websocket.JSON.Send(conn, map[string]any{"type": "session", "message": map[string]any{"type": "status", "payload": map[string]any{"status": "server_info", "serverId": "local"}}})
		for {
			var request struct {
				Message struct {
					Type      string `json:"type"`
					RequestID string `json:"requestId"`
					AgentID   string `json:"agentId"`
				} `json:"message"`
			}
			if err := websocket.JSON.Receive(conn, &request); err != nil {
				return
			}
			requests++
			var agent any
			if request.Message.AgentID == "active" {
				agent = map[string]any{"id": "active", "status": "running", "pendingPermissions": []any{map[string]any{"name": "Bash"}}}
			}
			if request.Message.AgentID == "archived" {
				agent = map[string]any{"id": "archived", "status": "idle", "archivedAt": "2026-01-01"}
			}
			_ = websocket.JSON.Send(conn, map[string]any{"type": "session", "message": map[string]any{"type": "fetch_agent_response", "payload": map[string]any{"requestId": request.Message.RequestID, "agent": agent}}})
		}
	}))
	defer server.Close()
	t.Setenv("AGENCY_SERVER_PASEO_HOST", "ws"+strings.TrimPrefix(server.URL, "http"))
	t.Setenv("AGENCY_SERVER_PASEO_PASSWORD", "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	targets := map[string]string{"active": "local", "archived": "local", "gone": "local", "remote": "other"}
	for i := 0; i < 40; i++ {
		targets[fmt.Sprintf("missing-%d", i)] = "local"
	}
	host, agents, err := (Paseo{}).InspectAgents(ctx, targets)
	if err != nil {
		t.Fatal(err)
	}
	if host != "local" || len(agents) != 43 || sessions != 1 || requests != 43 {
		t.Fatalf("host=%s agents=%v sessions=%d requests=%d", host, agents, sessions, requests)
	}
	if got := agents["active"].Snapshot; got.Status != "running" || len(got.PendingPermissions) != 1 || got.PendingPermissions[0] != "Bash" {
		t.Fatalf("active: %+v", got)
	}
	if !agents["archived"].Snapshot.Archived {
		t.Fatal("archive not detected")
	}
	if !errors.Is(agents["gone"].Err, ErrAgentNotFound) {
		t.Fatalf("missing: %v", agents["gone"].Err)
	}
}
