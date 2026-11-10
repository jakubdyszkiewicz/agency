package tickets

import (
	"crypto/rand"
	"os"
	"strconv"
	"time"

	"awf/internal/auth"
)

// AgentToken signs a credential for one named ticket agent and runtime binding.
func AgentToken(project string, ticketID int64, name, sessionID string) (string, error) {
	now := time.Now()
	return auth.Sign([]byte(os.Getenv("AWF_SIGNING_KEY")), auth.Claims{
		Issuer: auth.Issuer, Audience: auth.Audience,
		Subject: auth.Subject("project", project, "ticket", strconv.FormatInt(ticketID, 10), "agent", name),
		Role:    "project_agent", Scope: "ticket:read ticket:transition ticket:review attachments:read attachments:write",
		IssuedAt: now.Unix(), ExpiresAt: now.AddDate(1, 0, 0).Unix(), ID: rand.Text(), SessionID: sessionID,
	})
}
