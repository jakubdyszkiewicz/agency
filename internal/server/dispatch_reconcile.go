package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/tickets"
	"agency/internal/tracing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// DispatchLaunchBudget is how long a dispatch may take to launch. Prepare is
// bounded by two Paseo timeouts and the fetch timeout (3.5 minutes), Launch by
// one Paseo timeout, so an agent that Paseo has not created by then is not
// coming. It is a variable for tests.
var DispatchLaunchBudget = 5 * time.Minute

const (
	dispatchReconcileInterval = 5 * time.Second
	dispatchBackoffMax        = 2 * time.Minute
)

// RunDispatchReconciler resolves dispatches whose launch outcome is unconfirmed
// until ctx ends. A dispatch has no request that owns it after a failed launch
// or a restart. The agent Launch creates carries the dispatch's label, so
// reconciliation never launches an agent; it only adopts the labelled one, or
// abandons the dispatch once nothing can still appear.
func RunDispatchReconciler(ctx context.Context, store *tickets.Store) {
	type retry struct {
		failures int
		next     time.Time
	}
	retries := map[string]*retry{}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		list, err := store.UnconfirmedDispatches(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("dispatch reconciliation: list unconfirmed dispatches", "error", err)
		}
		live := map[string]bool{}
		for _, d := range list {
			live[d.Ref.DispatchID] = true
			r := retries[d.Ref.DispatchID]
			if r == nil {
				r = &retry{}
				retries[d.Ref.DispatchID] = r
			}
			if time.Now().Before(r.next) {
				continue
			}
			if reconcileDispatch(ctx, store, d) {
				r.failures = 0
				continue
			}
			r.failures++
			r.next = time.Now().Add(min(dispatchReconcileInterval<<min(r.failures, 5), dispatchBackoffMax))
		}
		for id := range retries {
			if err == nil && !live[id] {
				delete(retries, id)
			}
		}
		timer.Reset(dispatchReconcileInterval)
	}
}

// reconcileDispatch makes one attempt to resolve the dispatch. It reports false
// when it could not decide and should be retried with backoff.
func reconcileDispatch(ctx context.Context, store *tickets.Store, d tickets.UnconfirmedDispatch) bool {
	ctx, span := store.Tracer().Continue(ctx, d.Ref.TicketID, d.TraceParent, "dispatch.reconcile",
		trace.WithAttributes(attribute.String("agency.dispatch.id", d.Ref.DispatchID), attribute.String("agency.dispatch.status", d.Status)))
	outcome, lastErr := "unconfirmed", ""
	defer func() {
		span.SetAttributes(attribute.String("agency.dispatch.outcome", outcome))
		if lastErr != "" {
			tracing.End(span, errors.New(lastErr))
			return
		}
		tracing.End(span, nil)
	}()
	runtime := agentruntime.Paseo{}
	step, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	unconfirmed := func(format string, args ...any) bool {
		message := fmt.Sprintf(format, args...)
		_, _ = store.ResolveDispatch(step, d.Ref, "unconfirmed", message)
		if !strings.Contains(message, "waiting for its launch to finish") {
			lastErr = message
		}
		return false
	}
	if d.Status == "abandoned" {
		if _, err := runtime.AbandonDispatch(step, d.Ref); err != nil {
			lastErr = err.Error()
			return false
		}
		_, err := store.ResolveDispatch(step, d.Ref, "failed", "Abandoned")
		outcome = "abandoned"
		return err == nil
	}
	host, agents, err := runtime.FindDispatchAgents(step, d.Ref.DispatchID)
	switch {
	case err != nil:
		return unconfirmed("Paseo could not be asked for the dispatch's agent: %v", err)
	case len(agents) > 1:
		return unconfirmed("%d active agents carry the dispatch's label; archive all but one in Paseo, or archive the ticket to abandon the dispatch and stop them all", len(agents))
	case len(agents) == 0:
		if time.Since(d.CreatedAt) < DispatchLaunchBudget {
			return unconfirmed("Paseo has no agent for the dispatch yet; waiting for its launch to finish")
		}
		// Nothing was created in the launch budget. The workspace is archived so
		// that an agent that surfaces late is stopped.
		_, err = store.ResolveDispatch(step, d.Ref, "abandoned", "Paseo has no agent for the dispatch; no agent was launched")
		outcome = "abandoned"
		return err == nil
	}
	agent := agents[0]
	workspace := d.Ref.WorkspaceID
	if workspace == "" {
		if workspace, err = runtime.DispatchWorkspace(step, d.Ref, agent.Cwd); err != nil {
			return unconfirmed("find the workspace of agent %s: %v", agent.ID, err)
		}
	}
	claimed, err := store.Claim(step, d.Ref.TicketID, tickets.ClaimInput{Runtime: "paseo", HostID: host, WorkspaceID: workspace, AgentID: agent.ID, DispatchID: d.Ref.DispatchID, AuthSessionID: d.Ref.DispatchID})
	if err != nil {
		return unconfirmed("agent %s was found but not assigned: %v", agent.ID, err)
	}
	instructions, err := dispatchInstructions(claimed)
	if err != nil {
		return unconfirmed("build the agent's instructions: %v", err)
	}
	// The dispatch is launched. Delivery gets its own budget, as in a request.
	notify, notifyCancel := context.WithTimeout(ctx, 60*time.Second)
	defer notifyCancel()
	outcome = "adopted"
	if err := runtime.Notify(notify, host, agent.ID, instructions); err != nil {
		lastErr = "deliver the agent's instructions: " + err.Error()
		slog.Error("dispatch reconciliation: deliver instructions", "dispatch", d.Ref.DispatchID, "error", err)
	}
	return true
}
