package agentruntime_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"awf/internal/agentruntime"
)

func TestNotificationSendsMessageVerbatimWithoutAmbientSessionEnvironment(t *testing.T) {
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
	// The agent's session supplies AWF_SERVER, AWF_TOKEN and PASEO_AGENT_ID, so
	// the message is delivered as written.
	const message = "Run awf ticket show 3 and awf project show p."
	if err := (agentruntime.Paseo{}).Notify(context.Background(), "host", "target", message); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(messageFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != message {
		t.Fatalf("message was rewritten: %q", data)
	}
}
