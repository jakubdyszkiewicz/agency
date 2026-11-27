package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"agency/internal/tickets"
)

func resolveClaim(ctx context.Context, in tickets.ClaimInput) (tickets.ClaimInput, error) {
	if in.AgentID == "" {
		return in, errors.New("claim requires --agent-id or a Paseo agent environment (PASEO_AGENT_ID)")
	}
	if in.Runtime != "paseo" {
		return in, in.Validate()
	}
	if in.HostID == "" {
		lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		data, err := exec.CommandContext(lookupCtx, "paseo", "status", "--json").Output()
		if err != nil {
			return in, fmt.Errorf("could not discover the Paseo host; supply --host-id or AGENCY_PASEO_HOST_ID: %w", err)
		}
		var status struct {
			ServerID string `json:"serverId"`
		}
		if err := json.Unmarshal(data, &status); err != nil || status.ServerID == "" {
			return in, errors.New("Paseo status did not return a serverId; supply --host-id")
		}
		in.HostID = status.ServerID
	}
	return in, in.Validate()
}
