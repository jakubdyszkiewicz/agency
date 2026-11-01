package agentruntime_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"awf/internal/agentruntime"
)

func TestHandoffNotificationDoesNotDependOnResumedSessionEnvironment(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses Linux XDG cache convention")
	}
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache with ' quote")
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("PASEO_AGENT_ID", "ambient-parent-must-not-propagate")
	t.Setenv("PASEO_AGENT_CWD", "ambient-cwd-must-not-propagate")
	messageFile := filepath.Join(dir, "message")
	t.Setenv("HANDOFF_TEST_MESSAGE", messageFile)
	script := `#!/bin/sh
if [ -n "$PASEO_AGENT_ID" ] || [ -n "$PASEO_AGENT_CWD" ]; then exit 9; fi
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
	for range 2 { // Refreshing an existing executable is also atomic and repeatable.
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
	// Parse the exact emitted shell words without executing the copied test binary.
	output, err := exec.Command("sh", "-c", "set -- "+command+"; printf '%s\\n' \"$@\"").CombinedOutput()
	if err != nil {
		t.Fatalf("invalid shell command: %s %v", output, err)
	}
	words := strings.Split(strings.TrimSpace(string(output)), "\n")
	expected := filepath.Join(cache, "awf", "handoffs", "handoff", "bin", "awf")
	if len(words) != 6 || words[0] != "AWF_SERVER=http://127.0.0.1:9999" || words[1] != "PASEO_AGENT_ID=target" || words[2] != expected || strings.Join(words[3:], " ") != "ticket show 3" {
		t.Fatalf("resumed invocation lost endpoint, identity, path, or arguments: %#v", words)
	}
	info, err := os.Stat(expected)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0700 {
		t.Fatalf("wrong executable permissions: %v", info.Mode())
	}
}
