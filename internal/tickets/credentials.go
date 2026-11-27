package tickets

import (
	"crypto/rand"
	"os"
	"strconv"
	"time"

	"agency/internal/auth"
)

// AgentToken signs a credential for one named ticket agent and runtime binding.
func AgentToken(project string, ticketID int64, name, sessionID string) (string, error) {
	now := time.Now()
	return auth.Sign([]byte(os.Getenv("AGENCY_SIGNING_KEY")), auth.Claims{
		Issuer: auth.Issuer, Audience: auth.Audience,
		Subject: auth.Subject("project", project, "ticket", strconv.FormatInt(ticketID, 10), "agent", name),
		Role:    "project_agent", Scope: "ticket:read ticket:transition ticket:review attachments:read attachments:write",
		IssuedAt: now.Unix(), ExpiresAt: now.AddDate(1, 0, 0).Unix(), ID: rand.Text(), SessionID: sessionID,
	})
}

// LeadScopes are the scopes of a project lead credential. The lead gets no
// scope of its own; the project boundary is enforced by its subject.
const LeadScopes = "projects:read tickets:read tickets:manage workers:manage"

// LeadToken signs a credential for a project's lead session. It is bound to the
// session, so ending the session makes the token unusable.
func LeadToken(project, agentName, sessionID string) (string, error) {
	now := time.Now()
	return auth.Sign([]byte(os.Getenv("AGENCY_SIGNING_KEY")), auth.Claims{
		Issuer: auth.Issuer, Audience: auth.Audience,
		Subject: auth.Subject("project", project, "lead", agentName),
		Role:    "project_lead", Scope: LeadScopes,
		IssuedAt: now.Unix(), ExpiresAt: now.AddDate(1, 0, 0).Unix(), ID: rand.Text(), SessionID: sessionID,
	})
}
