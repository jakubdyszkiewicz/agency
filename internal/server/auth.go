package server

import (
	"context"
	"net/http"
	"strings"

	"awf/internal/auth"
)

type principalKey struct{}
type principal struct {
	claims auth.Claims
	parts  []string
	actor  string
}

func authenticate(key []byte, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := strings.Fields(r.Header.Get("Authorization"))
		if len(h) != 2 || !strings.EqualFold(h[0], "Bearer") {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, 401, "authentication required")
			return
		}
		c, err := auth.Verify(key, h[1])
		if err != nil {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, 401, "invalid token")
			return
		}
		parts, err := auth.ParseSubject(c.Subject)
		if err != nil || !validSubject(c.Role, parts) || !validScopes(c.Role, c.Scope) {
			writeError(w, 401, "invalid token subject")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, principal{claims: c, parts: parts})))
	})
}
func validSubject(role string, p []string) bool {
	switch role {
	case "admin":
		return len(p) == 2 && p[0] == "admin"
	case "project_agent":
		if len(p) != 6 || p[0] != "project" || p[2] != "ticket" || p[4] != "agent" {
			return false
		}
		_, err := auth.TicketID(p[3])
		return err == nil
	default:
		return false
	}
}
func validScopes(role, scopes string) bool {
	allowed := map[string]string{"projects:read": "admin", "projects:manage": "admin", "tickets:read": "admin", "tickets:manage": "admin", "workers:manage": "admin", "guards:approve": "admin", "ticket:read": "project_agent", "ticket:transition": "project_agent", "ticket:review": "project_agent", "attachments:read": "project_agent", "attachments:write": "project_agent"}
	for _, scope := range strings.Fields(scopes) {
		if allowed[scope] != role {
			return false
		}
	}
	return true
}
func hasScope(scopes, wanted string) bool {
	for _, s := range strings.Fields(scopes) {
		if s == wanted {
			return true
		}
	}
	return false
}

func (s *handler) authorize(ctx context.Context, r *http.Request, operation string) (context.Context, bool) {
	p, ok := ctx.Value(principalKey{}).(principal)
	if !ok {
		return ctx, false
	}
	if p.claims.Role == "admin" {
		scope := map[string]string{"GetBoard": "tickets:read", "ApplyProject": "projects:manage", "GetProject": "projects:read", "CreateTicket": "tickets:manage", "DeleteTicket": "tickets:manage", "ArchiveTicket": "tickets:manage", "GetTicket": "tickets:read", "ListVerifications": "tickets:read", "AcceptTicket": "guards:approve", "ClaimTicket": "workers:manage", "LaunchDispatch": "workers:manage", "BeginDispatch": "workers:manage", "UpdateDispatch": "workers:manage", "TransitionTicket": "tickets:manage", "ListAttachments": "tickets:read", "GetAttachment": "tickets:read", "UploadAttachment": "tickets:manage", "DeleteAttachment": "tickets:manage", "ListReviews": "tickets:read", "GetReview": "tickets:read", "DecideFinding": "guards:approve", "ListPullRequests": "tickets:read", "GetPullRequest": "tickets:read", "ResumePullRequest": "guards:approve"}[operation]
		if operation == "GetBoard" && !hasScope(p.claims.Scope, "projects:read") {
			return ctx, false
		}
		return ctx, scope != "" && hasScope(p.claims.Scope, scope)
	}
	scope := map[string]string{"GetTicket": "ticket:read", "ListVerifications": "ticket:read", "TransitionTicket": "ticket:transition", "ListAttachments": "attachments:read", "GetAttachment": "attachments:read", "UploadAttachment": "attachments:write", "DeleteAttachment": "attachments:write", "ListReviews": "ticket:read", "GetReview": "ticket:read", "CreateFinding": "ticket:review", "UpdateFinding": "ticket:review", "DeleteFinding": "ticket:review", "ReplyToFinding": "ticket:review", "SubmitReview": "ticket:review", "ListPullRequests": "ticket:read", "GetPullRequest": "ticket:read", "EscalatePullRequest": "ticket:transition"}[operation]
	if scope == "" || !hasScope(p.claims.Scope, scope) || p.claims.SessionID == "" {
		return ctx, false
	}
	// Match the route's ticket to the signed subject, not a request body field.
	path := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(path) < 4 || path[0] != "api" || path[1] != "v1" || path[2] != "tickets" || path[3] != p.parts[3] {
		return ctx, false
	}
	id, err := auth.TicketID(p.parts[3])
	if err != nil {
		return ctx, false
	}
	actor, err := s.store.AuthAgent(ctx, id, p.parts[1], p.parts[5], p.claims.SessionID)
	if err != nil {
		return ctx, false
	}
	p.actor = actor
	return context.WithValue(ctx, principalKey{}, p), true
}
