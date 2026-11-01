package server

import (
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"awf/internal/tickets"
)

const maxAttachmentSize = 10 << 20

func attachmentRoutes(mux *http.ServeMux, store *tickets.Store) {
	mux.HandleFunc("POST /api/tickets/{id}/attachments", func(w http.ResponseWriter, r *http.Request) {
		id, ok := ticketID(w, r)
		if !ok {
			return
		}
		name := r.URL.Query().Get("filename")
		if (name == "" || name == "." || name == "..") || len(name) > 255 || name != filepath.Base(name) || strings.ContainsAny(name, "\\/") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			writeError(w, 400, "invalid filename")
			return
		}
		contentType := r.Header.Get("Content-Type")
		mediaType, _, err := mime.ParseMediaType(contentType)
		if err != nil || len(contentType) > 255 {
			writeError(w, 400, "invalid content type")
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAttachmentSize))
		if err != nil {
			writeError(w, http.StatusRequestEntityTooLarge, "attachment exceeds size limit")
			return
		}
		stage, commit := r.URL.Query().Get("stage"), r.URL.Query().Get("commit")
		if len(stage) > 255 || len(commit) > 255 || strings.IndexFunc(stage+commit, unicode.IsControl) >= 0 {
			writeError(w, 400, "invalid attachment context")
			return
		}
		a, err := store.AddAttachment(r.Context(), tickets.Attachment{TicketID: id, Filename: name, MIME: mediaType, Stage: stage, Commit: commit}, data)
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, a)
	})
	mux.HandleFunc("GET /api/tickets/{id}/attachments", func(w http.ResponseWriter, r *http.Request) {
		id, ok := ticketID(w, r)
		if !ok {
			return
		}
		a, err := store.Attachments(r.Context(), id)
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, 200, a)
	})
	mux.HandleFunc("GET /api/tickets/{id}/attachments/{attachment}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := ticketID(w, r)
		if !ok {
			return
		}
		aid, err := strconv.ParseInt(r.PathValue("attachment"), 10, 64)
		if err != nil || aid <= 0 {
			writeError(w, 400, "invalid attachment id")
			return
		}
		a, data, err := store.Attachment(r.Context(), id, aid)
		if err != nil {
			storeError(w, err)
			return
		}
		w.Header().Set("Content-Type", a.MIME)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Filename}))
		w.Write(data)
	})
	mux.HandleFunc("DELETE /api/tickets/{id}/attachments/{attachment}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := ticketID(w, r)
		if !ok {
			return
		}
		aid, err := strconv.ParseInt(r.PathValue("attachment"), 10, 64)
		if err != nil || aid <= 0 {
			writeError(w, 400, "invalid attachment id")
			return
		}
		if err = store.DeleteAttachment(r.Context(), id, aid); err != nil {
			storeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
