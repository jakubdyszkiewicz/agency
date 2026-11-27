// Package auth provides Agency access token signing and verification.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const Issuer = "agency"
const Audience = "agency-api"

// Tokens issued before the project was renamed from AWF carry these claims.
// They stay valid with the same signing key.
const legacyIssuer = "awf"
const legacyAudience = "awf-api"
const FullAdminScopes = "projects:read projects:manage tickets:read tickets:manage workers:manage guards:approve"

type Claims struct {
	Issuer    string `json:"iss"`
	Audience  string `json:"aud"`
	Subject   string `json:"sub"`
	Role      string `json:"role"`
	Scope     string `json:"scope"`
	IssuedAt  int64  `json:"iat"`
	NotBefore int64  `json:"nbf,omitempty"`
	ExpiresAt int64  `json:"exp"`
	ID        string `json:"jti"`
	SessionID string `json:"session_id,omitempty"`
}

func checkKey(key []byte) error {
	if len(key) < 32 {
		return errors.New("signing key must be at least 32 bytes")
	}
	return nil
}
func Sign(key []byte, claims Claims) (string, error) {
	if err := checkKey(key); err != nil {
		return "", err
	}
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	raw := header + "." + base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(raw))
	return raw + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}
func Verify(key []byte, token string) (Claims, error) {
	var c Claims
	if err := checkKey(key); err != nil {
		return c, err
	}
	if len(token) > 16384 {
		return c, errors.New("invalid token")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return c, errors.New("invalid token")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return c, errors.New("invalid signature")
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(parts[0] + "." + parts[1]))
	if subtle.ConstantTimeCompare(sig, mac.Sum(nil)) != 1 {
		return c, errors.New("invalid signature")
	}
	hdr, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return c, errors.New("invalid header")
	}
	var h struct {
		Algorithm string `json:"alg"`
		Type      string `json:"typ"`
	}
	if json.Unmarshal(hdr, &h) != nil || h.Algorithm != "HS256" || h.Type != "JWT" {
		return c, errors.New("invalid header")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(payload, &c) != nil {
		return Claims{}, errors.New("invalid claims")
	}
	now := time.Now().Unix()
	if !knownIssuer(c.Issuer, c.Audience) || c.Subject == "" || c.Role == "" || c.ID == "" || c.IssuedAt <= 0 || c.IssuedAt > now || c.NotBefore > now || c.ExpiresAt <= now || c.ExpiresAt <= c.IssuedAt {
		return Claims{}, errors.New("invalid claims")
	}
	return c, nil
}

// Subject constructs a canonical path from fixed and variable UTF-8 segments.
func Subject(parts ...string) string {
	var escaped []string
	for _, p := range parts {
		var b strings.Builder
		for _, v := range []byte(p) {
			if v >= 'a' && v <= 'z' || v >= 'A' && v <= 'Z' || v >= '0' && v <= '9' || strings.ContainsRune("-._~", rune(v)) {
				b.WriteByte(v)
			} else {
				fmt.Fprintf(&b, "%%%02X", v)
			}
		}
		escaped = append(escaped, b.String())
	}
	return strings.Join(escaped, "/")
}
func ParseSubject(subject string) ([]string, error) {
	raw := strings.Split(subject, "/")
	parts := make([]string, 0, len(raw))
	for _, seg := range raw {
		p, err := url.PathUnescape(seg)
		if err != nil || p == "" || !utf8.ValidString(p) || Subject(p) != seg {
			return nil, errors.New("invalid subject")
		}
		parts = append(parts, p)
	}
	return parts, nil
}

// TicketID rejects alternate representations of ticket identifiers.
func TicketID(s string) (int64, error) {
	n, e := strconv.ParseInt(s, 10, 64)
	if e != nil || n <= 0 || strconv.FormatInt(n, 10) != s {
		return 0, errors.New("invalid ticket ID")
	}
	return n, nil
}

// Peek reads a token's claims without verifying its signature. Clients use it
// only to pick defaults, such as a lead's project; the server verifies every
// token it receives.
func Peek(token string) (Claims, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Claims{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	var c Claims
	if err != nil || json.Unmarshal(payload, &c) != nil {
		return Claims{}, false
	}
	return c, true
}

// knownIssuer reports whether iss and aud are the current pair or the pair
// used before the rename from AWF.
func knownIssuer(iss, aud string) bool {
	return (iss == Issuer && aud == Audience) || (iss == legacyIssuer && aud == legacyAudience)
}
