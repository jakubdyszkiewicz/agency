package tickets_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"agency/internal/agentstate"
	"agency/internal/tickets"
)

func TestTicketStatus(t *testing.T) {
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	archived := now.Add(-time.Hour)
	agent := &tickets.Agent{Name: "developer", Runtime: "paseo", HostID: "host", AgentID: "dev"}
	active := tickets.Ticket{Project: "p", Workflow: "feature", Stage: "build", Agent: agent}
	gate := tickets.HumanGate{Name: "acceptance", Stage: "build", To: "done", Status: "pending"}
	accepted := func(wakeup string) tickets.HumanGate {
		return tickets.HumanGate{Name: "acceptance", Stage: "build", To: "done", Status: "accepted", Wakeup: &tickets.Wakeup{Status: wakeup, Error: "unreachable"}}
	}
	handoff := func(stage, status string) *tickets.AgentHandoff {
		return &tickets.AgentHandoff{FromAgent: "developer", ToAgent: "tester", Stage: stage, Status: status, Error: "runtime unavailable"}
	}
	observed := func(state agentstate.State, idleFor time.Duration, permissions ...string) *agentstate.Observation {
		return &agentstate.Observation{AgentID: "dev", State: state, Since: now.Add(-idleFor), ObservedAt: now, PendingPermissions: permissions, Detail: "on another host"}
	}
	verifying := func(status string) *tickets.VerificationResult {
		return &tickets.VerificationResult{From: "build", To: "done", Status: status}
	}
	with := func(change func(*tickets.Ticket)) tickets.Ticket {
		t := active
		change(&t)
		return t
	}
	cases := []struct {
		name        string
		ticket      tickets.Ticket
		observation *agentstate.Observation
		status      tickets.Status
		reason      string
	}{
		{"archived wins", with(func(t *tickets.Ticket) { t.ArchivedAt = &archived; t.HumanGates = []tickets.HumanGate{gate} }), nil, tickets.StatusArchived, ""},
		{"terminal stage", with(func(t *tickets.Ticket) { t.Stage, t.Terminal = "done", true }), observed(agentstate.Idle, time.Hour), tickets.StatusDone, ""},
		{"unclaimed backlog", with(func(t *tickets.Ticket) { t.Stage, t.Agent = "backlog", nil }), nil, tickets.StatusBacklog, ""},
		{"unassigned ticket", tickets.Ticket{}, nil, tickets.StatusBacklog, ""},
		{"claimed backlog is starting", with(func(t *tickets.Ticket) { t.Stage = "backlog" }), observed(agentstate.Initializing, 0), tickets.StatusWorking, ""},
		{"pending gate beats an idle agent", with(func(t *tickets.Ticket) { t.HumanGates = []tickets.HumanGate{gate} }), observed(agentstate.Idle, time.Hour), tickets.StatusAwaitingGate, "Waiting for acceptance of acceptance (build → done)"},
		{"failed handoff", with(func(t *tickets.Ticket) { t.Handoff = handoff("build", "failed") }), nil, tickets.StatusFailed, "Handoff to the tester agent failed: runtime unavailable"},
		{"failed handoff from an earlier stage is history", with(func(t *tickets.Ticket) { t.Handoff = handoff("design", "failed") }), observed(agentstate.Running, 0), tickets.StatusWorking, ""},
		{"pending handoff", with(func(t *tickets.Ticket) { t.Handoff = handoff("build", "delivering") }), observed(agentstate.Idle, time.Hour), tickets.StatusWorking, "Handing off to the tester agent"},
		{"failed wake-up", with(func(t *tickets.Ticket) { t.HumanGates = []tickets.HumanGate{accepted("failed")} }), nil, tickets.StatusFailed, "Could not wake the agent after acceptance; Agency keeps retrying: unreachable"},
		{"wake-up in progress", with(func(t *tickets.Ticket) { t.HumanGates = []tickets.HumanGate{accepted("sending")} }), observed(agentstate.Idle, time.Hour), tickets.StatusWorking, "Waking the agent after acceptance"},
		{"stage without an agent", with(func(t *tickets.Ticket) { t.Agent = nil }), nil, tickets.StatusAwaitingInput, "No agent is assigned to this stage"},
		{"not yet observed", active, nil, tickets.StatusWorking, ""},
		{"running", active, observed(agentstate.Running, time.Hour), tickets.StatusWorking, ""},
		{"waiting for permission", active, observed(agentstate.Running, 0, "Bash", "Edit"), tickets.StatusAwaitingInput, "The developer agent is waiting for permission to use Bash, Edit"},
		{"briefly idle", active, observed(agentstate.Idle, tickets.IdleGrace-time.Second), tickets.StatusWorking, ""},
		{"idle", active, observed(agentstate.Idle, tickets.IdleGrace), tickets.StatusAwaitingInput, "The developer agent stopped without moving the ticket and is waiting for input"},
		{"errored", active, observed(agentstate.Error, 0), tickets.StatusFailed, "The developer agent stopped with an error"},
		{"closed sessions are unloaded but resumable", active, observed(agentstate.Closed, 0), tickets.StatusAwaitingInput, "The developer agent stopped without moving the ticket and is waiting for input"},
		{"missing", with(func(t *tickets.Ticket) { t.Agent = &tickets.Agent{AgentID: "dev"} }), observed(agentstate.Missing, 0), tickets.StatusFailed, "The agent session no longer exists in Paseo"},
		{"unknown keeps working", active, observed(agentstate.Unknown, 0), tickets.StatusWorking, "Agent state is unknown: on another host"},
		// Agency runs the stage's verification after the agent's turn ended: the
		// admin has nothing to do until it finishes.
		{"running verification beats an idle agent", with(func(t *tickets.Ticket) { t.Verification = verifying("running") }), observed(agentstate.Idle, time.Hour), tickets.StatusWorking, "Agency is verifying build → done"},
		{"running verification beats an unloaded session", with(func(t *tickets.Ticket) { t.Verification = verifying("running") }), observed(agentstate.Closed, 0), tickets.StatusWorking, "Agency is verifying build → done"},
		{"running verification while the agent works", with(func(t *tickets.Ticket) { t.Verification = verifying("running") }), observed(agentstate.Running, 0), tickets.StatusWorking, "Agency is verifying build → done"},
		{"running verification before the agent is observed", with(func(t *tickets.Ticket) { t.Verification = verifying("running") }), nil, tickets.StatusWorking, "Agency is verifying build → done"},
		{"permission request beats running verification", with(func(t *tickets.Ticket) { t.Verification = verifying("running") }), observed(agentstate.Running, 0, "Bash"), tickets.StatusAwaitingInput, "The developer agent is waiting for permission to use Bash"},
		{"errored agent beats running verification", with(func(t *tickets.Ticket) { t.Verification = verifying("running") }), observed(agentstate.Error, 0), tickets.StatusFailed, "The developer agent stopped with an error"},
		{"pending gate beats running verification", with(func(t *tickets.Ticket) {
			t.Verification = verifying("running")
			t.HumanGates = []tickets.HumanGate{gate}
		}), observed(agentstate.Idle, time.Hour), tickets.StatusAwaitingGate, "Waiting for acceptance of acceptance (build → done)"},
		{"finished verification is history", with(func(t *tickets.Ticket) { t.Verification = verifying("failed") }), observed(agentstate.Idle, time.Hour), tickets.StatusAwaitingInput, "The developer agent stopped without moving the ticket and is waiting for input"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ticket := c.ticket
			ticket.ApplyStatus(func(id string) (agentstate.Observation, bool) {
				if c.observation == nil || id != c.observation.AgentID {
					return agentstate.Observation{}, false
				}
				return *c.observation, true
			}, now)
			if ticket.Status != c.status || ticket.StatusReason != c.reason {
				t.Fatalf("got %s %q, want %s %q", ticket.Status, ticket.StatusReason, c.status, c.reason)
			}
			if (ticket.AgentState != nil) != (c.observation != nil && ticket.Agent != nil && ticket.ArchivedAt == nil) {
				t.Fatalf("agent state: %+v", ticket.AgentState)
			}
		})
	}
}

