package tickets_test

import (
	"strings"
	"testing"
	"time"

	"awf/internal/agentstate"
	"awf/internal/tickets"
)

// observeDeveloper reports the developer session in state since the given time.
func observeDeveloper(state agentstate.State, since time.Time) tickets.AgentObserver {
	return func(id string) (agentstate.Observation, bool) {
		if id != "developer-session" {
			return agentstate.Observation{}, false
		}
		return agentstate.Observation{AgentID: id, State: state, Since: since, ObservedAt: time.Now()}, true
	}
}

// statusWith derives the ticket's status as the server does, with an observer.
func (f *prFixture) statusWith(observe tickets.AgentObserver) tickets.Ticket {
	f.t.Helper()
	ticket, err := f.store.Get(f.ctx, f.id)
	if err != nil {
		f.t.Fatal(err)
	}
	ticket.ApplyStatus(observe, time.Now())
	return ticket
}

// Ticket 33: the same agent runs implement and pull-request, so entering the
// PR stage sends no handoff. An agent that ends its turn there without opening
// the PR was never reminded and the ticket showed the generic
// "stopped without moving the ticket" reason indefinitely.
func TestAgentThatStopsWithoutOpeningThePullRequestIsRemindedOnce(t *testing.T) {
	f := newPRFixture(t, 5)
	if got := f.ticket().Stage; got != "pull-request" {
		t.Fatalf("stage: %s", got)
	}

	// An agent still working, or idle for less than the idle grace, is left alone.
	f.store.SetAgentObserver(observeDeveloper(agentstate.Running, time.Now().Add(-time.Hour)))
	f.poll()
	f.deliver()
	f.store.SetAgentObserver(observeDeveloper(agentstate.Idle, time.Now()))
	f.poll()
	f.deliver()
	if len(f.rt.messages) != 0 {
		t.Fatalf("a working or briefly idle agent is not woken: %q", f.rt.messages)
	}

	// Idle past the grace without a PR: AWF queues one round-0 wake-up and the
	// ticket is working while it is on its way.
	idle := observeDeveloper(agentstate.Idle, time.Now().Add(-time.Hour))
	f.store.SetAgentObserver(idle)
	f.poll()
	pending := f.statusWith(idle)
	if pending.Status != tickets.StatusWorking {
		t.Fatalf("while the wake-up is pending the ticket is working: %s %q", pending.Status, pending.StatusReason)
	}
	f.deliver()
	if len(f.rt.messages) != 1 {
		t.Fatalf("the idle agent is woken once into round 0: %q", f.rt.messages)
	}
	contains(t, f.rt.messages[0], "pull-request", "gh pr create", "awf ticket transition 1")

	// The wake-up is in the ticket's history like other wake-ups.
	reminded := f.statusWith(idle)
	if h := reminded.Handoff; h == nil || h.Stage != "pull-request" || h.Status != "sent" || !strings.HasPrefix(h.Purpose, "pull_request") {
		t.Fatalf("the wake-up is recorded on the ticket: %+v", reminded.Handoff)
	}
	// Still idle without a PR after the reminder: a real stop, with a reason
	// that says the PR stage has not started.
	if reminded.Status != tickets.StatusAwaitingInput || !strings.Contains(reminded.StatusReason, "no PR has been opened yet") {
		t.Fatalf("a reminded agent that stopped again awaits input with a specific reason: %s %q", reminded.Status, reminded.StatusReason)
	}

	// At most once per entry into the stage, also across a restart.
	f.poll()
	f.deliver()
	f.store.Close()
	reopened, err := tickets.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	f.store = reopened
	f.store.UseGitInspector(f.git)
	f.store.UsePullRequestHost(f.host)
	f.store.SetAgentObserver(idle)
	f.poll()
	f.deliver()
	if len(f.rt.messages) != 1 {
		t.Fatalf("the reminder is sent once per entry into the stage: %q", f.rt.messages)
	}
}

// An agent that opened the PR before it went idle is waiting for GitHub, not
// for a reminder.
func TestAgentThatOpenedThePullRequestIsNotReminded(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.store.SetAgentObserver(observeDeveloper(agentstate.Idle, time.Now().Add(-time.Hour)))
	f.poll()
	f.deliver()
	if len(f.rt.messages) != 0 {
		t.Fatalf("no wake-up while the watch has nothing to do: %q", f.rt.messages)
	}
}
