package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"agency/internal/api"
	"agency/internal/apimapping"
	"agency/internal/tickets"
	"agency/internal/tracing"
	"agency/internal/workflow"
)

type handler struct {
	store          *tickets.Store
	agentServerURL string
	agents         tickets.AgentObserver
	idleGrace      time.Duration
	trace          *tracing.Recorder
}

// Option configures NewAuthenticated.
type Option func(*handler)

// WithIdleGrace sets how long a ticket's agent stays idle before the ticket
// awaits input; the default is tickets.IdleGrace.
func WithIdleGrace(d time.Duration) Option { return func(h *handler) { h.idleGrace = d } }

var _ api.StrictServerInterface = (*handler)(nil)

// NewAuthenticated enforces JWT authentication for all API requests. Ticket
// statuses use the agents observer for runtime state; it may be nil.
func NewAuthenticated(store *tickets.Store, agentServerURL string, key []byte, agents tickets.AgentObserver, opts ...Option) http.Handler {
	h := &handler{store: store, agentServerURL: agentServerURL, agents: agents, idleGrace: tickets.IdleGrace}
	for _, opt := range opts {
		opt(h)
	}
	middleware := func(next api.StrictHandlerFunc, operation string) api.StrictHandlerFunc {
		return func(ctx context.Context, w http.ResponseWriter, r *http.Request, request interface{}) (interface{}, error) {
			ctx, ok := h.authorize(ctx, r, operation)
			if !ok {
				if missing, _ := ctx.Value(notFoundKey{}).(bool); missing {
					writeError(w, http.StatusNotFound, "not found")
					return nil, nil
				}
				writeError(w, http.StatusForbidden, "forbidden")
				return nil, nil
			}
			if p, ok := ctx.Value(principalKey{}).(principal); ok && p.claims.Role == "admin" {
				ctx = tickets.WithActor(ctx, p.claims.Subject)
			}
			pr, _ := ctx.Value(principalKey{}).(principal)
			ctx, traced := h.startRequestSpan(ctx, r, operation, pr, true)
			if budget := WriteBudget(operation); budget > 0 {
				_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(budget))
			}
			response, err := next(ctx, w, r, request)
			if traced != nil {
				traced.err = err
			}
			if p, ok := ctx.Value(principalKey{}).(principal); ok && r.Method != http.MethodGet && r.Method != http.MethodHead {
				slog.Info("authorized API mutation", "subject", p.claims.Subject, "role", p.claims.Role, "operation", operation, "path", r.URL.Path, "failed", err != nil)
			}
			return response, err
		}
	}
	strict := api.NewStrictHandlerWithOptions(h, []api.StrictMiddlewareFunc{middleware}, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) {
			writeError(w, 400, "invalid JSON: "+err.Error())
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) { storeError(w, err) },
	})
	router := api.HandlerWithOptions(strict, api.StdHTTPServerOptions{Middlewares: []api.MiddlewareFunc{requestValidation()}, ErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) {
		writeError(w, http.StatusBadRequest, err.Error())
	}})
	return traceRequests(authenticate(key, store, router))
}

// ticket maps a ticket to the API with its derived status.
func (s *handler) ticket(v tickets.Ticket) api.Ticket {
	v.ApplyStatusWithGrace(s.agents, time.Now(), s.idleGrace)
	return apimapping.ToTicket(v)
}

