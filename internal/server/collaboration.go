package server

import (
	"context"
	"fmt"

	"agency/internal/api"
	"agency/internal/apimapping"
	"agency/internal/tickets"
)

func (s *handler) EditTicket(ctx context.Context, r api.EditTicketRequestObject) (api.EditTicketResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.Edit(ctx, id, tickets.EditInput{Title: r.Body.Title, Description: r.Body.Description})
	if e != nil {
		return nil, e
	}
	return api.EditTicket200JSONResponse(s.ticket(v)), nil
}

func (s *handler) ListTicketQuestions(ctx context.Context, r api.ListTicketQuestionsRequestObject) (api.ListTicketQuestionsResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.TicketQuestions(ctx, id)
	if e != nil {
		return nil, e
	}
	return api.ListTicketQuestions200JSONResponse(apimapping.MapSlice(v, apimapping.ToQuestion)), nil
}

func (s *handler) ListQuestions(ctx context.Context, r api.ListQuestionsRequestObject) (api.ListQuestionsResponseObject, error) {
	project := value(r.Params.Project)
	if scope, ok := leadProject(ctx); ok && project != "" && project != scope {
		return nil, fmt.Errorf("%w: a project lead sees the questions of its own project only", tickets.ErrForbidden)
	}
	v, e := s.store.Questions(ctx, project, value(r.Params.Status))
	if e != nil {
		return nil, e
	}
	if v == nil {
		v = []tickets.Question{}
	}
	return api.ListQuestions200JSONResponse(apimapping.MapSlice(v, apimapping.ToQuestion)), nil
}

func (s *handler) AskQuestion(ctx context.Context, r api.AskQuestionRequestObject) (api.AskQuestionResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.AskQuestion(ctx, id, caller(ctx), r.Body.Body)
	if e != nil {
		return nil, e
	}
	return api.AskQuestion201JSONResponse(apimapping.ToQuestion(v)), nil
}

func (s *handler) AnswerQuestion(ctx context.Context, r api.AnswerQuestionRequestObject) (api.AnswerQuestionResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	number, e := tickets.ParseQuestionNumber(r.Number)
	if e != nil {
		return nil, e
	}
	v, e := s.store.AnswerQuestion(ctx, id, number, caller(ctx), r.Body.Body)
	if e != nil {
		return nil, e
	}
	return api.AnswerQuestion200JSONResponse(apimapping.ToQuestion(v)), nil
}

func (s *handler) EscalateQuestion(ctx context.Context, r api.EscalateQuestionRequestObject) (api.EscalateQuestionResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	number, e := tickets.ParseQuestionNumber(r.Number)
	if e != nil {
		return nil, e
	}
	v, e := s.store.EscalateQuestion(ctx, id, number, caller(ctx), r.Body.Body)
	if e != nil {
		return nil, e
	}
	return api.EscalateQuestion200JSONResponse(apimapping.ToQuestion(v)), nil
}

func (s *handler) ListTicketMessages(ctx context.Context, r api.ListTicketMessagesRequestObject) (api.ListTicketMessagesResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.Messages(ctx, id)
	if e != nil {
		return nil, e
	}
	if v == nil {
		v = []tickets.Message{}
	}
	return api.ListTicketMessages200JSONResponse(apimapping.MapSlice(v, apimapping.ToMessage)), nil
}

func (s *handler) SendMessage(ctx context.Context, r api.SendMessageRequestObject) (api.SendMessageResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.SendMessage(ctx, id, caller(ctx), r.Body.Body, r.Body.Interrupt != nil && *r.Body.Interrupt)
	if e != nil {
		return nil, e
	}
	return api.SendMessage201JSONResponse(apimapping.ToMessage(v)), nil
}

func (s *handler) ListRetros(ctx context.Context, r api.ListRetrosRequestObject) (api.ListRetrosResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.Retros(ctx, id)
	if e != nil {
		return nil, e
	}
	return api.ListRetros200JSONResponse(apimapping.MapSlice(v, apimapping.ToRetro)), nil
}

func (s *handler) SubmitRetro(ctx context.Context, r api.SubmitRetroRequestObject) (api.SubmitRetroResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.SubmitRetro(ctx, id, caller(ctx), r.Body.Body)
	if e != nil {
		return nil, e
	}
	return api.SubmitRetro201JSONResponse(apimapping.ToRetro(v)), nil
}

func (s *handler) RequestRetros(ctx context.Context, r api.RequestRetrosRequestObject) (api.RequestRetrosResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.RequestRetros(ctx, id)
	if e != nil {
		return nil, e
	}
	return api.RequestRetros200JSONResponse(apimapping.MapSlice(v, apimapping.ToRetroRequest)), nil
}

func (s *handler) ListProjectRetros(ctx context.Context, r api.ListProjectRetrosRequestObject) (api.ListProjectRetrosResponseObject, error) {
	v, e := s.store.ProjectRetros(ctx, r.Project, r.Params.Since)
	if e != nil {
		return nil, e
	}
	return api.ListProjectRetros200JSONResponse(apimapping.MapSlice(v, apimapping.ToProjectRetro)), nil
}
