package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"agency/internal/api"
	"agency/internal/ticketoutput"
	"agency/internal/tickets"
)

const verificationUsage = "usage: agency ticket verification list [--server URL] [-o json] ID"

// verificationCommand shows the verification attempts of a ticket.
func verificationCommand(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "list" {
		return errors.New("expected ticket verification list; run agency --help")
	}
	fs := flags("ticket verification list", stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New(verificationUsage)
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		return errors.New(verificationUsage)
	}
	c, err := newAPI(*base, 30*time.Second)
	if err != nil {
		return err
	}
	resp, err := c.ListVerifications(ctx, fs.Arg(0))
	if *format == "json" {
		list := api.VerificationList{}
		if err := finishCall(resp, err, http.StatusOK, &list); err != nil {
			return err
		}
		if list == nil {
			list = api.VerificationList{}
		}
		return json.NewEncoder(out).Encode(list)
	}
	var list []tickets.VerificationResult
	if err := finishCall(resp, err, http.StatusOK, &list); err != nil {
		return err
	}
	return ticketoutput.PrintVerificationList(out, id, list)
}
