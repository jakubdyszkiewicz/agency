package agentruntime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakePaseo(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "paseo"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func TestLaunchLeadGivesTheLeadAWFSettingsAndNoPaseoCredentials(t *testing.T) {
	log := filepath.Join(t.TempDir(), "args")
	t.Setenv("TEST_ARGS", log)
	t.Setenv("PASEO_PASSWORD", "ambient")
	t.Setenv("AWF_SERVER_PASEO_PASSWORD", "daemon-secret")
	fakePaseo(t, "#!/bin/sh\ncase \"$1\" in\nrun) printf '%s\\n' \"$@\" > \"$TEST_ARGS\"; printf '{\"agentId\":\"lead-session\"}' ;;\n*) exit 1 ;;\nesac\n")
	agent, err := (Paseo{}).LaunchLead(context.Background(), LeadRequest{
		Project: "project", AgentName: "lead", SessionID: "session-1", ServerURL: "http://awf:8080", Token: "lead-credential", Prompt: "wait",
		Provider: "mock", Model: "m", Mode: "load-test",
	}, Workspace{ID: "main-workspace", HostID: "host"})
	if err != nil || agent.ID != "lead-session" {
		t.Fatalf("launch: %+v %v", agent, err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	args := "\n" + string(data)
	for _, want := range []string{"\n--workspace\nmain-workspace\n", "\n--env\nAWF_SERVER=http://awf:8080\n", "\n--env\nAWF_TOKEN=lead-credential\n",
		"\n--label\nawf-project=project\n", "\n--label\nawf-lead=session-1\n", "\n--label\nawf-server=http://awf:8080\n", "\n--label\nawf-agent=lead\n", "\n--mode\nload-test\n"} {
		if !strings.Contains(args, want) {
			t.Fatalf("missing %q in %s", want, args)
		}
	}
	for _, forbidden := range []string{"PASEO_HOST", "PASEO_PASSWORD", "daemon-secret", "ambient", "AWF_PASEO", "worktree", "--new-branch", "--isolation"} {
		if strings.Contains(args, forbidden) {
			t.Fatalf("the lead launch carries %q: %s", forbidden, args)
		}
	}
}

func TestFindLeadAgentUsesTheSessionLabel(t *testing.T) {
	log := filepath.Join(t.TempDir(), "args")
	t.Setenv("TEST_ARGS", log)
	fakePaseo(t, "#!/bin/sh\ncase \"$1\" in\nstatus) printf '{\"serverId\":\"host\"}' ;;\nls) printf '%s\\n' \"$@\" > \"$TEST_ARGS\"; printf '[{\"id\":\"found\"}]' ;;\n*) exit 1 ;;\nesac\n")
	id, err := (Paseo{}).FindLeadAgent(context.Background(), "host", "session-9")
	if err != nil || id != "found" {
		t.Fatalf("find: %q %v", id, err)
	}
	data, _ := os.ReadFile(log)
	if !strings.Contains(string(data), "awf-lead=session-9") {
		t.Fatalf("label filter: %s", data)
	}
}

func TestLeadNotificationNamesTheServerAndKeepsPaseoOutOfTheCommand(t *testing.T) {
	log := filepath.Join(t.TempDir(), "message")
	t.Setenv("TEST_MESSAGE", log)
	fakePaseo(t, "#!/bin/sh\ncase \"$1\" in\nstatus) printf '{\"serverId\":\"host\"}' ;;\ninspect) printf '{\"Id\":\"lead\",\"Archived\":false}' ;;\nsend) for a in \"$@\"; do last=\"$a\"; done; printf '%s' \"$last\" > \"$TEST_MESSAGE\"; printf '{}' ;;\n*) exit 1 ;;\nesac\n")
	if err := (Paseo{}).NotifyLeadWithCLI(context.Background(), "host", "lead", "http://awf:8080", "run awf ticket show 3 and awf project show p"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(log)
	text := string(data)
	if !strings.Contains(text, "AWF_SERVER='http://awf:8080' awf ticket show 3") || !strings.Contains(text, "AWF_SERVER='http://awf:8080' awf project show p") || strings.Contains(text, "PASEO_AGENT_ID") {
		t.Fatalf("message: %s", text)
	}
}
