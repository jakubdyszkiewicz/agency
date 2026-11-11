package tickets

import "context"

type scopeKey struct{}

// WithProjectScope restricts store operations on existing tickets to one
// project. A project lead's requests carry it; tickets in other projects read
// as not found, so their existence is not disclosed.
func WithProjectScope(ctx context.Context, project string) context.Context {
	return context.WithValue(ctx, scopeKey{}, project)
}

// ProjectScope returns the project a request is restricted to, if any.
func ProjectScope(ctx context.Context) (string, bool) {
	s, ok := ctx.Value(scopeKey{}).(string)
	return s, ok
}

type workerViewKey struct{}

// WithWorkerView marks a request made by a ticket's worker. Workers are kept
// from details about other agents, such as the raw error of a failed delivery
// to the project lead, which may name the lead's runtime session.
func WithWorkerView(ctx context.Context) context.Context {
	return context.WithValue(ctx, workerViewKey{}, true)
}

func workerView(ctx context.Context) bool {
	v, _ := ctx.Value(workerViewKey{}).(bool)
	return v
}

// checkProjectScope runs inside the write transaction of an operation on t.
func checkProjectScope(ctx context.Context, t Ticket) error {
	if scope, ok := ProjectScope(ctx); ok && t.Project != scope {
		return ErrNotFound
	}
	return nil
}

// actorSubject is the authenticated subject recorded as the author of a write,
// or empty when the caller is unknown.
func actorSubject(ctx context.Context) string {
	s, _ := ctx.Value(actorKey{}).(string)
	return s
}

// Role is the kind of principal that takes part in questions and messages.
type Role string

const (
	RoleAdmin  Role = "admin"
	RoleLead   Role = "lead"
	RoleWorker Role = "worker"
)

// Caller identifies who asks, answers or sends. The server fills it from the
// verified token; clients never supply any of its fields.
type Caller struct {
	Role    Role
	Subject string
	// Project is the lead's project (RoleLead) or the worker's (RoleWorker).
	Project string
	// Agent, AgentID and Session identify a worker's named agent, runtime
	// session and credential binding.
	Agent, AgentID, Session string
}

func (c Caller) label() string {
	switch c.Role {
	case RoleLead:
		return "the project lead"
	case RoleWorker:
		return "the " + c.Agent + " agent"
	}
	return "an admin"
}
