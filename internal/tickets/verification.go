package tickets

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"time"

	"awf/internal/agentruntime"
	"awf/internal/verification"
	"awf/internal/workflow"
)

var ErrVerificationBusy = errors.New("transition verification is already running")

type VerificationResult struct {
	ID             string                     `json:"id" yaml:"id"`
	TicketID       int64                      `json:"ticket_id" yaml:"ticket_id"`
	From           string                     `json:"from" yaml:"from"`
	To             string                     `json:"to" yaml:"to"`
	Status         string                     `json:"status" yaml:"status"`
	Workspace      string                     `json:"workspace,omitempty" yaml:"workspace,omitempty"`
	Commit         string                     `json:"commit,omitempty" yaml:"commit,omitempty"`
	WorkflowDigest string                     `json:"workflow_digest" yaml:"workflow_digest"`
	Definition     workflow.Verification      `json:"definition" yaml:"definition"`
	Agent          *Agent                     `json:"agent,omitempty" yaml:"agent,omitempty"`
	Checks         []verification.CheckResult `json:"checks" yaml:"checks"`
	Error          string                     `json:"error,omitempty" yaml:"error,omitempty"`
	StartedAt      time.Time                  `json:"started_at" yaml:"started_at"`
	FinishedAt     *time.Time                 `json:"finished_at,omitempty" yaml:"finished_at,omitempty"`
}

type VerificationFailure struct {
	Result VerificationResult `json:"verification"`
}

func (f *VerificationFailure) Error() string {
	if f.Result.Status == "waiting_for_human" {
		return "human approval required: " + f.Result.Error
	}
	return "transition verification failed: " + f.Result.Error
}

