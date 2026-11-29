package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"agency/internal/api"
	"agency/internal/apimapping"
	"agency/internal/tickets"
)

const maxAttachmentSize = 10 << 20

type attachmentTooLarge struct{ video bool }

func (e attachmentTooLarge) Error() string {
	if e.video {
		return "attachment exceeds size limit (10 MiB); record a shorter flow or a smaller viewport"
	}
	return "attachment exceeds size limit"
}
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
		return nil, attachmentTooLarge{video: strings.HasPrefix(strings.ToLower(mediaType), "video/")}
	}
	if e := checkVideoSignature(strings.ToLower(mediaType), data); e != nil {
		return nil, e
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

const (
	plainCSP = "default-src 'none'; sandbox"
	// mediaCSP lets a browser that opens a stored video itself play it: it
	// allows media from the same origin and no scripts, forms or popups.
	mediaCSP = "default-src 'none'; media-src 'self'; sandbox allow-same-origin"
)

// playableVideo reports whether the type is one that is checked on upload and
// served inline.
func playableVideo(mediaType string) bool {
	return mediaType == "video/webm" || mediaType == "video/mp4"
}

// checkVideoSignature rejects a video/webm or video/mp4 upload whose bytes are
// not that kind of file, so a mislabelled file never gets the inline headers.
func checkVideoSignature(mediaType string, data []byte) error {
	switch mediaType {
	case "video/webm":
		if !bytes.HasPrefix(data, []byte{0x1A, 0x45, 0xDF, 0xA3}) {
			return fmt.Errorf("%w: invalid attachment: content is not a WebM video", tickets.ErrInvalid)
		}
	case "video/mp4":
		if len(data) < 8 || string(data[4:8]) != "ftyp" {
			return fmt.Errorf("%w: invalid attachment: content is not an MP4 video", tickets.ErrInvalid)
		}
	}
	return nil
}

func attachmentHeaders(a tickets.Attachment) (string, string) {
	if playableVideo(strings.ToLower(a.MIME)) {
		return "inline", mediaCSP
	}
	return "attachment", plainCSP
}

// byteRange is a Range header resolved against an attachment's size. ok is
// false when the header has an unknown unit, several ranges or invalid syntax:
// the caller then serves the whole file, which RFC 9110 allows. unsatisfiable is
// true for a valid range that starts beyond the end.
type byteRange struct {
	first, last       int64
	ok, unsatisfiable bool
}

func parseRange(header string, size int64) byteRange {
	spec, found := strings.CutPrefix(strings.TrimSpace(header), "bytes=")
	if !found || spec == "" || strings.Contains(spec, ",") {
		return byteRange{}
	}
	from, to, found := strings.Cut(spec, "-")
	if !found {
		return byteRange{}
	}
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	if from == "" {
		n, err := strconv.ParseInt(to, 10, 64)
		if err != nil || n < 0 || !digits(to) {
			return byteRange{}
		}
		if n == 0 || size == 0 {
			return byteRange{ok: true, unsatisfiable: true}
		}
		return byteRange{first: max(size-n, 0), last: size - 1, ok: true}
	}
	if !digits(from) || (to != "" && !digits(to)) {
		return byteRange{}
	}
	first, err := strconv.ParseInt(from, 10, 64)
	if err != nil {
		return byteRange{}
	}
	last := size - 1
	if to != "" {
		l, err := strconv.ParseInt(to, 10, 64)
		if err != nil || l < first {
			return byteRange{}
		}
		last = min(l, size-1)
	}
	if first >= size {
		return byteRange{ok: true, unsatisfiable: true}
	}
	return byteRange{first: first, last: last, ok: true}
}

func digits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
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
	a, e := s.store.AttachmentMeta(ctx, id, aid)
	if e != nil {
		return nil, e
	}
	disposition, csp := attachmentHeaders(a)
	etag := fmt.Sprintf("%q", strconv.FormatInt(a.ID, 10))
	disposition = mime.FormatMediaType(disposition, map[string]string{"filename": a.Filename})
	size := int64(a.Size)
	var first, last int64
	var partial bool
	if rangeHeader := optional(r.Params.Range); rangeHeader != "" {
		if ifRange := optional(r.Params.IfRange); ifRange == "" || ifRange == etag {
			resolved := parseRange(rangeHeader, size)
			if resolved.unsatisfiable {
				return api.GetAttachment416JSONResponse{Body: api.Error{Error: "range not satisfiable"}, Headers: api.GetAttachment416ResponseHeaders{ContentRange: fmt.Sprintf("bytes */%d", size)}}, nil
			}
			first, last, partial = resolved.first, resolved.last, resolved.ok
		}
	}
	var data []byte
	if partial {
		data, e = s.store.AttachmentRange(ctx, id, aid, first, last-first+1)
	} else {
		_, data, e = s.store.Attachment(ctx, id, aid)
	}
	if e != nil {
		return nil, e
	}
	if partial {
		return api.GetAttachment206AsteriskResponse{Body: bytes.NewReader(data), ContentType: a.MIME, ContentLength: int64(len(data)), Headers: api.GetAttachment206ResponseHeaders{
			AcceptRanges: "bytes", ContentDisposition: disposition, ContentRange: fmt.Sprintf("bytes %d-%d/%d", first, last, size),
			ContentSecurityPolicy: csp, ETag: etag, XContentTypeOptions: "nosniff"}}, nil
	}
	return api.GetAttachment200AsteriskResponse{Body: bytes.NewReader(data), ContentType: a.MIME, ContentLength: int64(len(data)), Headers: api.GetAttachment200ResponseHeaders{
		AcceptRanges: "bytes", ContentDisposition: disposition, ContentSecurityPolicy: csp, ETag: etag, XContentTypeOptions: "nosniff"}}, nil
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
