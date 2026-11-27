package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agency/internal/cli"
	"agency/internal/tickets"
)

func TestClaimCLI(t *testing.T) {
	store, err := tickets.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	created, err := store.Create(context.Background(), tickets.CreateInput{Title: "Claim test"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(authenticatedTestHandler(t, store, ""))
	defer srv.Close()
	t.Setenv("AGENCY_SERVER", srv.URL)
	t.Setenv("PASEO_AGENT_ID", "agent-a")
	t.Setenv("AGENCY_PASEO_HOST_ID", "host-a")
	t.Setenv("AGENCY_PASEO_WORKSPACE_ID", "workspace-a")
	id := strconv.FormatInt(created.ID, 10)
	var out bytes.Buffer
	err = cli.Run(context.Background(), []string{"ticket", "claim", id, "-o", "json"}, &out, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var linked tickets.Ticket
	if err := json.Unmarshal(out.Bytes(), &linked); err != nil {
		t.Fatal(err)
	}
	if linked.Agent == nil || linked.Agent.AgentID != "agent-a" || linked.Agent.HostID != "host-a" || linked.Agent.WorkspaceID != "workspace-a" {
		t.Fatalf("automatic identity: %+v", linked)
	}
	out.Reset()
	err = cli.Run(context.Background(), []string{"ticket", "claim", id, "--agent-id", "agent-b"}, &out, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "409") || out.Len() != 0 {
		t.Fatalf("conflict: %q %v", out.String(), err)
	}
	err = cli.Run(context.Background(), []string{"ticket", "claim", id, "--agent-id", "agent-b", "--handoff"}, &out, io.Discard)
	if err != nil || !strings.Contains(out.String(), "agent_id: agent-b") {
		t.Fatalf("handoff: %q %v", out.String(), err)
	}
	// Host discovery uses Paseo's stable serverId; it never guesses from hostnames or paths.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "paseo"), []byte("#!/bin/sh\nprintf '%s' '{\"serverId\":\"discovered-host\"}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AGENCY_PASEO_HOST_ID", "")
	out.Reset()
	err = cli.Run(context.Background(), []string{"ticket", "claim", id, "--handoff", "-o", "json"}, &out, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &linked); err != nil || linked.Agent.HostID != "discovered-host" {
		t.Fatalf("host discovery: %+v %v", linked, err)
	}
}