func TestObservedAgentsListsCurrentAgentsOfActiveTickets(t *testing.T) {
	ctx := context.Background()
	s, err := tickets.Open(filepath.Join(t.TempDir(), "observed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Apply(ctx, definition(t)); err != nil {
		t.Fatal(err)
	}
	claim := func(title, agentID string) int64 {
		created, err := s.Create(ctx, tickets.CreateInput{Title: title, Project: "example-project", Workflow: "feature"})
		if err != nil {
			t.Fatal(err)
		}
		if agentID != "" {
			if _, err := s.Claim(ctx, created.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "workspace", AgentID: agentID}); err != nil {
				t.Fatal(err)
			}
		}
		return created.ID
	}
	claim("Working", "working-agent")
	claim("Unclaimed", "")
	finished := claim("Finished", "finished-agent")
	for range 3 {
		if _, err := s.Transition(ctx, finished, ""); err != nil {
			t.Fatal(err)
		}
	}
	targets, err := s.ObservedAgents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(targets, []agentstate.Target{{HostID: "host", AgentID: "working-agent"}}) {
		t.Fatalf("targets: %+v", targets)
	}
}

func TestTicketStatusWithIdleGrace(t *testing.T) {
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	agent := &tickets.Agent{AgentID: "dev", Name: "developer"}
	idle := func(idleFor time.Duration) tickets.AgentObserver {
		return func(string) (agentstate.Observation, bool) {
			return agentstate.Observation{AgentID: "dev", State: agentstate.Idle, Since: now.Add(-idleFor)}, true
		}
	}
	for _, c := range []struct {
		grace, idleFor time.Duration
		status         tickets.Status
	}{
		{time.Second, 500 * time.Millisecond, tickets.StatusWorking},
		{time.Second, time.Second, tickets.StatusAwaitingInput},
		{time.Minute, 30 * time.Second, tickets.StatusWorking},
	} {
		ticket := tickets.Ticket{Project: "p", Workflow: "feature", Stage: "build", Agent: agent}
		ticket.ApplyStatusWithGrace(idle(c.idleFor), now, c.grace)
		if ticket.Status != c.status {
			t.Errorf("grace %s, idle %s: %s, want %s", c.grace, c.idleFor, ticket.Status, c.status)
		}
	}
}
