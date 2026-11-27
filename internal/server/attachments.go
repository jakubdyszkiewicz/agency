package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"unicode"

	"agency/internal/api"
	"agency/internal/apimapping"
	"agency/internal/tickets"
)

const maxAttachmentSize = 10 << 20

type attachmentTooLarge struct{}

func (attachmentTooLarge) Error() string { return "attachment exceeds size limit" }
func optional(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
func (s *handler) UploadAttachment(ctx context.Context, r api.UploadAttachmentRequestObject) (api.UploadAttachmentResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	name := r.Params.Filename
	if name == "" || name == "." || name == ".." || len(name) > 255 || name != filepath.Base(name) || strings.ContainsAny(name, "\\/") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, fmt.Errorf("%w: invalid filename", tickets.ErrInvalid)
	}
	contentType := r.ContentType
	mediaType, _, e := mime.ParseMediaType(contentType)
	if e != nil || len(contentType) > 255 {
		return nil, fmt.Errorf("%w: invalid content type", tickets.ErrInvalid)
	}
	data, e := io.ReadAll(io.LimitReader(r.Body, maxAttachmentSize+1))
	if e != nil {
		return nil, e
	}
	if len(data) > maxAttachmentSize {
		return nil, attachmentTooLarge{}
	}
	commit := optional(r.Params.Commit)
	if len(commit) > 255 || strings.IndexFunc(commit, unicode.IsControl) >= 0 {
		return nil, fmt.Errorf("%w: invalid attachment context", tickets.ErrInvalid)
	}
	owner := ""
	if p, ok := ctx.Value(principalKey{}).(principal); ok {
		owner = p.claims.Subject
	}
	a := tickets.Attachment{TicketID: id, Filename: name, MIME: mediaType, Commit: commit, Owner: owner}
	var v tickets.Attachment
	if p, ok := ctx.Value(principalKey{}).(principal); ok && p.claims.Role == "project_agent" {
		v, e = s.store.AddAttachmentBound(ctx, a, data, p.parts[1], p.parts[5], p.claims.SessionID)
	} else if project, ok := leadProject(ctx); ok {
		v, e = s.store.AddAttachmentLead(ctx, a, data, project)
	} else {
		v, e = s.store.AddAttachment(ctx, a, data)
	}
	if e != nil {
		return nil, e
	}
	return api.UploadAttachment201JSONResponse(apimapping.ToAttachment(v)), nil
}
func (s *handler) ListAttachments(ctx context.Context, r api.ListAttachmentsRequestObject) (api.ListAttachmentsResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	v, e := s.store.Attachments(ctx, id)
	if e != nil {
		return nil, e
	}
	return api.ListAttachments200JSONResponse(apimapping.MapSlice(v, apimapping.ToAttachment)), nil
}

type attachmentResponse struct {
	attachment tickets.Attachment
	data       []byte
}

func (a attachmentResponse) VisitGetAttachmentResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", a.attachment.MIME)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.attachment.Filename}))
	_, e := io.Copy(w, bytes.NewReader(a.data))
	return e
}
func (s *handler) GetAttachment(ctx context.Context, r api.GetAttachmentRequestObject) (api.GetAttachmentResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	aid, e := positiveID(r.Attachment, "invalid attachment id")
	if e != nil {
		return nil, e
	}
	a, data, e := s.store.Attachment(ctx, id, aid)
	if e != nil {
		return nil, e
	}
	return attachmentResponse{a, data}, nil
}
func (s *handler) DeleteAttachment(ctx context.Context, r api.DeleteAttachmentRequestObject) (api.DeleteAttachmentResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	aid, e := positiveID(r.Attachment, "invalid attachment id")
	if e != nil {
		return nil, e
	}
	if p, ok := ctx.Value(principalKey{}).(principal); ok && p.claims.Role == "project_agent" {
		e = s.store.DeleteAttachmentBound(ctx, id, aid, p.claims.Subject, p.parts[1], p.parts[5], p.claims.SessionID)
	} else if project, ok := leadProject(ctx); ok {
		e = s.store.DeleteAttachmentLead(ctx, id, aid, p.claims.Subject, project)
	} else {
		e = s.store.DeleteAttachment(ctx, id, aid)
	}
	if e != nil {
		return nil, e
	}
	return api.DeleteAttachment204Response{}, nil
}