func positiveID(value, message string) (int64, error) {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%w: %s", tickets.ErrInvalid, message)
	}
	return id, nil
}
func ticketID(value string) (int64, error) {
	return positiveID(value, "ticket ID must be a positive integer")
}
func (s *handler) GetBoard(ctx context.Context, r api.GetBoardRequestObject) (api.GetBoardResponseObject, error) {
	archived := r.Params.IncludeArchived != nil && *r.Params.IncludeArchived
	v, e := s.store.BoardWithArchived(ctx, archived)
	if e != nil {
		return nil, e
	}
	if project, ok := leadProject(ctx); ok {
		v = v.ForProject(project)
	}
	return api.GetBoard200JSONResponse(api.Board{Projects: apimapping.PtrSlice(apimapping.MapSlice(v.Projects, apimapping.ToConfig)), Tickets: apimapping.PtrSlice(apimapping.MapSlice(v.Tickets, s.ticket)), Leads: apimapping.PtrSlice(apimapping.MapSlice(v.Leads, apimapping.ToLeadState))}), nil
}
func (s *handler) ApplyProject(ctx context.Context, r api.ApplyProjectRequestObject) (api.ApplyProjectResponseObject, error) {
	config := apimapping.FromConfig(*r.Body)
	v, e := s.store.Apply(ctx, config)
	if e != nil {
		return nil, e
	}
	if v.EndedLead != nil {
		stopLeadAgent(*v.EndedLead)
	}
	return api.ApplyProject200JSONResponse(api.ApplyResult{Project: v.Project, Changed: v.Changed}), nil
}
func (s *handler) GetProject(ctx context.Context, r api.GetProjectRequestObject) (api.GetProjectResponseObject, error) {
	v, e := s.store.Project(ctx, r.Project)
	if e != nil {
		return nil, e
	}
	return api.GetProject200JSONResponse(apimapping.ToConfig(v)), nil
}
func (s *handler) CreateTicket(ctx context.Context, r api.CreateTicketRequestObject) (api.CreateTicketResponseObject, error) {
	in := tickets.CreateInput{Title: r.Body.Title, Description: r.Body.Description, Project: r.Body.Project, Workflow: r.Body.Workflow}
	if project, ok := leadProject(ctx); ok && in.Project == "" {
		// A lead's tickets belong to its own project unless it names another,
		// which the store refuses.
		in.Project = project
	}
	if e := in.Validate(); e != nil {
		return nil, e
	}
	v, e := s.store.Create(ctx, in)
	if e != nil {
		return nil, e
	}
	tracing.SetTicket(ctx, v.ID)
	return api.CreateTicket201JSONResponse(s.ticket(v)), nil
}
func (s *handler) DeleteTicket(ctx context.Context, r api.DeleteTicketRequestObject) (api.DeleteTicketResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	if e = s.store.Delete(ctx, id); e != nil {
		return nil, e
	}
	return api.DeleteTicket204Response{}, nil
}
func (s *handler) GetTicket(ctx context.Context, r api.GetTicketRequestObject) (api.GetTicketResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.Get(ctx, id)
	if e != nil {
		return nil, e
	}
	return api.GetTicket200JSONResponse(s.ticket(v)), nil
}
func (s *handler) ListVerifications(ctx context.Context, r api.ListVerificationsRequestObject) (api.ListVerificationsResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.Verifications(ctx, id)
	if e != nil {
		return nil, e
	}
	return api.ListVerifications200JSONResponse(apimapping.MapSlice(v, apimapping.ToVerificationResult)), nil
}
func (s *handler) AcceptTicket(ctx context.Context, r api.AcceptTicketRequestObject) (api.AcceptTicketResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.Accept(ctx, id, r.Body.ApprovalId)
	if e != nil {
		return nil, e
	}
	return api.AcceptTicket200JSONResponse(api.Acceptance{Approval: apimapping.ToGate(v.Approval), Changed: v.Changed}), nil
}
func (s *handler) ArchiveTicket(ctx context.Context, r api.ArchiveTicketRequestObject) (api.ArchiveTicketResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.Archive(ctx, id, r.Params.Force != nil && *r.Params.Force)
	if e != nil {
		return nil, e
	}
	return api.ArchiveTicket200JSONResponse(api.ArchiveResult{Ticket: s.ticket(v.Ticket), Changed: v.Changed, WorkspaceArchive: api.WorkspaceArchiveResult{Status: v.WorkspaceArchive.Status, Error: apimapping.Opt(v.WorkspaceArchive.Error), DirectoryLeftBehind: apimapping.Opt(v.WorkspaceArchive.DirectoryLeftBehind), DirectoryLeftBehindReason: apimapping.Opt(v.WorkspaceArchive.DirectoryLeftBehindReason)}}), nil
}
func (s *handler) ClaimTicket(ctx context.Context, r api.ClaimTicketRequestObject) (api.ClaimTicketResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	in := r.Body
	v, e := s.store.Claim(ctx, id, tickets.ClaimInput{Runtime: string(in.Runtime), HostID: in.HostId, WorkspaceID: in.WorkspaceId, AgentID: in.AgentId, Handoff: in.Handoff, DispatchID: in.DispatchId})
	if e != nil {
		return nil, e
	}
	return api.ClaimTicket200JSONResponse(s.ticket(v)), nil
}
func (s *handler) BeginDispatch(ctx context.Context, r api.BeginDispatchRequestObject) (api.BeginDispatchResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.BeginDispatch(ctx, id)
	if e != nil {
		return nil, e
	}
	return api.BeginDispatch201JSONResponse(api.Dispatch{Id: v.ID, Ticket: s.ticket(v.Ticket), Project: apimapping.ToConfig(v.Project)}), nil
}
func (s *handler) UpdateDispatch(ctx context.Context, r api.UpdateDispatchRequestObject) (api.UpdateDispatchResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	if e = s.store.UpdateDispatch(ctx, id, r.Dispatch, string(r.Body.Status), r.Body.Error); e != nil {
		return nil, e
	}
	return api.UpdateDispatch204Response{}, nil
}
func (s *handler) TransitionTicket(ctx context.Context, r api.TransitionTicketRequestObject) (api.TransitionTicketResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	var v tickets.Ticket
	if p, ok := ctx.Value(principalKey{}).(principal); ok && p.claims.Role == "admin" {
		ctx = tickets.WithActor(ctx, p.claims.Subject)
	}
	if p, ok := ctx.Value(principalKey{}).(principal); ok && p.claims.Role == "project_agent" {
		v, e = s.store.TransitionAsBound(ctx, id, "", p.actor, p.parts[1], p.parts[5], p.claims.SessionID)
	} else {
		actor := ""
		if r.Body.AgentId != nil {
			actor = *r.Body.AgentId
		}
		v, e = s.store.TransitionAs(ctx, id, "", actor)
	}
	if e != nil {
		return nil, e
	}
	return api.TransitionTicket200JSONResponse(s.ticket(v)), nil
}

