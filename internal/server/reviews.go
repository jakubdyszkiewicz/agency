package server

import (
	"context"

	"agency/internal/api"
	"agency/internal/apimapping"
	"agency/internal/tickets"
)

// reviewActor describes the caller. Admins and project agents are different
// principals; the role in a review is derived from the agent's name.
func reviewActor(ctx context.Context) tickets.ReviewActor {
	p, ok := ctx.Value(principalKey{}).(principal)
	if !ok {
		return tickets.ReviewActor{}
	}
	if p.claims.Role == "admin" {
		return tickets.ReviewActor{Subject: p.claims.Subject, Admin: true}
	}
	if p.claims.Role != "project_agent" {
		return tickets.ReviewActor{Subject: p.claims.Subject}
	}
	return tickets.ReviewActor{Subject: p.claims.Subject, Agent: p.parts[5]}
}

func (s *handler) ListReviews(ctx context.Context, r api.ListReviewsRequestObject) (api.ListReviewsResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.Reviews(ctx, id)
	if e != nil {
		return nil, e
	}
	return api.ListReviews200JSONResponse(apimapping.MapSlice(v, apimapping.ToReview)), nil
}

func (s *handler) GetReview(ctx context.Context, r api.GetReviewRequestObject) (api.GetReviewResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.Review(ctx, id, r.Review)
	if e != nil {
		return nil, e
	}
	return api.GetReview200JSONResponse(apimapping.ToReview(v)), nil
}

func (s *handler) CreateFinding(ctx context.Context, r api.CreateFindingRequestObject) (api.CreateFindingResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	b := r.Body
	v, e := s.store.CreateFinding(ctx, id, r.Review, reviewActor(ctx), tickets.FindingInput{Severity: string(b.Severity), File: value(b.File), Line: intValue(b.Line), Title: b.Title, Body: b.Body})
	if e != nil {
		return nil, e
	}
	return api.CreateFinding201JSONResponse(apimapping.ToFinding(v)), nil
}

func intValue(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func (s *handler) UpdateFinding(ctx context.Context, r api.UpdateFindingRequestObject) (api.UpdateFindingResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	b := r.Body
	patch := tickets.FindingPatch{File: b.File, Line: b.Line, Title: b.Title, Body: b.Body}
	if b.Severity != nil {
		severity := string(*b.Severity)
		patch.Severity = &severity
	}
	v, e := s.store.UpdateFinding(ctx, id, r.Review, r.Finding, reviewActor(ctx), patch)
	if e != nil {
		return nil, e
	}
	return api.UpdateFinding200JSONResponse(apimapping.ToFinding(v)), nil
}

func (s *handler) DeleteFinding(ctx context.Context, r api.DeleteFindingRequestObject) (api.DeleteFindingResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	if e = s.store.DeleteFinding(ctx, id, r.Review, r.Finding, reviewActor(ctx)); e != nil {
		return nil, e
	}
	return api.DeleteFinding204Response{}, nil
}

func (s *handler) ReplyToFinding(ctx context.Context, r api.ReplyToFindingRequestObject) (api.ReplyToFindingResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.ReplyToFinding(ctx, id, r.Review, r.Finding, reviewActor(ctx), tickets.ReplyInput{Action: string(r.Body.Action), Message: value(r.Body.Message)})
	if e != nil {
		return nil, e
	}
	return api.ReplyToFinding200JSONResponse(apimapping.ToFinding(v)), nil
}

func (s *handler) SubmitReview(ctx context.Context, r api.SubmitReviewRequestObject) (api.SubmitReviewResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.SubmitReview(ctx, id, r.Review, reviewActor(ctx), value(r.Body.Summary))
	if e != nil {
		return nil, e
	}
	return api.SubmitReview200JSONResponse(apimapping.ToReview(v)), nil
}

func (s *handler) DecideFinding(ctx context.Context, r api.DecideFindingRequestObject) (api.DecideFindingResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.DecideFinding(ctx, id, r.Review, r.Finding, reviewActor(ctx), string(r.Body.Decision), value(r.Body.Message))
	if e != nil {
		return nil, e
	}
	return api.DecideFinding200JSONResponse(apimapping.ToReview(v)), nil
}
