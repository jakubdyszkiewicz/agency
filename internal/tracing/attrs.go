package tracing

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel/attribute"
)

// Attribute keys. OpenTelemetry semantic convention names are used where one
// exists; AWF-specific names carry the awf. prefix.
const (
	KeyTicketID         = "awf.ticket.id"
	KeyProject          = "awf.project"
	KeyWorkflow         = "awf.workflow"
	KeyStage            = "awf.stage"
	KeyActor            = "awf.actor"
	KeyActorRole        = "awf.actor.role"
	KeyOperation        = "awf.operation"
	KeyAgentName        = "awf.agent.name"
	KeyPaseoHost        = "awf.paseo.host.id"
	KeyPaseoWorkspace   = "awf.paseo.workspace.id"
	KeyPaseoAgent       = "awf.paseo.agent.id"
	KeyInterrupted      = "awf.interrupted"
	KeyLinkReason       = "awf.link.reason"
	KeyErrorType        = "error.type"
	KeyHTTPMethod       = "http.request.method"
	KeyHTTPRoute        = "http.route"
	KeyURLPath          = "url.path"
	KeyHTTPStatus       = "http.response.status_code"
	KeyCommandLine      = "process.command_line"
	KeyWorkingDirectory = "process.working_directory"
	KeyExitCode         = "process.exit.code"
	KeyServerAddress    = "server.address"
	KeyCheckName        = "awf.check.name"
	KeyCheckIndex       = "awf.check.index"
	KeyCheckStatus      = "awf.check.status"
	KeyCheckTimeoutMS   = "awf.check.timeout_ms"
	KeyAttemptID        = "awf.attempt.id"
	KeyDeliveryAttempt  = "awf.delivery.attempt"
	KeyDeliveryOutcome  = "awf.delivery.outcome"
	KeyDeliveryNext     = "awf.delivery.next_attempt_at"
	KeyDeliveryBackoff  = "awf.delivery.backoff_ms"
	KeyHandoffID        = "awf.handoff.id"
	KeyHandoffPurpose   = "awf.handoff.purpose"
	KeyTransitionFrom   = "awf.transition.from"
	KeyTransitionTo     = "awf.transition.to"
	KeyTransitionResult = "awf.transition.outcome"
	KeyResponseMessage  = "awf.response.message"
	KeyBaseRequested    = "awf.git.base.requested"
	KeyBaseRef          = "awf.git.base.ref"
	KeyBaseCommit       = "awf.git.base.commit"

	// Marks of deferred spans: the processor writes no start for a deferred
	// span and no end for a discarded one. Neither is stored or returned.
	KeyDeferred = "awf.trace.deferred"
	KeyDiscard  = "awf.trace.discard"
	// KeyPrevError carries the previous attempt's error of a delivery, to decide whether
	// a repeated failure is recorded. It is not stored.
	KeyPrevError = "awf.trace.prev_error"

	KeyTicketTitle     = "awf.ticket.title"
	KeyTicketEnd       = "awf.ticket.end_reason"
	KeyStageAgent      = "awf.stage.agent"
	KeyStageEnd        = "awf.stage.end_reason"
	KeyTurnStart       = "awf.turn.start_reason"
	KeyTurnEnd         = "awf.turn.end_reason"
	KeyTurnWake        = "awf.turn.wake_reason"
	KeyWaitFor         = "awf.wait.for"
	KeyWaitEnd         = "awf.wait.end_reason"
	KeyWaitGates       = "awf.wait.gates"
	KeyWaitReview      = "awf.wait.review_id"
	KeyWaitPR          = "awf.wait.pull_request"
	KeyAgentState      = "awf.agent.state"
	KeyAgentPrevious   = "awf.agent.previous_state"
	KeyAgentPermission = "awf.agent.permissions_pending"
	KeyAgentDetail     = "awf.agent.state_detail"
)

// Ticket is the awf.ticket.id attribute.
func Ticket(id int64) attribute.KeyValue { return attribute.Int64(KeyTicketID, id) }

// Actor describes the authenticated subject and role of an API request.
func Actor(subject, role string) []attribute.KeyValue {
	return []attribute.KeyValue{attribute.String(KeyActor, subject), attribute.String(KeyActorRole, role)}
}

// PaseoAgent records the Paseo identity of an agent session; empty parts are left out.
func PaseoAgent(host, workspace, agent string) []attribute.KeyValue {
	var out []attribute.KeyValue
	if host != "" {
		out = append(out, attribute.String(KeyPaseoHost, host))
	}
	if workspace != "" {
		out = append(out, attribute.String(KeyPaseoWorkspace, workspace))
	}
	if agent != "" {
		out = append(out, attribute.String(KeyPaseoAgent, agent))
	}
	return out
}

// String, Int and Bool shorten the attribute constructors for callers.
func String(k, v string) attribute.KeyValue      { return attribute.String(k, v) }
func Int(k string, v int) attribute.KeyValue     { return attribute.Int(k, v) }
func Int64(k string, v int64) attribute.KeyValue { return attribute.Int64(k, v) }
func Bool(k string, v bool) attribute.KeyValue   { return attribute.Bool(k, v) }

type typedError struct {
	err   error
	class string
}

func (e *typedError) Error() string { return e.err.Error() }
func (e *typedError) Unwrap() error { return e.err }

// ErrorType wraps err with a low-cardinality error.type class for End.
func ErrorType(err error, class string) error {
	if err == nil {
		return nil
	}
	return &typedError{err: err, class: class}
}

func errorClass(err error) string {
	var t *typedError
	switch {
	case errors.As(err, &t):
		return t.class
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return "_OTHER"
}

// Attrs converts key-values to stored attributes, for events.
func Attrs(kv []attribute.KeyValue) []Attr { return attrsFrom(kv) }
