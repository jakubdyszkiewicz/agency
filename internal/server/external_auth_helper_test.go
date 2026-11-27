package server_test

import (
	"agency/internal/auth"
	"agency/internal/server"
	"agency/internal/tickets"
	"net/http"
	"testing"
	"time"
)

// authenticatedTestHandler gives legacy handler tests a real authenticated admin.
func authenticatedTestHandler(t testing.TB, store *tickets.Store, agentURL string, agents ...tickets.AgentObserver) http.Handler {
	t.Helper()
	key := []byte("test-signing-key-for-handler-tests-32-bytes")
	now := time.Now().Unix()
	token, err := auth.Sign(key, auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: auth.Subject("admin", "test"), Role: "admin", Scope: auth.FullAdminScopes, IssuedAt: now, ExpiresAt: now + 3600, ID: "test"})
	if err != nil {
		t.Fatal(err)
	}
	var observer tickets.AgentObserver
	if len(agents) > 0 {
		observer = agents[0]
	}
	handler := server.NewAuthenticated(store, agentURL, key, observer)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+token)
		handler.ServeHTTP(w, r)
	})
}
