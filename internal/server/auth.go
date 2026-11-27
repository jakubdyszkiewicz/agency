package server

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"agency/internal/auth"
	"agency/internal/tickets"
)

type notFoundKey struct{}

type principalKey struct{}
type principal struct {
	claims auth.Claims
	parts  []string
	actor  string
}

func authenticate(key []byte, store *tickets.Store, next http.Handler) http.Handler {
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
		// A lead credential lives as long as its session: ending the session
		// (stop, replace or a configuration change) makes it unusable at once.
		if c.Role == "project_lead" && (store == nil || store.AuthLead(r.Context(), parts[1], parts[3], c.SessionID) != nil) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, 401, "the lead session has ended")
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
	case "project_lead":
		return len(p) == 4 && p[0] == "project" && p[2] == "lead"
	default:
		return false
	}
}

// scopeRoles lists the roles that may hold each scope. A scope may belong to
// several roles; a project lead holds four of the admin scopes, bounded to its
// project by its subject.
var scopeRoles = map[string][]string{
	"projects:read": {"admin", "project_lead"}, "projects:manage": {"admin"}, "tickets:read": {"admin", "project_lead"},
	"tickets:manage": {"admin", "project_lead"}, "workers:manage": {"admin", "project_lead"}, "guards:approve": {"admin"},
	"ticket:read": {"project_agent"}, "ticket:transition": {"project_agent"}, "ticket:review": {"project_agent"},
	"attachments:read": {"project_agent"}, "attachments:write": {"project_agent"},
}

