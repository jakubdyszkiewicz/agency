package cli

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"agency/internal/auth"
)

func tokenCommand(args []string, out, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "issue" {
		return errors.New("expected token issue; run agency --help")
	}
	fs := flags("token issue", stderr)
	name := fs.String("name", "", "admin name (required)")
	scopes := fs.String("scope", auth.FullAdminScopes, "space-separated admin scopes")
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *name == "" || !utf8.ValidString(*name) {
		return errors.New("usage: agency token issue --name NAME [--scope SCOPES]")
	}
	valid := map[string]bool{}
	for _, s := range strings.Fields(auth.FullAdminScopes) {
		valid[s] = true
	}
	seen := map[string]bool{}
	var selected []string
	for _, s := range strings.Fields(*scopes) {
		if !valid[s] {
			return fmt.Errorf("unknown admin scope %q", s)
		}
		if !seen[s] {
			seen[s] = true
			selected = append(selected, s)
		}
	}
	if len(selected) == 0 {
		return errors.New("at least one scope is required")
	}
	now := time.Now()
	claims := auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: auth.Subject("admin", *name), Role: "admin", Scope: strings.Join(selected, " "), IssuedAt: now.Unix(), ExpiresAt: now.Add(365 * 24 * time.Hour).Unix(), ID: rand.Text()}
	signed, err := auth.Sign([]byte(os.Getenv("AGENCY_SIGNING_KEY")), claims)
	if err != nil {
		return fmt.Errorf("AGENCY_SIGNING_KEY: %w", err)
	}
	_, err = fmt.Fprintln(out, signed)
	return err
}