func storeError(w http.ResponseWriter, err error) {
	var tooLarge attachmentTooLarge
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, err.Error())
		return
	}
	var dispatchFailure *dispatchError
	if errors.As(err, &dispatchFailure) {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	var failure *tickets.VerificationFailure
	if errors.As(err, &failure) {
		writeJSON(w, http.StatusUnprocessableEntity, api.VerificationError{Error: failure.Error(), Verification: apimapping.ToVerificationResult(failure.Result)})
		return
	}
	switch {
	case errors.Is(err, tracing.ErrUnavailable):
		writeError(w, 503, err.Error())
	case errors.Is(err, tickets.ErrInvalid):
		writeError(w, 400, err.Error())
	case errors.Is(err, tickets.ErrForbidden):
		writeError(w, 403, err.Error())
	case errors.Is(err, tickets.ErrNotFound), errors.Is(err, tickets.ErrProjectNotFound), errors.Is(err, tickets.ErrNoLead):
		writeError(w, 404, err.Error())
	case errors.Is(err, tickets.ErrConflict), errors.Is(err, tickets.ErrAgentConflict), errors.Is(err, tickets.ErrDispatchConflict), errors.Is(err, tickets.ErrVerificationBusy), errors.Is(err, tickets.ErrLeadConflict), errors.Is(err, tickets.ErrRetrosPending):
		writeError(w, 409, err.Error())
	default:
		slog.Error("database operation", "error", err)
		writeError(w, 500, "database operation failed")
	}
}

// WriteBudget is how long an operation that waits on the runtime may take to
// respond, beyond the server's default write timeout; zero keeps the default.
// The CLI waits as long for the operations it calls.
func WriteBudget(operation string) time.Duration {
	switch operation {
	case "TransitionTicket":
		return workflow.MaxTransitionDuration
	case "LaunchDispatch", "SubmitReview":
		return workflow.MaxVerificationDuration + 30*time.Second
	case "ArchiveTicket":
		return tickets.WorkspaceArchiveTimeout + 30*time.Second
	case "StartLead":
		// Stopping a replaced lead, preparing the workspace, launching the agent
		// and delivering its instructions are separate Paseo calls.
		return leadStartBudget
	case "StopLead", "ApplyProject":
		// Both may stop the ended lead's agent.
		return leadStopTimeout + 30*time.Second
	}
	return 0
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, api.Error{Error: message})
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
