package cli_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"awf/internal/auth"
	"awf/internal/cli"
)

func TestIssueAdminToken(t *testing.T) {
	t.Setenv("AWF_SIGNING_KEY", strings.Repeat("k", 32))
	var out bytes.Buffer
	if err := cli.Run(context.Background(), []string{"token", "issue", "--name", "alice", "--scope", "tickets:read"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	claims, err := auth.Verify([]byte(strings.Repeat("k", 32)), strings.TrimSpace(out.String()))
	if err != nil {
		t.Fatal(err)
	}
	if claims.Subject != "admin/alice" || claims.Role != "admin" || claims.Scope != "tickets:read" {
		t.Fatalf("wrong claims: %+v", claims)
	}
}
func TestClientSendsBearerToken(t *testing.T) {
	seen := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = true
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("authorization header %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"projects":[],"tickets":[]}`))
	}))
	defer server.Close()
	t.Setenv("AWF_SERVER", server.URL)
	t.Setenv("AWF_TOKEN", "test-token")
	// Project show exercises the generated API client's shared request editor.
	_ = cli.Run(context.Background(), []string{"project", "show", "example"}, io.Discard, io.Discard)
	if !seen {
		t.Fatal("request not sent")
	}
}
