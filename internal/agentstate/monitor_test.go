package agentstate

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"agency/internal/agentruntime"
)

type fakeInspector struct {
	mu        sync.Mutex
	serverID  string
	serverErr error
	agents    map[string]agentruntime.AgentSnapshot
	errs      map[string]error
	inspected []string
}

func (f *fakeInspector) InspectAgents(_ context.Context, ids map[string]string) (string, map[string]agentruntime.AgentResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.serverErr != nil {
		return "", nil, f.serverErr
	}
	results := make(map[string]agentruntime.AgentResult)
	for id, host := range ids {
		if host != f.serverID {
			continue
		}
		f.inspected = append(f.inspected, id)
		if err := f.errs[id]; err != nil {
			results[id] = agentruntime.AgentResult{Err: err}
			continue
		}
		snapshot, ok := f.agents[id]
		if !ok {
			results[id] = agentruntime.AgentResult{Err: agentruntime.ErrAgentNotFound}
			continue
		}
		results[id] = agentruntime.AgentResult{Snapshot: snapshot}
	}
	return f.serverID, results, nil
}

func TestMonitorObservesAgentsAndTracksStateChanges(t *testing.T) {
	inspector := &fakeInspector{serverID: "host", agents: map[string]agentruntime.AgentSnapshot{
		"running":  {ID: "running", Status: "running"},
		"idle":     {ID: "idle", Status: "idle"},
		"archived": {ID: "archived", Status: "idle", Archived: true},
		"odd":      {ID: "odd", Status: "sleeping"},
	}, errs: map[string]error{"broken": errors.New("daemon timeout")}}
	clock := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	m := NewMonitor(inspector)
	m.now = func() time.Time { return clock }
	targets := []Target{{"host", "running"}, {"host", "idle"}, {"host", "archived"}, {"host", "gone"}, {"host", "broken"}, {"host", "odd"}, {"elsewhere", "remote"}}
	m.Refresh(context.Background(), targets)

	want := map[string]State{"running": Running, "idle": Idle, "archived": Missing, "gone": Missing, "broken": Unknown, "odd": Unknown, "remote": Unknown}
	for id, state := range want {
		o, ok := m.Get(id)
		if !ok || o.State != state || !o.Since.Equal(clock) || !o.ObservedAt.Equal(clock) {
			t.Errorf("%s: got %+v %v, want %s", id, o, ok, state)
		}
	}
	if o, _ := m.Get("remote"); o.Detail != "the agent is on another Paseo host" {
		t.Errorf("remote detail: %q", o.Detail)
	}
	if o, _ := m.Get("broken"); o.Detail != "daemon timeout" {
		t.Errorf("broken detail: %q", o.Detail)
	}
	for _, id := range inspector.inspected {
		if id == "remote" {
			t.Fatal("agents on other hosts must not be inspected")
		}
	}

	// Same state keeps its start time; a new state or a permission request resets it.
	start := clock
	clock = clock.Add(5 * time.Second)
	inspector.agents["running"] = agentruntime.AgentSnapshot{ID: "running", Status: "idle"}
	m.Refresh(context.Background(), []Target{{"host", "running"}, {"host", "idle"}})
	if o, _ := m.Get("idle"); !o.Since.Equal(start) || !o.ObservedAt.Equal(clock) {
		t.Errorf("unchanged idle: %+v", o)
	}
	if o, _ := m.Get("running"); o.State != Idle || !o.Since.Equal(clock) {
		t.Errorf("running became idle: %+v", o)
	}
	if _, ok := m.Get("gone"); ok {
		t.Error("agents that are no longer targets must be forgotten")
	}
	clock = clock.Add(5 * time.Second)
	inspector.agents["idle"] = agentruntime.AgentSnapshot{ID: "idle", Status: "idle", PendingPermissions: []string{"Bash"}}
	m.Refresh(context.Background(), []Target{{"host", "idle"}})
	if o, _ := m.Get("idle"); !o.Since.Equal(clock) || len(o.PendingPermissions) != 1 {
		t.Errorf("permission request: %+v", o)
	}
}

func TestMonitorReportsUnavailableRuntime(t *testing.T) {
	m := NewMonitor(&fakeInspector{serverErr: errors.New("connection refused")})
	m.Refresh(context.Background(), []Target{{"host", "agent"}})
	if o, ok := m.Get("agent"); !ok || o.State != Unknown || o.Detail != "Paseo is unavailable: connection refused" {
		t.Fatalf("got %+v %v", o, ok)
	}
	var nilMonitor *Monitor
	if _, ok := nilMonitor.Get("agent"); ok {
		t.Fatal("a nil monitor observes nothing")
	}
}
