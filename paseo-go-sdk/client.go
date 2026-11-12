// Package paseo is a Go client for the Paseo daemon. It speaks the daemon's
// WebSocket protocol directly, so a call costs a round trip instead of
// starting the Node.js paseo CLI. Message types live in the protocol package
// and are generated from the Zod schemas Paseo publishes.
package paseo

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"golang.org/x/net/websocket"

	"github.com/jakubdyszkiewicz/paseo-go-sdk/protocol"
)

// ProtocolVersion is the daemon protocol version this client speaks.
const ProtocolVersion = 1

// Options configure Dial.
type Options struct {
	// Endpoint is the daemon address: a port, host:port, tcp://host:port, a
	// ws:// or wss:// URL, or a Unix socket (unix:///path, /path, ~/path).
	// Empty means DefaultEndpoint.
	Endpoint string
	// Password authenticates to a daemon that requires one. A password in
	// Endpoint takes precedence.
	Password string
	// ClientID identifies the connection to the daemon; empty picks a random one.
	ClientID string
	// ClientType is how the client presents itself; empty means "cli".
	ClientType protocol.WSHelloMessageClientType
}

// Client is a connection to a Paseo daemon. Its methods are safe for
// concurrent use; responses are matched to requests by request ID.
type Client struct {
	conn *websocket.Conn
	info protocol.ServerInfoStatusPayload

	writeMu sync.Mutex

	mu      sync.Mutex
	pending map[string]chan message
	err     error // set once the connection has failed
	done    chan struct{}
}

// message is a session message received from the daemon.
type message struct {
	Type      string
	RequestID string
	Raw       json.RawMessage // the whole message: {"type": ..., "payload": ...}
}

// ErrClosed is returned for calls on a closed client.
var ErrClosed = errors.New("paseo: connection closed")

// HelloRejectedError reports that the daemon refused the connection.
type HelloRejectedError struct {
	Reason protocol.WSHelloRejectedMessageReason
}

func (e *HelloRejectedError) Error() string {
	return "paseo: daemon rejected the connection: " + string(e.Reason)
}

// RPCError is an error the daemon returned for a request, either as an
// rpc_error message or in a response's error field.
type RPCError struct {
	RequestType string
	Code        string
	Message     string
}

func (e *RPCError) Error() string {
	text := "paseo"
	if e.RequestType != "" {
		text += " " + e.RequestType
	}
	if e.Code != "" {
		text += " (" + e.Code + ")"
	}
	return text + ": " + e.Message
}

// Dial connects to the daemon and completes the hello handshake. It returns
// once the daemon has identified itself; ServerInfo reports what it sent.
// The context bounds only the handshake.
func Dial(ctx context.Context, opts Options) (*Client, error) {
	e, err := parseEndpoint(opts.Endpoint)
	if err != nil {
		return nil, err
	}
	password := opts.Password
	if e.password != "" {
		password = e.password
	}
	origin := "http://" + e.url.Host
	if e.url.Scheme == "wss" {
		origin = "https://" + e.url.Host
	}
	config, err := websocket.NewConfig(e.url.String(), origin)
	if err != nil {
		return nil, fmt.Errorf("paseo: configure connection: %w", err)
	}
	var conn *websocket.Conn
	if e.socket != "" {
		raw, dialErr := (&net.Dialer{}).DialContext(ctx, "unix", e.socket)
		if dialErr != nil {
			return nil, fmt.Errorf("paseo: connect to %s: %w", e.socket, dialErr)
		}
		if deadline, ok := ctx.Deadline(); ok {
			_ = raw.SetDeadline(deadline)
		}
		conn, err = websocket.NewClient(config, raw)
		if err != nil {
			_ = raw.Close()
		}
	} else {
		conn, err = config.DialContext(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("paseo: connect to %s: %w", e.url.Redacted(), err)
	}
	// Abort the handshake when ctx ends; the deadline is cleared afterwards.
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	clientType := opts.ClientType
	if clientType == "" {
		clientType = protocol.WSHelloMessageClientTypeCli
	}
	clientID := opts.ClientID
	if clientID == "" {
		clientID = "paseo-go-" + rand.Text()
	}
	hello := map[string]any{
		"type": "hello", "clientId": clientID, "clientType": clientType, "protocolVersion": ProtocolVersion,
		"capabilities": map[string]bool{"helloRejection": true, "all_providers": true},
	}
	if password != "" {
		hello["auth"] = map[string]string{"kind": "password", "password": password}
	}
	if err := websocket.JSON.Send(conn, hello); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("paseo: send hello: %w", err)
	}
	c := &Client{conn: conn, pending: map[string]chan message{}, done: make(chan struct{})}
	for {
		var envelope struct {
			Type    string                                `json:"type"`
			Reason  protocol.WSHelloRejectedMessageReason `json:"reason"`
			Message json.RawMessage                       `json:"message"`
		}
		if err := websocket.JSON.Receive(conn, &envelope); err != nil {
			_ = conn.Close()
			if ctx.Err() != nil {
				return nil, fmt.Errorf("paseo: handshake: %w", ctx.Err())
			}
			return nil, fmt.Errorf("paseo: handshake: %w", err)
		}
		if envelope.Type == "hello.rejected" {
			_ = conn.Close()
			return nil, &HelloRejectedError{Reason: envelope.Reason}
		}
		if envelope.Type != "session" {
			continue
		}
		var status struct {
			Type    string                           `json:"type"`
			Payload protocol.ServerInfoStatusPayload `json:"payload"`
		}
		if json.Unmarshal(envelope.Message, &status) != nil || status.Type != "status" || status.Payload.Status != "server_info" {
			continue
		}
		c.info = status.Payload
		break
	}
	_ = conn.SetDeadline(time.Time{})
	go c.read()
	return c, nil
}

