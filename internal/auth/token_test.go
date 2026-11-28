package auth

import (
	"strings"
	"testing"
	"time"
)

func TestTokenVerificationAndSubjects(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	now := time.Now().Unix()
	claims := Claims{Issuer: Issuer, Audience: Audience, Subject: Subject("project", "a/b", "ticket", "123", "agent", "implementer"), Role: "project_agent", Scope: "ticket:read", IssuedAt: now, ExpiresAt: now + 60, ID: "unique"}
	token, err := Sign(key, claims)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Verify(key, token)
	if err != nil || got.Subject != claims.Subject {
		t.Fatalf("verify: %#v %v", got, err)
	}
	parts, err := ParseSubject(got.Subject)
	if err != nil || parts[1] != "a/b" {
		t.Fatalf("subject: %#v %v", parts, err)
	}
	if _, err = Verify([]byte(strings.Repeat("x", 32)), token); err == nil {
		t.Fatal("accepted wrong key")
	}
	claims.ExpiresAt = now - 1
	token, err = Sign(key, claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Verify(key, token); err == nil {
		t.Fatal("accepted expired token")
	}
	for _, s := range []string{"agent/%2f", "agent/%41", "agent/%", "agent//x"} {
		if _, err = ParseSubject(s); err == nil {
			t.Fatalf("accepted noncanonical subject %q", s)
		}
	}
}
