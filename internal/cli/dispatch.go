package cli

import (
	"agency/internal/api"
	"agency/internal/apimapping"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
)

type dispatchOptions struct{ Runtime, Provider, Model, Thinking, Mode, Base string }

func dispatchTicket(ctx context.Context, id int64, serverURL string, options dispatchOptions, format outputFormat, out, stderr io.Writer) error {
	body := api.LaunchDispatchRequest{ServerUrl: serverURL, Base: options.Base, Runtime: apimapping.Opt(options.Runtime), Provider: apimapping.Opt(options.Provider), Model: apimapping.Opt(options.Model), Thinking: apimapping.Opt(options.Thinking), Mode: apimapping.Opt(options.Mode)}
	var receipt api.LaunchDispatchReceipt
	if err := apiCall(ctx, serverURL, "launchDispatch", strconv.FormatInt(id, 10), "", body, http.StatusOK, &receipt); err != nil {
		return err
	}
	if format == "json" {
		return json.NewEncoder(out).Encode(receipt)
	}
	text := fmt.Sprintf("# Ticket %d dispatched\n\nStarted an independent Paseo agent in a new worktree and sent its Agency instructions.\n\nThe worktree starts at %s (%s).\n", id, receipt.Base.Commit, receipt.Base.Ref)
	if receipt.Base.Warning != "" {
		text += "\n**Warning:** " + receipt.Base.Warning + "\n"
		fmt.Fprintln(stderr, "warning:", receipt.Base.Warning)
	}
	return printMarkdown(out, map[string]any{"kind": "dispatch", "ticket_id": id, "dispatch_id": receipt.DispatchId, "agent_runtime": receipt.AgentRuntime, "status": receipt.Status, "agent_id": receipt.AgentId, "workspace": receipt.Workspace, "base": receipt.Base}, text)
}