// ServerInfo is what the daemon reported when the connection opened,
// including its stable server ID.
func (c *Client) ServerInfo() protocol.ServerInfoStatusPayload { return c.info }

// ServerID is the daemon's stable host identifier.
func (c *Client) ServerID() string { return c.info.ServerId }

// Close closes the connection. Pending calls fail with ErrClosed.
func (c *Client) Close() error {
	err := c.conn.Close()
	<-c.done
	return err
}

// read dispatches session messages to the calls waiting for them.
func (c *Client) read() {
	defer close(c.done)
	for {
		var envelope struct {
			Type    string          `json:"type"`
			Message json.RawMessage `json:"message"`
		}
		if err := websocket.JSON.Receive(c.conn, &envelope); err != nil {
			c.fail(err)
			return
		}
		if envelope.Type != "session" || len(envelope.Message) == 0 {
			continue
		}
		var head struct {
			Type      string `json:"type"`
			RequestID string `json:"requestId"`
			Payload   struct {
				RequestID string `json:"requestId"`
			} `json:"payload"`
		}
		if json.Unmarshal(envelope.Message, &head) != nil {
			continue
		}
		id := head.Payload.RequestID
		if id == "" {
			id = head.RequestID
		}
		if id == "" {
			continue // a broadcast, such as a creation update or status change
		}
		c.mu.Lock()
		ch := c.pending[id]
		c.mu.Unlock()
		if ch != nil {
			select {
			case ch <- message{Type: head.Type, RequestID: id, Raw: envelope.Message}:
			default: // the caller already has its answer
			}
		}
	}
}

func (c *Client) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		if errors.Is(err, net.ErrClosed) {
			err = ErrClosed
		}
		c.err = err
	}
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
}

func newRequestID() string { return "paseo-go-" + rand.Text() }

// Call sends a session request and decodes the daemon's response of type
// responseType into response. request must carry requestID as its
// "requestId". An rpc_error for the request is returned as *RPCError. Use it
// for messages the typed methods do not cover.
func (c *Client) Call(ctx context.Context, requestID string, request any, responseType string, response any) error {
	ch := make(chan message, 4)
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}
	c.pending[requestID] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, requestID)
		c.mu.Unlock()
	}()
	if err := c.send(request); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case m, ok := <-ch:
			if !ok {
				c.mu.Lock()
				err := c.err
				c.mu.Unlock()
				return err
			}
			switch m.Type {
			case "rpc_error":
				var rpc protocol.RpcErrorMessage
				if err := json.Unmarshal(m.Raw, &rpc); err != nil {
					return fmt.Errorf("paseo: decode rpc_error: %w", err)
				}
				e := &RPCError{Message: rpc.Payload.Error}
				if rpc.Payload.RequestType != nil {
					e.RequestType = *rpc.Payload.RequestType
				}
				if rpc.Payload.Code != nil {
					e.Code = *rpc.Payload.Code
				}
				return e
			case responseType:
				if response == nil {
					return nil
				}
				if err := json.Unmarshal(m.Raw, response); err != nil {
					return fmt.Errorf("paseo: decode %s: %w", responseType, err)
				}
				return nil
			}
		}
	}
}

// Notify sends a session message that has no response.
func (c *Client) Notify(message any) error { return c.send(message) }

func (c *Client) send(message any) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := websocket.JSON.Send(c.conn, map[string]any{"type": "session", "message": message}); err != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.err != nil {
			return c.err
		}
		return fmt.Errorf("paseo: send: %w", err)
	}
	return nil
}

// responseError turns a response's error field into an *RPCError.
func responseError(requestType string, message *string) error {
	if message == nil || *message == "" {
		return nil
	}
	return &RPCError{RequestType: requestType, Message: *message}
}
