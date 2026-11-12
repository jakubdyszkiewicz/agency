package paseo

import (
	"os"
	"testing"
)

func TestParseEndpoint(t *testing.T) {
	home, _ := os.UserHomeDir()
	for _, tc := range []struct {
		in, url, socket, password string
	}{
		{in: "", url: "ws://127.0.0.1:6767/ws"},
		{in: "7000", url: "ws://127.0.0.1:7000/ws"},
		{in: "paseo:6767", url: "ws://paseo:6767/ws"},
		{in: "tcp://paseo:6767", url: "ws://paseo:6767/ws"},
		{in: "0.0.0.0:6767", url: "ws://127.0.0.1:6767/ws"},
		{in: "[::]:6767", url: "ws://127.0.0.1:6767/ws"},
		{in: "ws://paseo:6767/custom", url: "ws://paseo:6767/custom"},
		{in: "ws://paseo:6767?ssl=true&password=pw", url: "wss://paseo:6767/ws", password: "pw"},
		{in: "wss://user:secret@paseo.example", url: "wss://paseo.example/ws", password: "secret"},
		{in: "unix:///run/paseo.sock", url: "ws://localhost/ws", socket: "/run/paseo.sock"},
		{in: "/run/paseo.sock", url: "ws://localhost/ws", socket: "/run/paseo.sock"},
		{in: "~/.paseo/paseo.sock", url: "ws://localhost/ws", socket: home + "/.paseo/paseo.sock"},
	} {
		e, err := parseEndpoint(tc.in)
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if e.url.String() != tc.url || e.socket != tc.socket || e.password != tc.password {
			t.Errorf("%q: got %s %q %q, want %s %q %q", tc.in, e.url, e.socket, e.password, tc.url, tc.socket, tc.password)
		}
	}
	for _, bad := range []string{"http://paseo:6767", "ws://", "unix://"} {
		if _, err := parseEndpoint(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
