package tickets

import (
	"context"
	"fmt"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/tracing"
	"agency/internal/workflow"
)

type WorkspaceArchiveResult struct {
	Status string `json:"status" yaml:"status"`
	Error  string `json:"error,omitempty" yaml:"error,omitempty"`
	// DirectoryLeftBehind is a directory Paseo kept when it archived the
	// workspace, such as a worktree with uncommitted changes.
	DirectoryLeftBehind       string `json:"directory_left_behind,omitempty" yaml:"directory_left_behind,omitempty"`
	DirectoryLeftBehindReason string `json:"directory_left_behind_reason,omitempty" yaml:"directory_left_behind_reason,omitempty"`
}

type ArchiveResult struct {
	Ticket           Ticket                 `json:"ticket" yaml:"ticket"`
	Changed          bool                   `json:"changed" yaml:"changed"`
	WorkspaceArchive WorkspaceArchiveResult `json:"workspace_archive" yaml:"workspace_archive"`
}

// WorkspaceArchiveTimeout bounds the best-effort Paseo workspace archive.
const WorkspaceArchiveTimeout = 60 * time.Second

// Archive hides a ticket from the default board in any stage and archives its
// Paseo workspace, which stops its agents. History is kept.
//
// Unless force is set, archiving a done ticket fails with ErrConflict while
// its retro requests are outstanding, so that the retros are not lost.
func (s *Store) Archive(ctx context.Context, id int64, force bool) (ArchiveResult, error) {
	ctx, span := tracing.Start(ctx, "ticket.archive", attrs(tracing.Bool("agency.archive.forced", force)))
	res, err := s.archive(ctx, id, force)
	if err == nil {
		span.SetAttributes(tracing.String("agency.workspace_archive.status", res.WorkspaceArchive.Status))
	}
	tracing.End(span, err)
	return res, err
}

