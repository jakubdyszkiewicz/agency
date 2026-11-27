package server

import (
	"context"

	"agency/internal/api"
	"agency/internal/apimapping"
)

func (s *handler) ListPullRequests(ctx context.Context, r api.ListPullRequestsRequestObject) (api.ListPullRequestsResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.PullRequests(ctx, id)
	if e != nil {
		return nil, e
	}
	return api.ListPullRequests200JSONResponse(apimapping.MapSlice(v, apimapping.ToPullRequestSummary)), nil
}

func (s *handler) GetPullRequest(ctx context.Context, r api.GetPullRequestRequestObject) (api.GetPullRequestResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.PullRequest(ctx, id, r.Pr)
	if e != nil {
		return nil, e
	}
	return api.GetPullRequest200JSONResponse(apimapping.ToPullRequest(v)), nil
}

func (s *handler) EscalatePullRequest(ctx context.Context, r api.EscalatePullRequestRequestObject) (api.EscalatePullRequestResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.EscalatePullRequest(ctx, id, r.Pr, reviewActor(ctx), r.Body.Message)
	if e != nil {
		return nil, e
	}
	return api.EscalatePullRequest200JSONResponse(apimapping.ToPullRequestSummary(v)), nil
}

func (s *handler) ResumePullRequest(ctx context.Context, r api.ResumePullRequestRequestObject) (api.ResumePullRequestResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.ResumePullRequest(ctx, id, r.Pr, reviewActor(ctx), intValue(r.Body.Rounds), value(r.Body.Message))
	if e != nil {
		return nil, e
	}
	return api.ResumePullRequest200JSONResponse(apimapping.ToPullRequestSummary(v)), nil
}