func checkTransitionIdle(ctx context.Context, db querier, id int64) error {
	var running int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM transition_attempts WHERE ticket_id = ? AND status = 'running'`, id).Scan(&running); err != nil {
		return err
	}
	if running > 0 {
		return ErrVerificationBusy
	}
	return nil
}

func latestVerification(ctx context.Context, db querier, id int64) (*VerificationResult, error) {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT result FROM transition_attempts WHERE ticket_id = ? ORDER BY created_at DESC LIMIT 1`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var result VerificationResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func configDigest(config workflow.Config) string {
	data, _ := json.Marshal(config)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

// Reserve in SQLite, release the transaction while commands run, and atomically
// record the result with any accepted stage change. No client verdict is trusted.
func (s *Store) verifiedTransition(ctx context.Context, tx *sql.Tx, ticket Ticket, target string, config workflow.Config, spec workflow.Verification) (Ticket, error) {
	result := VerificationResult{ID: rand.Text(), TicketID: ticket.ID, From: ticket.Stage, To: target, Status: "running", WorkflowDigest: configDigest(config), Definition: spec, Agent: ticket.Agent, StartedAt: time.Now().UTC(), Checks: []verification.CheckResult{}}
	data, err := json.Marshal(result)
	if err != nil {
		return Ticket{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO transition_attempts (id, ticket_id, status, result, created_at) VALUES (?, ?, 'running', ?, ?)`, result.ID, ticket.ID, string(data), result.StartedAt.Format(time.RFC3339Nano)); err != nil {
		return Ticket{}, err
	}
	if err := tx.Commit(); err != nil {
		return Ticket{}, err
	}

	checkCtx, cancel := context.WithTimeout(ctx, workflow.MaxVerificationDuration)
	defer cancel()
	hasCommands := false
	for _, check := range spec.Checks {
		hasCommands = hasCommands || check.Kind == "command"
	}
	if hasCommands {
		if ticket.Agent == nil || ticket.Agent.Runtime != "paseo" {
			err = errors.New("command verification requires a claimed ticket with a registered Paseo worker workspace")
		} else {
			result.Workspace, err = (agentruntime.Paseo{}).ResolveWorkspace(checkCtx, ticket.Agent.HostID, ticket.Agent.WorkspaceID, ticket.Agent.AgentID)
		}
		if err == nil {
			data, _ := json.Marshal(result)
			if _, lockErr := s.db.ExecContext(checkCtx, `UPDATE transition_attempts SET workspace = ?, result = ? WHERE id = ? AND status = 'running'`, result.Workspace, string(data), result.ID); lockErr != nil {
				err = fmt.Errorf("worker workspace could not be reserved for verification (it may already be checking another ticket): %w", lockErr)
			}
		}
		if err == nil {
			gitCtx, gitCancel := context.WithTimeout(checkCtx, 3*time.Second)
			if head, err := exec.CommandContext(gitCtx, "git", "-C", result.Workspace, "rev-parse", "HEAD").Output(); err == nil {
				result.Commit = strings.TrimSpace(string(head))
			}
			gitCancel()
		}
	}
	result.Status = "passed"
	if err == nil {
		for _, check := range spec.Checks {
			var checked verification.CheckResult
			if check.Kind == "human-approval" {
				checked = verification.CheckResult{Name: check.Name, Kind: check.Kind, Status: "waiting_for_human"}
				gate, gateErr := s.humanGate(checkCtx, ticket, result, check.Name)
				if gateErr != nil {
					checked.Status, checked.Error = "error", gateErr.Error()
				} else {
					checked.ApprovalID = gate.ID
					if gate.Status == "accepted" {
						checked.Status = "passed"
					} else {
						checked.Error = "Waiting for a human to accept this stage. End your turn and wait for AWF to wake you. Do not approve the gate yourself, poll, or change repository files while waiting."
					}
				}
			} else {
				checked = verification.Run(checkCtx, result.Workspace, []workflow.Check{check})[0]
			}
			result.Checks = append(result.Checks, checked)
			if checked.Status != "passed" {
				err = fmt.Errorf("check %q %s: %s", check.Name, checked.Status, checked.Error)
				if checked.Status == "waiting_for_human" {
					result.Status = "waiting_for_human"
				}
				break
			}
		}
		if err == nil {
			err = checkCtx.Err()
		}
	}
	if err != nil {
		if result.Status != "waiting_for_human" {
			result.Status = "failed"
		}
		result.Error = err.Error()
	}

	// Persist even when the request was canceled. Cancellation never permits a move.
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	finish, err := s.db.BeginTx(finishCtx, nil)
	if err != nil {
		return Ticket{}, err
	}
	defer finish.Rollback()
	current, err := readTicket(finishCtx, finish, ticket.ID)
	if err != nil {
		return Ticket{}, err
	}
	latest, err := projectConfig(finishCtx, finish, ticket.Project)
	if err != nil {
		return Ticket{}, err
	}
	if current.Stage != ticket.Stage || !current.UpdatedAt.Equal(ticket.UpdatedAt) || !reflect.DeepEqual(current.Agent, ticket.Agent) || configDigest(latest) != result.WorkflowDigest {
		result.Status, result.Error = "failed", "ticket, worker association, or workflow changed during verification; the result cannot authorize this transition"
	}
	if ctx.Err() != nil {
		result.Status, result.Error = "failed", ctx.Err().Error()
	}
	now := time.Now().UTC()
	result.FinishedAt = &now
	data, err = json.Marshal(result)
	if err != nil {
		return Ticket{}, err
	}
	if _, err := finish.ExecContext(finishCtx, `UPDATE transition_attempts SET status = ?, result = ? WHERE id = ? AND status = 'running'`, result.Status, string(data), result.ID); err != nil {
		return Ticket{}, err
	}
	if result.Status == "passed" {
		if _, err := finish.ExecContext(finishCtx, `UPDATE tickets SET stage = ?, updated_at = ? WHERE id = ?`, target, now.Format(time.RFC3339Nano), ticket.ID); err != nil {
			return Ticket{}, err
		}
		if _, err := finish.ExecContext(finishCtx, `INSERT INTO ticket_transitions (ticket_id, from_stage, to_stage, created_at) VALUES (?, ?, ?, ?)`, ticket.ID, ticket.Stage, target, now.Format(time.RFC3339Nano)); err != nil {
			return Ticket{}, err
		}
	}
	if err := finish.Commit(); err != nil {
		return Ticket{}, err
	}
	if result.Status != "passed" {
		return Ticket{}, &VerificationFailure{Result: result}
	}
	ticket.PreviousStage, ticket.Stage, ticket.UpdatedAt, ticket.Verification = ticket.Stage, target, now, &result
	addGuidance(&ticket, config.Spec.Workflows[ticket.Workflow])
	return ticket, nil
}
