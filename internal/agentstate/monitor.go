// Package agentstate observes the runtime state of ticket agents in the
// background and keeps the latest observations in memory, so API reads can
// report whether an agent is running or waiting without calling the runtime.
package agentstate

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"agency/internal/agentruntime"
)

type State string

const (
	Initializing State = "initializing"
	Running      State = "running"
	Idle         State = "idle"
	Error        State = "error"
	// Closed means Paseo unloaded the session from memory; a message resumes it.
	Closed State = "closed"
	// Missing means the runtime no longer has the session or it is archived.
	Missing State = "missing"
	// Unknown means Agency could not observe the agent; Detail says why.
	Unknown State = "unknown"
)

// Observation is the latest known state of one agent session.
type Observation struct {
	AgentID            string    `json:"agent_id" yaml:"agent_id"`
	State              State     `json:"state" yaml:"state"`
	PendingPermissions []string  `json:"pending_permissions,omitempty" yaml:"pending_permissions,omitempty"`
	Detail             string    `json:"detail,omitempty" yaml:"detail,omitempty"`
	Since              time.Time `json:"since" yaml:"since"`
	ObservedAt         time.Time `json:"observed_at" yaml:"observed_at"`
}

// Target is an agent session to observe.
type Target struct {
	HostID  string
	AgentID string
}

// Inspector reads agent sessions from the runtime.
type Inspector interface {
	InspectAgents(context.Context, map[string]string) (string, map[string]agentruntime.AgentResult, error)
}

// Monitor holds the latest observation of each observed agent.
type Monitor struct {
	inspector Inspector
	now       func() time.Time
	mu        sync.RWMutex
	byAgent   map[string]Observation
	onChange  func(context.Context, []Change)
}

// Change is an observed state change of an agent: its first observation, or a
// different state or a permission request starting or ending. Previous is nil
// for the first observation since the agent became a target.
type Change struct {
	Observation Observation
	HostID      string
	Previous    *Observation
}

// OnChange sets a callback that receives the changes of each Refresh, after
// the monitor released its lock. Ticks that see no change do not call it.
func (m *Monitor) OnChange(f func(context.Context, []Change)) { m.onChange = f }

func NewMonitor(inspector Inspector) *Monitor {
	return &Monitor{inspector: inspector, now: time.Now, byAgent: map[string]Observation{}}
}

// Get returns the latest observation of an agent, if it is being observed.
func (m *Monitor) Get(agentID string) (Observation, bool) {
	if m == nil {
		return Observation{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	o, ok := m.byAgent[agentID]
	return o, ok
}

// Refresh observes the targets and forgets agents that are no longer targets.
func (m *Monitor) Refresh(ctx context.Context, targets []Target) {
	observed := make([]Observation, len(targets))
	serverID, hostErr := "", error(nil)
	var snapshots map[string]agentruntime.AgentResult
	if len(targets) > 0 {
		ids := make(map[string]string, len(targets))
		for _, target := range targets {
			ids[target.AgentID] = target.HostID
		}
		serverID, snapshots, hostErr = m.inspector.InspectAgents(ctx, ids)
	}
	for i, target := range targets {
		switch {
		case hostErr != nil:
			observed[i] = Observation{AgentID: target.AgentID, State: Unknown, Detail: "Paseo is unavailable: " + hostErr.Error()}
		case target.HostID != serverID:
			observed[i] = Observation{AgentID: target.AgentID, State: Unknown, Detail: "the agent is on another Paseo host"}
		default:
			result, ok := snapshots[target.AgentID]
			if !ok {
				result.Err = errors.New("Paseo did not return an agent observation")
			}
			observed[i] = observation(target.AgentID, result.Snapshot, result.Err)
		}
	}

	if ctx.Err() != nil {
		return
	}
	now := m.now().UTC()
	var changes []Change
	m.mu.Lock()
	next := make(map[string]Observation, len(observed))
	for i, o := range observed {
		o.ObservedAt, o.Since = now, now
		previous, had := m.byAgent[o.AgentID]
		if had && sameState(previous, o) {
			o.Since = previous.Since
		} else {
			change := Change{Observation: o, HostID: targets[i].HostID} //nolint:gosec // observed is made with len(targets)
			if had {
				p := previous
				change.Previous = &p
			}
			changes = append(changes, change)
		}
		next[o.AgentID] = o
	}
	m.byAgent = next
	m.mu.Unlock()
	if len(changes) > 0 && m.onChange != nil {
		m.onChange(ctx, changes)
	}
}

func observation(agentID string, snapshot agentruntime.AgentSnapshot, err error) Observation {
	o := Observation{AgentID: agentID}
	switch {
	case errors.Is(err, agentruntime.ErrAgentNotFound):
		o.State = Missing
	case err != nil:
		o.State, o.Detail = Unknown, err.Error()
	case snapshot.Archived:
		o.State = Missing
	default:
		o.State, o.PendingPermissions = runtimeState(snapshot.Status), snapshot.PendingPermissions
		if o.State == Unknown {
			o.Detail = "Paseo reported an unrecognized status " + snapshot.Status
		}
	}
	return o
}

func runtimeState(status string) State {
	switch State(status) {
	case Initializing, Running, Idle, Error, Closed:
		return State(status)
	}
	return Unknown
}

// A permission request starting or ending counts as a state change.
func sameState(a, b Observation) bool {
	return a.State == b.State && (len(a.PendingPermissions) > 0) == (len(b.PendingPermissions) > 0)
}

// Run refreshes the targets on every interval until the context ends.
func (m *Monitor) Run(ctx context.Context, interval time.Duration, targets func(context.Context) ([]Target, error)) {
	for {
		current, err := targets(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("agent state targets", "error", err)
		} else if err == nil {
			m.Refresh(ctx, current)
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
