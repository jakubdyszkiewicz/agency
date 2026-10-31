package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"awf/internal/tickets"
)

func acceptTicket(ctx context.Context, id int64, approvalID, serverURL string, format outputFormat, out io.Writer) error {
	path := "/api/tickets/" + strconv.FormatInt(id, 10)
	if approvalID == "" {
		var ticket tickets.Ticket
		if err := request(ctx, serverURL, http.MethodGet, path, nil, http.StatusOK, &ticket); err != nil {
			return err
		}
		var candidates []tickets.HumanGate
		for _, gate := range ticket.HumanGates {
			if gate.Status == "pending" {
				candidates = append(candidates, gate)
			}
		}
		if len(candidates) == 0 {
			candidates = ticket.HumanGates
		}
		if len(candidates) == 0 {
			return errors.New("this ticket has no human approval for its current stage")
		}
		if len(candidates) != 1 {
			return errors.New("multiple human approvals are available; use --approval with an ID from ticket show")
		}
		approvalID = candidates[0].ID
	}
	var result tickets.Acceptance
	if err := request(ctx, serverURL, http.MethodPost, path+"/accept", map[string]string{"approval_id": approvalID}, http.StatusOK, &result); err != nil {
		return err
	}
	return printAcceptance(out, format, result)
}

func printAcceptance(out io.Writer, format outputFormat, result tickets.Acceptance) error {
	if format == "json" {
		return json.NewEncoder(out).Encode(result)
	}
	g := result.Approval
	wakeup := "No worker is assigned. Retry the transition manually."
	if g.Wakeup != nil {
		switch g.Wakeup.Status {
		case "pending", "sending":
			wakeup = "A wake-up message is queued for the assigned agent."
		case "sent":
			wakeup = "The wake-up message was sent to the assigned agent."
		case "failed":
			wakeup = "Wake-up delivery failed and will be retried. The acceptance remains saved."
		case "canceled":
			wakeup = "Wake-up delivery was canceled because the ticket assignment or stage changed."
		}
	}
	return printMarkdown(out, map[string]any{"kind": "human-approval", "action": "accept", "id": g.TicketID, "approval_id": g.ID, "stage": g.Stage, "to": g.To, "status": g.Status, "accepted_at": g.AcceptedAt, "changed": result.Changed, "wakeup": g.Wakeup}, fmt.Sprintf("# Ticket %d: stage accepted\n\nHuman acceptance of %s → %s is saved. Acceptance does not move the ticket.\n\n%s\n", g.TicketID, g.Stage, g.To, wakeup))
}
