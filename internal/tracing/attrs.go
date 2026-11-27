package tracing

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel/attribute"
)

// Attribute keys. OpenTelemetry semantic convention names are used where one
// exists; Agency-specific names carry the agency. prefix.
const (
	KeyTicketID         = "agency.ticket.id"
	KeyProject          = "agency.project"
	KeyWorkflow         = "agency.workflow"
	KeyStage            = "agency.stage"
	KeyActor            = "agency.actor"
	KeyActorRole        = "agency.actor.role"
	KeyOperation        = "agency.operation"
	KeyAgentName        = "agency.agent.name"
	KeyPaseoHost        = "agency.paseo.host.id"
	KeyPaseoWorkspace   = "agency.paseo.workspace.id"
	KeyPaseoAgent       = "agency.paseo.agent.id"
	KeyInterrupted      = "agency.interrupted"
	KeyLinkReason       = "agency.link.reason"
	KeyErrorType        = "error.type"
	KeyHTTPMethod       = "http.request.method"
	KeyHTTPRoute        = "http.route"
	KeyURLPath          = "url.path"
	KeyHTTPStatus       = "http.response.status_code"
	KeyCommandLine      = "process.command_line"
	KeyWorkingDirectory = "process.working_directory"
	KeyExitCode         = "process.exit.code"
	KeyServerAddress    = "server.address"
	KeyCheckName        = "agency.check.name"
	KeyCheckIndex       = "agency.check.index"
	KeyCheckStatus      = "agency.check.status"
	KeyCheckTimeoutMS   = "agency.check.timeout_ms"
	KeyAttemptID        = "agency.attempt.id"
	KeyDeliveryAttempt  = "agency.delivery.attempt"
	KeyDeliveryOutcome  = "agency.delivery.outcome"
	KeyDeliveryNext     = "agency.delivery.next_attempt_at"
	KeyDeliveryBackoff  = "agency.delivery.backoff_ms"
	KeyHandoffID        = "agency.handoff.id"
	KeyHandoffPurpose   = "agency.handoff.purpose"
	KeyTransitionFrom   = "agency.transition.from"
	KeyTransitionTo     = "agency.transition.to"
	KeyTransitionResult = "agency.transition.outcome"
	KeyResponseMessage  = "agency.response.message"
	KeyBaseRequested    = "agency.git.base.requested"
	KeyBaseRef          = "agency.git.base.ref"
	KeyBaseCommit       = "agency.git.base.commit"

	// Marks of deferred spans: the processor writes no start for a deferred
	// span and no end for a discarded one. Neither is stored or returned.
	KeyDeferred = "agency.trace.deferred"
	KeyDiscard  = "agency.trace.discard"
	// KeyPrevError carries the previous attempt's error of a delivery, to decide whether
	// a repeated failure is recorded. It is not stored.
	KeyPrevError = "agency.trace.prev_error"

	KeyTicketTitle     = "agency.ticket.title"
	KeyTicketEnd       = "agency.ticket.end_reason"
	KeyStageAgent      = "agency.stage.agent"
	KeyStageEnd        = "agency.stage.end_reason"
	KeyTurnStart       = "agency.turn.start_reason"
	KeyTurnEnd         = "agency.turn.end_reason"
	KeyTurnWake        = "agency.turn.wake_reason"
	KeyWaitFor         = "agency.wait.for"
	KeyWaitEnd         = "agency.wait.end_reason"
	KeyWaitGates       = "agency.wait.gates"
	KeyWaitReview      = "agency.wait.review_id"
	KeyWaitPR          = "agency.wait.pull_request"
	KeyAgentState      = "agency.agent.state"
	KeyAgentPrevious   = "agency.agent.previous_state"
	KeyAgentPermission = "agency.agent.permissions_pending"
	KeyAgentDetail     = "agency.agent.state_detail"
)

// Ticket is the agency.ticket.id attribute.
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
