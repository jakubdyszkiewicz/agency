// Package paseotest runs an in-process fake Paseo daemon for tests. It speaks
// the daemon's WebSocket protocol: it answers the hello with server_info,
// records every session request, and replies with whatever the test's
// handlers return. Requests without a handler get an rpc_error.
package paseotest

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"golang.org/x/net/websocket"
)

// Request is a session request the fake daemon received.
type Request struct {
	Type string
	// Raw is the whole message, including "type" and "requestId".
	Raw json.RawMessage
}

// Decode unmarshals the request into v, typically a generated protocol type.
func (r Request) Decode(v any) error { return json.Unmarshal(r.Raw, v) }

// Field returns a top-level field of the request decoded as JSON into a Go
// value (string, float64, bool, map or slice), or nil when it is absent.
func (r Request) Field(name string) any {
	var fields map[string]any
	_ = json.Unmarshal(r.Raw, &fields)
	return fields[name]
}

// Response is a handler's reply. Type is the response message type; Payload
// is marshaled as its "payload", with the request's requestId added unless
// the payload sets one. An empty Type sends nothing.
type Response struct {
	Type    string
	Payload any
}

// Handler answers one request.
type Handler func(Request) Response

// Reply returns a handler that always answers with responseType and payload.
func Reply(responseType string, payload any) Handler {
	return func(Request) Response { return Response{Type: responseType, Payload: payload} }
}

// NoReply is a handler for messages the daemon does not acknowledge.
func NoReply(Request) Response { return Response{} }

// Error returns a handler that answers with an rpc_error.
func Error(message string) Handler {
	return func(r Request) Response {
		return Response{Type: "rpc_error", Payload: map[string]any{"error": message, "requestType": r.Type}}
	}
}

// Server is a fake daemon.
type Server struct {
	// ServerID is reported in server_info.
	ServerID string
	// Password, when set, is required in the hello.
	Password string

	http *httptest.Server

	mu       sync.Mutex
	handlers map[string]Handler
	requests []Request
	hellos   []map[string]any
}

// New starts a fake daemon that t closes when it ends.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{ServerID: "fake-server", handlers: map[string]Handler{}}
	s.http = httptest.NewServer(websocket.Server{Handler: s.serve, Handshake: func(*websocket.Config, *http.Request) error { return nil }})
	t.Cleanup(s.http.Close)
	return s
}

// Endpoint is the fake daemon's address, for paseo.Options.Endpoint.
func (s *Server) Endpoint() string { return strings.TrimPrefix(s.http.URL, "http://") }

// Handle sets the handler for a request type, replacing any earlier one.
func (s *Server) Handle(requestType string, h Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[requestType] = h
}

// Requests returns the requests received so far, of the given types or of
// every type when none is given.
func (s *Server) Requests(types ...string) []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Request
	for _, r := range s.requests {
		if len(types) == 0 || contains(types, r.Type) {
			out = append(out, r)
		}
	}
	return out
}

// Hellos returns the hello messages clients sent.
func (s *Server) Hellos() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.hellos...)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Server) serve(conn *websocket.Conn) {
	defer conn.Close()
	var hello map[string]any
	if err := websocket.JSON.Receive(conn, &hello); err != nil || hello["type"] != "hello" {
		return
	}
	s.mu.Lock()
	s.hellos = append(s.hellos, hello)
	s.mu.Unlock()
	if s.Password != "" {
		auth, _ := hello["auth"].(map[string]any)
		if auth == nil || auth["password"] != s.Password {
			reason := "password_required"
			if auth != nil {
				reason = "incorrect_password"
			}
			_ = websocket.JSON.Send(conn, map[string]any{"type": "hello.rejected", "reason": reason, "accepts": []string{"password"}})
			return
		}
	}
	var writeMu sync.Mutex
	send := func(message map[string]any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return websocket.JSON.Send(conn, map[string]any{"type": "session", "message": message})
	}
	if err := send(map[string]any{"type": "status", "payload": map[string]any{"status": "server_info", "serverId": s.ServerID, "protocolVersion": 1, "version": "paseotest"}}); err != nil {
		return
	}
	for {
		var envelope struct {
			Type    string          `json:"type"`
			Message json.RawMessage `json:"message"`
		}
		if err := websocket.JSON.Receive(conn, &envelope); err != nil {
			return
		}
		if envelope.Type != "session" {
			continue
		}
		var head struct {
			Type      string `json:"type"`
			RequestID string `json:"requestId"`
		}
		if err := json.Unmarshal(envelope.Message, &head); err != nil {
			return
		}
		r := Request{Type: head.Type, Raw: envelope.Message}
		s.mu.Lock()
		s.requests = append(s.requests, r)
		h := s.handlers[head.Type]
		s.mu.Unlock()
		if h == nil {
			h = Error(fmt.Sprintf("paseotest: no handler for %s", head.Type))
		}
		resp := h(r)
		if resp.Type == "" {
			continue
		}
		payload, err := toMap(resp.Payload)
		if err != nil {
			panic(fmt.Sprintf("paseotest: %s payload: %v", resp.Type, err))
		}
		if _, ok := payload["requestId"]; !ok && head.RequestID != "" {
			payload["requestId"] = head.RequestID
		}
		if err := send(map[string]any{"type": resp.Type, "payload": payload}); err != nil && !isClosed(err) {
			return
		}
	}
}

func toMap(v any) (map[string]any, error) {
	if v == nil {
		return map[string]any{}, nil
	}
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	m := map[string]any{}
	err = json.Unmarshal(data, &m)
	return m, err
}

func isClosed(err error) bool {
	return err != nil && strings.Contains(err.Error(), net.ErrClosed.Error())
}
