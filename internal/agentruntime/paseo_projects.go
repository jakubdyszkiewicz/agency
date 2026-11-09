package agentruntime

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/websocket"
)

type paseoProject struct {
	ID   string `json:"projectId"`
	Key  string `json:"projectKey"`
	Path string `json:"projectRootPath"`
}

// paseoProjects queries the daemon directly because the CLI's project list
// deliberately omits projectKey. Paths in the response belong to the daemon.
func paseoProjects(ctx context.Context, expectedID string) ([]paseoProject, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	conn, err := openPaseo(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	const requestID = "awf-project-list"
	verified := false
	for {
		var envelope struct {
			Type    string `json:"type"`
			Reason  string `json:"reason"`
			Message struct {
				Type    string `json:"type"`
				Payload struct {
					Status    string         `json:"status"`
					ServerID  string         `json:"serverId"`
					RequestID string         `json:"requestId"`
					Error     string         `json:"error"`
					Projects  []paseoProject `json:"projects"`
				} `json:"payload"`
			} `json:"message"`
		}
		if err := websocket.JSON.Receive(conn, &envelope); err != nil {
			return nil, fmt.Errorf("receive Paseo projects: %w", err)
		}
		if envelope.Type == "hello.rejected" {
			return nil, fmt.Errorf("Paseo authentication rejected: %s (set AWF_SERVER_PASEO_PASSWORD if required)", envelope.Reason)
		}
		m := envelope.Message
		if envelope.Type != "session" {
			continue
		}
		if m.Type == "status" && m.Payload.Status == "server_info" {
			if m.Payload.ServerID != expectedID {
				return nil, errors.New("Paseo project API resolved to a different daemon")
			}
			if !verified {
				verified = true
				if err := websocket.JSON.Send(conn, map[string]any{"type": "session", "message": map[string]string{"type": "project.list.request", "requestId": requestID}}); err != nil {
					return nil, fmt.Errorf("request Paseo projects: %w", err)
				}
			}
		}
		if m.Payload.RequestID != requestID {
			continue
		}
		if m.Type == "rpc_error" {
			return nil, fmt.Errorf("Paseo project lookup: %s", m.Payload.Error)
		}
		if m.Type == "project.list.response" {
			if !verified {
				return nil, errors.New("Paseo project API did not identify the daemon")
			}
			return m.Payload.Projects, nil
		}
	}
}

// openPaseo opens a direct daemon session; callers must set a context deadline and close it.
func openPaseo(ctx context.Context) (*websocket.Conn, error) {
	target := paseoHost()
	if _, err := strconv.ParseUint(target, 10, 16); err == nil {
		target = net.JoinHostPort("127.0.0.1", target)
	}
	if strings.HasPrefix(target, "tcp://") {
		target = "ws://" + strings.TrimPrefix(target, "tcp://")
	}
	socketPath := ""
	if strings.HasPrefix(target, "unix://") || strings.HasPrefix(target, "/") || strings.HasPrefix(target, "~/") {
		socketPath = strings.TrimPrefix(target, "unix://")
		if strings.HasPrefix(socketPath, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, fmt.Errorf("resolve Paseo socket path: %w", err)
			}
			socketPath = home + socketPath[1:]
		}
		if socketPath == "" {
			return nil, errors.New("Paseo socket path is empty")
		}
		target = "ws://localhost/ws"
	}
	if !strings.Contains(target, "://") && !strings.HasPrefix(target, "/") {
		if target == "" {
			return nil, errors.New("Paseo did not report a daemon endpoint")
		}
		target = "ws://" + target
	}
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
		return nil, errors.New("unsupported Paseo endpoint for project lookup")
	}
	if host, port, err := net.SplitHostPort(u.Host); err == nil && (host == "0.0.0.0" || host == "::") {
		u.Host = net.JoinHostPort("127.0.0.1", port)
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/ws"
	}
	password := os.Getenv("AWF_SERVER_PASEO_PASSWORD")
	if u.User != nil {
		if value, ok := u.User.Password(); ok && value != "" {
			password = value
		}
		u.User = nil
	}
	if v := u.Query().Get("password"); v != "" {
		password = v
	}
	if u.Query().Get("ssl") == "true" {
		u.Scheme = "wss"
	}
	u.RawQuery = ""
	originScheme := "http"
	if u.Scheme == "wss" {
		originScheme = "https"
	}
	config, err := websocket.NewConfig(u.String(), originScheme+"://"+u.Host)
	if err != nil {
		return nil, fmt.Errorf("configure Paseo connection: %w", err)
	}
	var conn *websocket.Conn
	if socketPath != "" {
		var raw net.Conn
		raw, err = (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
		if err == nil {
			_ = raw.SetDeadline(time.Now().Add(60 * time.Second))
			conn, err = websocket.NewClient(config, raw)
			if err != nil {
				_ = raw.Close()
			}
		}
	} else {
		conn, err = config.DialContext(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("connect to Paseo project API: %w", err)
	}
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	hello := map[string]any{"type": "hello", "clientId": "awf-" + rand.Text(), "clientType": "cli", "protocolVersion": 1, "capabilities": map[string]bool{"helloRejection": true, "all_providers": true}}
	if password != "" {
		hello["auth"] = map[string]string{"kind": "password", "password": password}
	}
	if err := websocket.JSON.Send(conn, hello); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("send Paseo hello: %w", err)
	}
	return conn, nil
}
