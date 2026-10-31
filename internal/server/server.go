package server

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"awf/internal/tickets"
)

func New(store *tickets.Store) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/tickets", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var in tickets.CreateInput
		if err := decoder.Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "invalid ticket JSON")
			return
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			writeError(w, http.StatusBadRequest, "expected one JSON object")
			return
		}
		if err := in.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		ticket, err := store.Create(r.Context(), in)
		if err != nil {
			slog.Error("create ticket", "error", err)
			writeError(w, http.StatusInternalServerError, "could not create ticket")
			return
		}
		writeJSON(w, http.StatusCreated, ticket)
	})
	mux.HandleFunc("DELETE /api/tickets/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "ticket ID must be a positive integer")
			return
		}
		if err := store.Delete(r.Context(), id); errors.Is(err, tickets.ErrNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		} else if err != nil {
			slog.Error("delete ticket", "error", err)
			writeError(w, http.StatusInternalServerError, "could not delete ticket")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