func validScopes(role, scopes string) bool {
	for _, scope := range strings.Fields(scopes) {
		if !slices.Contains(scopeRoles[scope], role) {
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
	if p.claims.Role == "project_lead" {
		return s.authorizeLead(ctx, r, operation, p)
	}
	if p.claims.Role == "admin" {
		scope := map[string]string{"GetBoard": "tickets:read", "ApplyProject": "projects:manage", "GetProject": "projects:read", "CreateTicket": "tickets:manage", "DeleteTicket": "tickets:manage", "ArchiveTicket": "tickets:manage", "GetTicket": "tickets:read", "ListVerifications": "tickets:read", "GetTicketTrace": "tickets:read", "AcceptTicket": "guards:approve", "ClaimTicket": "workers:manage", "LaunchDispatch": "workers:manage", "BeginDispatch": "workers:manage", "UpdateDispatch": "workers:manage", "TransitionTicket": "tickets:manage", "ListAttachments": "tickets:read", "GetAttachment": "tickets:read", "UploadAttachment": "tickets:manage", "DeleteAttachment": "tickets:manage", "ListReviews": "tickets:read", "GetReview": "tickets:read", "DecideFinding": "guards:approve", "ListPullRequests": "tickets:read", "GetPullRequest": "tickets:read", "ResumePullRequest": "guards:approve", "EditTicket": "tickets:manage", "GetLead": "projects:read", "StartLead": "workers:manage", "StopLead": "workers:manage", "ListQuestions": "tickets:read", "ListTicketQuestions": "tickets:read", "ListTicketMessages": "tickets:read", "AnswerQuestion": "workers:manage", "SendMessage": "workers:manage", "SubmitRetro": "tickets:manage", "ListRetros": "tickets:read", "ListProjectRetros": "tickets:read", "RequestRetros": "tickets:manage"}[operation]
		if operation == "GetBoard" && !hasScope(p.claims.Scope, "projects:read") {
			return ctx, false
		}
		return ctx, scope != "" && hasScope(p.claims.Scope, scope)
	}
	scope := map[string]string{"GetTicket": "ticket:read", "ListVerifications": "ticket:read", "GetTicketTrace": "ticket:read", "TransitionTicket": "ticket:transition", "ListAttachments": "attachments:read", "GetAttachment": "attachments:read", "UploadAttachment": "attachments:write", "DeleteAttachment": "attachments:write", "ListReviews": "ticket:read", "GetReview": "ticket:read", "CreateFinding": "ticket:review", "UpdateFinding": "ticket:review", "DeleteFinding": "ticket:review", "ReplyToFinding": "ticket:review", "SubmitReview": "ticket:review", "ListPullRequests": "ticket:read", "GetPullRequest": "ticket:read", "EscalatePullRequest": "ticket:transition", "ListTicketQuestions": "ticket:read", "ListTicketMessages": "ticket:read", "AskQuestion": "ticket:transition", "SendMessage": "ticket:transition", "SubmitRetro": "ticket:transition"}[operation]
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
	if err != nil && operation == "SubmitRetro" {
		// A released stage agent session that Agency asked for a retro may submit it.
		actor, err = s.store.AuthRetroAgent(ctx, id, p.parts[1], p.parts[5], p.claims.SessionID)
	}
	if err != nil {
		return ctx, false
	}
	p.actor = actor
	return tickets.WithWorkerView(context.WithValue(ctx, principalKey{}, p)), true
}

// leadScopes maps what a project lead may do to the scope it needs. Operations
// not listed, such as applying configuration, approving gates or transitioning
// tickets, are denied.
var leadScopes = map[string]string{
	"GetBoard": "tickets:read", "GetProject": "projects:read", "GetLead": "projects:read",
	"GetTicket": "tickets:read", "ListVerifications": "tickets:read", "GetTicketTrace": "tickets:read", "ListReviews": "tickets:read", "GetReview": "tickets:read",
	"ListPullRequests": "tickets:read", "GetPullRequest": "tickets:read", "ListAttachments": "tickets:read", "GetAttachment": "tickets:read",
	"ListTicketQuestions": "tickets:read", "ListTicketMessages": "tickets:read", "ListQuestions": "tickets:read", "ListRetros": "tickets:read", "ListProjectRetros": "tickets:read",
	"CreateTicket": "tickets:manage", "EditTicket": "tickets:manage", "ArchiveTicket": "tickets:manage", "DeleteTicket": "tickets:manage",
	"UploadAttachment": "tickets:manage", "DeleteAttachment": "tickets:manage",
	"LaunchDispatch": "workers:manage", "AnswerQuestion": "workers:manage", "EscalateQuestion": "workers:manage", "SendMessage": "workers:manage",
}

// authorizeLead lets a project lead reach only its own project. The project of
// a ticket is resolved here from the route, and the store checks it again in
// the write transaction. Anything outside the project reads as not found.
func (s *handler) authorizeLead(ctx context.Context, r *http.Request, operation string, p principal) (context.Context, bool) {
	scope := leadScopes[operation]
	if scope == "" || !hasScope(p.claims.Scope, scope) || (operation == "GetBoard" && !hasScope(p.claims.Scope, "projects:read")) {
		return ctx, false
	}
	project := p.parts[1]
	path := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(path) >= 4 && path[0] == "api" && path[1] == "v1" {
		switch path[2] {
		case "projects":
			if path[3] != project {
				return context.WithValue(ctx, notFoundKey{}, true), false
			}
		case "tickets":
			id, err := strconv.ParseInt(path[3], 10, 64)
			if err != nil || id <= 0 {
				return context.WithValue(ctx, notFoundKey{}, true), false
			}
			owner, err := s.store.TicketProject(ctx, id)
			if err != nil || owner != project {
				return context.WithValue(ctx, notFoundKey{}, true), false
			}
		}
	}
	ctx = tickets.WithProjectScope(ctx, project)
	return tickets.WithActor(ctx, p.claims.Subject), true
}

// caller describes the authenticated principal for questions and messages.
func caller(ctx context.Context) tickets.Caller {
	p, ok := ctx.Value(principalKey{}).(principal)
	if !ok {
		return tickets.Caller{}
	}
	switch p.claims.Role {
	case "admin":
		return tickets.Caller{Role: tickets.RoleAdmin, Subject: p.claims.Subject}
	case "project_lead":
		return tickets.Caller{Role: tickets.RoleLead, Subject: p.claims.Subject, Project: p.parts[1]}
	case "project_agent":
		return tickets.Caller{Role: tickets.RoleWorker, Subject: p.claims.Subject, Project: p.parts[1], Agent: p.parts[5], AgentID: p.actor, Session: p.claims.SessionID}
	}
	return tickets.Caller{}
}

// leadSessionID is the lead session a lead's credential is bound to.
func leadSessionID(ctx context.Context) string {
	if p, ok := ctx.Value(principalKey{}).(principal); ok && p.claims.Role == "project_lead" {
		return p.claims.SessionID
	}
	return ""
}

// leadProject is the project a lead is restricted to.
func leadProject(ctx context.Context) (string, bool) {
	p, ok := ctx.Value(principalKey{}).(principal)
	if !ok || p.claims.Role != "project_lead" {
		return "", false
	}
	return p.parts[1], true
}
