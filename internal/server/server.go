package server

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"awf/internal/tickets"
	"awf/internal/workflow"
)

func New(store *tickets.Store) http.Handler {
	mux := http.NewServeMux()
	attachmentRoutes(mux, store)
	mux.HandleFunc("POST /api/tickets/{id}/archive", func(w http.ResponseWriter, r *http.Request) {
		id, ok := ticketID(w, r)
		if !ok {
			return
		}
		result, err := store.Archive(r.Context(), id)
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("POST /api/tickets/{id}/accept", func(w http.ResponseWriter, r *http.Request) {
		id, ok := ticketID(w, r)
		if !ok {
			return
		}
		var input struct {
			ApprovalID string `json:"approval_id"`
		}
		if !decodeJSON(w, r, &input) {
			return
		}
		accepted, err := store.Accept(r.Context(), id, input.ApprovalID)
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, accepted)
	})
	mux.HandleFunc("POST /api/tickets/{id}/dispatches", func(w http.ResponseWriter, r *http.Request) {
		id, ok := ticketID(w, r)
		if !ok {
			return
		}
		dispatch, err := store.BeginDispatch(r.Context(), id)
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, dispatch)
	})
	mux.HandleFunc("POST /api/tickets/{id}/dispatches/{dispatch}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := ticketID(w, r)
		if !ok {
			return
		}
		var in struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if !decodeJSON(w, r, &in) {
			return
		}
		if err := store.UpdateDispatch(r.Context(), id, r.PathValue("dispatch"), in.Status, in.Error); err != nil {
			storeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/tickets/{id}/claim", func(w http.ResponseWriter, r *http.Request) {
		id, ok := ticketID(w, r)
		if !ok {
			return
		}
		var in tickets.ClaimInput
		if !decodeJSON(w, r, &in) {
			return
		}
		ticket, err := store.Claim(r.Context(), id, in)
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ticket)
	})
	mux.HandleFunc("GET /api/board", func(w http.ResponseWriter, r *http.Request) {
		includeArchived := false
		if value := r.URL.Query().Get("include_archived"); value != "" {
			var err error
			includeArchived, err = strconv.ParseBool(value)
			if err != nil {
				writeError(w, http.StatusBadRequest, "include_archived must be true or false")
				return
			}
		}
		board, err := store.BoardWithArchived(r.Context(), includeArchived)
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, board)
	})
	mux.HandleFunc("POST /api/tickets", func(w http.ResponseWriter, r *http.Request) {
		var in tickets.CreateInput
		if !decodeJSON(w, r, &in) {
			return
		}
		if err := in.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		ticket, err := store.Create(r.Context(), in)
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, ticket)
	})
	mux.HandleFunc("DELETE /api/tickets/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := ticketID(w, r)
		if !ok {
			return
		}
		if err := store.Delete(r.Context(), id); err != nil {
			storeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/projects/apply", func(w http.ResponseWriter, r *http.Request) {
		var config workflow.Config
		if !decodeJSON(w, r, &config) {
			return
		}
		result, err := store.Apply(r.Context(), config)
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("GET /api/projects/{project}", func(w http.ResponseWriter, r *http.Request) {
		config, err := store.Project(r.Context(), r.PathValue("project"))
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, config)
	})
	mux.HandleFunc("GET /api/tickets/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := ticketID(w, r)
		if !ok {
			return
		}
		ticket, err := store.Get(r.Context(), id)
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ticket)
	})
	mux.HandleFunc("POST /api/tickets/{id}/transitions", func(w http.ResponseWriter, r *http.Request) {
		// Command verification can outlast the server's normal short write timeout.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(workflow.MaxVerificationDuration + 30*time.Second))
		id, ok := ticketID(w, r)
		if !ok {
			return
		}
		var in struct {
			To string `json:"to"`
		}
		if !decodeJSON(w, r, &in) {
			return
		}
		ticket, err := store.Transition(r.Context(), id, in.To)
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ticket)
	})
	return mux
}

func ticketID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "ticket ID must be a positive integer")
		return 0, false
	}
	return id, true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	if err := d.Decode(new(any)); err != io.EOF {
		writeError(w, http.StatusBadRequest, "expected one JSON object")
		return false
	}
	return true
}

func storeError(w http.ResponseWriter, err error) {
	var failure *tickets.VerificationFailure
	if errors.As(err, &failure) {
		writeJSON(w, http.StatusUnprocessableEntity, struct {
			Error        string                     `json:"error"`
			Verification tickets.VerificationResult `json:"verification"`
		}{failure.Error(), failure.Result})
		return
	}
	switch {
	case errors.Is(err, tickets.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, tickets.ErrNotFound), errors.Is(err, tickets.ErrProjectNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, tickets.ErrConflict), errors.Is(err, tickets.ErrAgentConflict), errors.Is(err, tickets.ErrDispatchConflict), errors.Is(err, tickets.ErrVerificationBusy):
		writeError(w, http.StatusConflict, err.Error())
	default:
		slog.Error("database operation", "error", err)
		writeError(w, http.StatusInternalServerError, "database operation failed")
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
