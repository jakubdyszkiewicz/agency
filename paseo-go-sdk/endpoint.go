package paseo

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// DefaultEndpoint is the daemon's default listen address.
const DefaultEndpoint = "127.0.0.1:6767"

// endpoint is a resolved daemon address.
type endpoint struct {
	url      *url.URL // ws:// or wss:// URL of the session socket
	socket   string   // Unix socket path, when the daemon listens on one
	password string   // password carried by the address, if any
}

// parseEndpoint accepts the forms the paseo CLI accepts for --host: a port,
// host:port, tcp://host:port, a ws:// or wss:// URL (user info or ?password=
// carries a password, ?ssl=true selects wss), or a Unix socket given as
// unix:///path, /path or ~/path.
func parseEndpoint(value string) (endpoint, error) {
	target := strings.TrimSpace(value)
	if target == "" {
		target = DefaultEndpoint
	}
	if _, err := strconv.ParseUint(target, 10, 16); err == nil {
		target = "127.0.0.1:" + target
	}
	if strings.HasPrefix(target, "tcp://") {
		target = "ws://" + strings.TrimPrefix(target, "tcp://")
	}
	var e endpoint
	if strings.HasPrefix(target, "unix://") || strings.HasPrefix(target, "/") || strings.HasPrefix(target, "~/") {
		path := strings.TrimPrefix(target, "unix://")
		if strings.HasPrefix(path, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return e, fmt.Errorf("resolve Paseo socket path: %w", err)
			}
			path = home + path[1:]
		}
		if path == "" {
			return e, errors.New("paseo socket path is empty")
		}
		e.socket = path
		target = "ws://localhost/ws"
	}
	if !strings.Contains(target, "://") {
		target = "ws://" + target
	}
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
		return e, fmt.Errorf("unsupported Paseo endpoint %q", value)
	}
	if host, port, err := net.SplitHostPort(u.Host); err == nil && (host == "0.0.0.0" || host == "::") {
		u.Host = net.JoinHostPort("127.0.0.1", port)
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/ws"
	}
	if u.User != nil {
		if password, ok := u.User.Password(); ok {
			e.password = password
		}
		u.User = nil
	}
	query := u.Query()
	if password := query.Get("password"); password != "" {
		e.password = password
	}
	if query.Get("ssl") == "true" {
		u.Scheme = "wss"
	}
	u.RawQuery = ""
	e.url = u
	return e, nil
}
