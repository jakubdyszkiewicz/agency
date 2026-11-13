package cli_test

import (
	"encoding/base64"
	"os"
	"os/exec"
	"regexp"
	"testing"
)

// logLine matches the server's log lines, which drown the test failures.
var logLine = regexp.MustCompile(`(?m)^\d{4}/\d{2}/\d{2} .*\n`)

// TestPackageIgnoresAgentSession runs this package's other tests inside a
// simulated AWF agent session: the variables AWF and Paseo give agents, plus
// every other AWF or Paseo variable the CLI reads. The tests must pass there
// as they do in a clean environment. The nested run skips this test.
func TestPackageIgnoresAgentSession(t *testing.T) {
	// auth.Peek reads claims without verifying the signature, so an unsigned
	// project lead token is enough to switch the CLI into lead behaviour.
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"awf","aud":"awf-api","sub":"project/example-project/lead/lead","role":"project_lead","scope":"tickets:read tickets:manage","iat":1,"exp":9999999999,"jti":"session"}`))
	token := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + payload + ".c2lnbmF0dXJl"
	session := map[string]string{
		"AWF_TOKEN":                        token,
		"AWF_SERVER":                       "http://127.0.0.1:1", // unreachable: never a real server
		"AWF_DISPATCH_ID":                  "session-dispatch",
		"AWF_PASEO_HOST_ID":                "session-host",
		"AWF_PASEO_WORKSPACE_ID":           "session-workspace",
		"AWF_SIGNING_KEY":                  "session-signing-key-that-is-32-bytes-or-more",
		"AWF_SERVER_ADDR":                  "127.0.0.1:1",
		"AWF_SERVER_ADVERTISED_URL":        "http://127.0.0.1:1",
		"AWF_SERVER_AGENT_IDLE_GRACE":      "invalid",
		"AWF_SERVER_AGENT_STATE_INTERVAL":  "invalid",
		"AWF_SERVER_DB_PATH":               "/nonexistent/awf.db",
		"AWF_SERVER_GITHUB_POLL_INTERVAL":  "invalid",
		"AWF_SERVER_GITHUB_TOKEN":          "session-github-token",
		"AWF_SERVER_GITHUB_TOKEN_FILE":     "/nonexistent/github-token",
		"AWF_SERVER_RETRO_NOTIFY_DELAY":    "invalid",
		"AWF_SERVER_RETRO_ARCHIVE_TIMEOUT": "invalid",
		"AWF_SERVER_PASEO_HOST":            "127.0.0.1:1",
		"AWF_SERVER_PASEO_PASSWORD":        "session-password",
		"PASEO_AGENT_ID":                   "session-agent",
		"PASEO_AGENT_CWD":                  "/nonexistent",
		"PASEO_HOST":                       "127.0.0.1:1",
		"PASEO_PASSWORD":                   "session-password",
	}
	env := os.Environ()
	for name, value := range session {
		env = append(env, name+"="+value)
	}
	cmd := exec.Command(os.Args[0], "-test.count=1", "-test.skip=^TestPackageIgnoresAgentSession$")
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tests fail inside an agent session: %v\n%s", err, logLine.ReplaceAll(out, nil))
	}
}