func (s *Store) archive(ctx context.Context, id int64, force bool) (ArchiveResult, error) {
	ctx = s.spanScope(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ArchiveResult{}, err
	}
	defer tx.Rollback()
	t, err := readTicket(ctx, tx, id)
	if err != nil {
		return ArchiveResult{}, err
	}
	if err := checkProjectScope(ctx, t); err != nil {
		return ArchiveResult{}, err
	}
	if err := checkTransitionIdle(ctx, tx, id); err != nil {
		return ArchiveResult{}, err
	}
	var c workflow.Config
	if t.Project != "" {
		if c, err = projectConfig(ctx, tx, t.Project); err != nil {
			return ArchiveResult{}, err
		}
	}
	changed := t.ArchivedAt == nil
	if changed {
		// A launch that is still in flight would claim the ticket after the archive.
		// A dispatch that lost its request is abandoned; Claim rejects the archived
		// ticket, and the agent it created is archived below.
		active, err := s.activeDispatches(ctx, tx, id)
		if err != nil {
			return ArchiveResult{}, err
		}
		for _, d := range active {
			if d.InFlight {
				return ArchiveResult{}, fmt.Errorf("%w: a dispatch is in progress; try again in a moment", ErrDispatchConflict)
			}
		}
		for _, d := range active {
			if _, err := tx.ExecContext(ctx, `UPDATE ticket_dispatches SET status = 'abandoned', error = ?, updated_at = ? WHERE id = ?`, "Ticket archived", time.Now().UTC().Format(time.RFC3339Nano), d.ID); err != nil {
				return ArchiveResult{}, err
			}
		}
		if !force {
			requests, err := loadRetroRequests(ctx, tx, id)
			if err != nil {
				return ArchiveResult{}, err
			}
			if outstanding := outstandingRetroRequests(requests, time.Now(), s.retroArchiveTimeout); len(outstanding) > 0 {
				return ArchiveResult{}, retroArchiveConflict(outstanding, s.retroArchiveTimeout)
			}
		}
		now := time.Now().UTC()
		t.ArchivedAt, t.UpdatedAt = &now, now
		if _, err := tx.ExecContext(ctx, `UPDATE tickets SET archived_at = ?, updated_at = ? WHERE id = ?`, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), id); err != nil {
			return ArchiveResult{}, err
		}
		traceArchive(ctx, tx, id, now)
		// Queued work for an abandoned ticket must not reach an agent.
		if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status = 'canceled', last_error = 'Ticket archived' WHERE ticket_id = ? AND status IN ('pending', 'failed')`, id); err != nil {
			return ArchiveResult{}, err
		}
		if err := cancelCollaboration(ctx, tx, id, "ticket archived"); err != nil {
			return ArchiveResult{}, err
		}
		if _, err := cancelReviews(ctx, tx, "Ticket archived", false, `ticket_id = ?`, id); err != nil {
			return ArchiveResult{}, err
		}
		// Archiving ends the watch; the PR itself is left alone on GitHub.
		if w, err := activeWatch(ctx, tx, id); err != nil {
			return ArchiveResult{}, err
		} else if w != nil {
			if err := abandonWatch(ctx, tx, w, "Ticket archived"); err != nil {
				return ArchiveResult{}, err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE approval_notifications SET status = 'canceled', last_error = 'Ticket archived' WHERE status IN ('pending', 'failed') AND approval_id IN (SELECT id FROM human_approvals WHERE ticket_id = ?)`, id); err != nil {
			return ArchiveResult{}, err
		}
	}
	if err := s.commit(ctx, tx); err != nil {
		return ArchiveResult{}, err
	}
	if t.Project != "" {
		addGuidance(&t, c)
	}
	result := ArchiveResult{Ticket: t, Changed: changed, WorkspaceArchive: WorkspaceArchiveResult{Status: "not_linked"}}
	// Runtime cleanup is best effort after the durable ticket archive. A retry can
	// finish a previous unavailable archive without changing the original stamp.
	if status, err := s.cleanAbandonedDispatches(ctx, id); err != nil {
		result.WorkspaceArchive = WorkspaceArchiveResult{Status: "unavailable", Error: fmt.Sprintf("Ticket archived; the agent of an abandoned dispatch could not be archived: %v. Retry ticket archive to try again.", err)}
		return result, nil
	} else if status != "" {
		result.WorkspaceArchive.Status = status
	}
	if t.Agent == nil || t.Agent.WorkspaceID == "" {
		return result, nil
	}
	if t.Agent.Runtime != "paseo" {
		result.WorkspaceArchive = WorkspaceArchiveResult{Status: "unavailable", Error: "unsupported linked agent runtime"}
		return result, nil
	}
	// Paseo stops a workspace's live agents before archiving it, which can take
	// several seconds on a busy host. Give up only well before the HTTP deadline.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), WorkspaceArchiveTimeout)
	defer cancel()
	status, kept, err := (agentruntime.Paseo{}).ArchiveWorkspace(cleanup, t.Agent.HostID, t.Agent.WorkspaceID)
	if err != nil {
		result.WorkspaceArchive = WorkspaceArchiveResult{Status: "unavailable", Error: fmt.Sprintf("Ticket archived; Paseo workspace archive could not be confirmed: %v. Retry ticket archive to try again.", err)}
	} else {
		result.WorkspaceArchive.Status = status
		if kept != nil {
			result.WorkspaceArchive.DirectoryLeftBehind, result.WorkspaceArchive.DirectoryLeftBehindReason = kept.Path, kept.Reason
		}
	}
	return result, nil
}

// cleanAbandonedDispatches archives the agents and workspace that abandoned
// dispatches of the ticket created, and finishes them. It returns "archived" or
// "not_active", or "" when no dispatch awaits cleanup.
func (s *Store) cleanAbandonedDispatches(ctx context.Context, ticketID int64) (string, error) {
	abandoned, err := s.queryDispatches(ctx, s.db, `d.ticket_id = ? AND d.status = 'abandoned'`, ticketID)
	if err != nil || len(abandoned) == 0 {
		return "", err
	}
	status := "not_active"
	for _, d := range abandoned {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), WorkspaceArchiveTimeout)
		archived, err := (agentruntime.Paseo{}).AbandonDispatch(cleanup, d.ref())
		cancel()
		if err != nil {
			return "", err
		}
		if archived {
			status = "archived"
		}
		if _, err := s.ResolveDispatch(ctx, d.ref(), "failed", "Abandoned"); err != nil {
			return "", err
		}
	}
	return status, nil
}
