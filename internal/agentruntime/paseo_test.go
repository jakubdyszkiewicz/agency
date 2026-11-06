package agentruntime_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"awf/internal/agentruntime"
)

func TestHandoffNotificationDoesNotDependOnResumedSessionEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PASEO_AGENT_ID", "ambient-parent-must-not-propagate")
	t.Setenv("PASEO_AGENT_CWD", "ambient-cwd-must-not-propagate")
	t.Setenv("PASEO_HOME", "/unwanted/paseo/home")
	t.Setenv("PASEO_HOST", "wrong:1")
	t.Setenv("PASEO_PASSWORD", "wrong-password")
	t.Setenv("AWF_SERVER_PASEO_HOST", "paseo.example:6767")
	t.Setenv("AWF_SERVER_PASEO_PASSWORD", "server-password")
	messageFile := filepath.Join(dir, "message")
	t.Setenv("HANDOFF_TEST_MESSAGE", messageFile)
	script := `#!/bin/sh
if [ -n "$PASEO_AGENT_ID" ] || [ -n "$PASEO_AGENT_CWD" ]; then exit 9; fi
if [ -n "$PASEO_HOME" ] || [ "$PASEO_HOST" != 'paseo.example:6767' ] || [ "$PASEO_PASSWORD" != 'server-password' ]; then exit 10; fi
case "$1" in
 status) printf '{"serverId":"host"}';;
 inspect) printf '{"Id":"target","Archived":false}';;
 send)
  for arg in "$@"; do last="$arg"; done
  printf '%s' "$last" > "$HANDOFF_TEST_MESSAGE"
  printf '{}';;
 *) exit 8;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "paseo"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	p := agentruntime.Paseo{}
	for range 2 {
		if err := p.NotifyWithCLI(context.Background(), "host", "target", "handoff", "http://127.0.0.1:9999", "awf ticket show 3"); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(messageFile)
	if err != nil {
		t.Fatal(err)
	}
	_, command, ok := strings.Cut(string(data), "\n\n")
	if !ok {
		t.Fatalf("missing command: %s", data)
	}
	// Parse the exact emitted shell words without executing the CLI.
	output, err := exec.Command("sh", "-c", "set -- "+command+"; printf '%s\\n' \"$@\"").CombinedOutput()
	if err != nil {
		t.Fatalf("invalid shell command: %s %v", output, err)
	}
	words := strings.Split(strings.TrimSpace(string(output)), "\n")
	if len(words) != 6 || words[0] != "AWF_SERVER=http://127.0.0.1:9999" || words[1] != "PASEO_AGENT_ID=target" || words[2] != "awf" || strings.Join(words[3:], " ") != "ticket show 3" {
		t.Fatalf("resumed invocation lost endpoint, identity, path, or arguments: %#v", words)
	}
}
