package tickets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"agency/internal/agentstate"
	"agency/internal/github"
	"agency/internal/tracing"
	"agency/internal/workflow"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("ticket not found")

type Ticket struct {
	Agents  []Agent       `json:"agents,omitempty"`
	Handoff *AgentHandoff `json:"handoff,omitempty"`
	// Delivery is the next answer or message on its way to the current agent.
	Delivery    *AgentHandoff `json:"-"`
	NextAction  string        `json:"next_action,omitempty"`
	ID          int64         `json:"id"`
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Project     string        `json:"project,omitempty"`
	Workflow    string        `json:"workflow,omitempty"`
	Stage       string        `json:"stage,omitempty"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
	Agent       *Agent        `json:"agent,omitempty"`
	ArchivedAt  *time.Time    `json:"archived_at,omitempty"`

	// Prompt is current stage guidance from the applied workflow, not stored ticket data.
	Prompt        string              `json:"prompt,omitempty"`
	PreviousStage string              `json:"previous_stage,omitempty"`
	NextStages    []string            `json:"next_stages,omitempty"`
	Terminal      bool                `json:"terminal,omitempty"`
	Verification  *VerificationResult `json:"verification,omitempty"`
	// StageVerification is what leaving the current stage verifies, from the applied workflow.
	StageVerification *workflow.Verification `json:"stage_verification,omitempty"`
	HumanGates        []HumanGate            `json:"human_gates,omitempty"`
	Review            *ReviewSummary         `json:"review,omitempty"`
	PullRequest       *PullRequestSummary    `json:"pull_request,omitempty"`
	// CreatedBy is the subject that created the ticket; empty before project leads.
	CreatedBy string `json:"created_by,omitempty"`
	// Question is the open or most recent question of the current stage visit.
	Question *Question `json:"question,omitempty"`
	// RetroCount is set by Get for admins and leads, never for workers.
	RetroCount *int `json:"retro_count,omitempty"`
	// RetroRequests is set by Get for admins and leads, never for workers.
	RetroRequests []RetroRequest `json:"retro_requests,omitempty"`
	// RetroPending counts the retro requests that block archiving the done
	// ticket without force. It is set for every reader and is absent at zero.
	RetroPending *int `json:"retro_pending,omitempty"`
	// retro is the state of outstanding retro requests, for the status reason.
	retro *retroState
	// reminded: the latest stage handoff is this visit's round-0 reminder.
	reminded bool

	// dispatch is the dispatch that holds the ticket, for its status.
	dispatch *dispatchState

	// Status, StatusReason and AgentState are derived on read; see ApplyStatus.
	Status       Status                  `json:"status"`
	StatusReason string                  `json:"status_reason,omitempty"`
	AgentState   *agentstate.Observation `json:"agent_state,omitempty"`
}

type CreateInput struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Project     string `json:"project,omitempty"`
	Workflow    string `json:"workflow,omitempty"`
}

func (in CreateInput) Validate() error {
	if strings.TrimSpace(in.Title) == "" {
		return invalid("title is required")
	}
	if (in.Project == "") != (in.Workflow == "") {
		return invalid("project and workflow must be supplied together")
	}
	return nil
}

type Store struct {
	observe      AgentObserver
	trace        *tracing.Recorder
	idleGrace    time.Duration
	db           *sql.DB
	git          GitInspector
	checkRunner  CheckRunner
	host         github.PullRequestHost
	pollWake     chan struct{}
	pollInterval time.Duration

	// retroDelay is how long a lead's retro notice waits before its first send.
	retroDelay time.Duration

	// retroArchiveTimeout is how long a retro request blocks archiving.
	retroArchiveTimeout time.Duration

	// handoffMu serializes handoff claims; handoffTickets holds the tickets
	// whose handoff is being delivered, so that concurrent deliveries keep each
	// ticket's handoffs, answers and messages in order.
	handoffMu      sync.Mutex
	handoffTickets sync.Map

	// inflight holds the IDs of dispatches that a live request owns. An active
	// dispatch outside it lost its owner, for example in a restart, and its
	// launch outcome is unconfirmed.
	inflight sync.Map

	// Verification attempts outlive the requests that start them. lifetime ends
	// when the server stops; attemptWG lets Close wait for them to record a result.
	lifetime   context.Context
	stop       context.CancelFunc
	attemptWG  sync.WaitGroup
	attemptsMu sync.Mutex
	attempts   map[int64]*attempt
}

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// Keep writes serialized and connection-specific pragmas consistent.
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
		PRAGMA busy_timeout = 5000;
		PRAGMA journal_mode = WAL;
		CREATE TABLE IF NOT EXISTS ticket_attachments (
            id INTEGER PRIMARY KEY AUTOINCREMENT, ticket_id INTEGER NOT NULL, filename TEXT NOT NULL, mime TEXT NOT NULL, size INTEGER NOT NULL, created_at TEXT NOT NULL, stage TEXT NOT NULL, commit_hash TEXT NOT NULL, data BLOB NOT NULL, owner TEXT NOT NULL DEFAULT ''
        );
        CREATE INDEX IF NOT EXISTS ticket_attachments_ticket ON ticket_attachments(ticket_id);
		CREATE TABLE IF NOT EXISTS tickets (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL CHECK (length(trim(title)) > 0),
			description TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);
	`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize database: %w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	if err := interruptedAttempts(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("finish interrupted verifications: %w", err)
	}
	gh := github.NewGH(os.Getenv("AGENCY_SERVER_GITHUB_TOKEN"))
	gh.TokenFile = os.Getenv("AGENCY_SERVER_GITHUB_TOKEN_FILE")
	lifetime, stop := context.WithCancel(context.Background())
	return &Store{lifetime: lifetime, stop: stop, db: db, git: paseoGit{}, host: gh, pollWake: make(chan struct{}, 1), pollInterval: time.Minute, retroDelay: RetroNoticeDelay, retroArchiveTimeout: RetroArchiveTimeout}, nil
}

// StopOnDone stops running verifications once ctx ends (server shutdown).
func (s *Store) StopOnDone(ctx context.Context) {
	go func() {
		select {
		case <-ctx.Done():
			s.stop()
		case <-s.lifetime.Done():
		}
	}()
}

// Close stops running verifications, waits for them to record their result and
// closes the database.
func (s *Store) Close() error {
	s.stop()
	s.attemptWG.Wait()
	return s.db.Close()
}

func (s *Store) Create(ctx context.Context, in CreateInput) (Ticket, error) {
	ctx, span := tracing.Start(ctx, "ticket.create", attrs(tracing.String(tracing.KeyProject, in.Project), tracing.String(tracing.KeyWorkflow, in.Workflow)))
	t, err := s.create(ctx, in)
	if err == nil {
		tracing.SetTicket(ctx, t.ID)
		span.SetAttributes(tracing.String(tracing.KeyStage, t.Stage))
	}
	tracing.End(span, err)
	return t, err
}

func (s *Store) create(ctx context.Context, in CreateInput) (Ticket, error) {
	if err := in.Validate(); err != nil {
		return Ticket{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Ticket{}, err
	}
	defer tx.Rollback()
	stage := ""
	var cfg workflow.Config
	if scope, ok := ProjectScope(ctx); ok && in.Project != scope {
		return Ticket{}, fmt.Errorf("%w: a project lead can only create tickets in its own project", ErrForbidden)
	}
	if in.Project != "" {
		config, err := projectConfig(ctx, tx, in.Project)
		if err != nil {
			return Ticket{}, err
		}
		w, ok := config.Spec.Workflows[in.Workflow]
		if !ok {
			return Ticket{}, invalid("workflow %q does not exist in project %q", in.Workflow, in.Project)
		}
		stage = w.InitialStage
		cfg = config
	}
	now := time.Now().UTC()
	t := Ticket{Title: strings.TrimSpace(in.Title), Description: in.Description, Project: in.Project, Workflow: in.Workflow, Stage: stage, CreatedAt: now, UpdatedAt: now, CreatedBy: actorSubject(ctx)}
	if in.Project != "" {
		addGuidance(&t, cfg)
	}
	result, err := tx.ExecContext(ctx,
		`INSERT INTO tickets (title, description, project, workflow, stage, created_at, updated_at, created_by) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		t.Title, t.Description, t.Project, t.Workflow, t.Stage, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), t.CreatedBy)
	if err != nil {
		return Ticket{}, err
	}
	t.ID, err = result.LastInsertId()
	if err != nil {
		return Ticket{}, err
	}
	return t, tx.Commit()
}

func (s *Store) Delete(ctx context.Context, id int64) error {
	ctx, span := tracing.Start(ctx, "ticket.delete")
	err := s.deleteTicket(ctx, id)
	tracing.End(span, err)
	if err == nil {
		s.trace.DeleteTicket(id)
	}
	return err
}

func (s *Store) deleteTicket(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t, err := readTicket(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := checkProjectScope(ctx, t); err != nil {
		return err
	}
	if err := checkTransitionIdle(ctx, tx, id); err != nil {
		return err
	}
	active, err := s.activeDispatches(ctx, tx, id)
	if err != nil {
		return err
	}
	if len(active) > 0 {
		return fmt.Errorf("%w: a dispatch is in progress or its launch outcome is unconfirmed; archive the ticket to abandon it", ErrDispatchConflict)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ticket_dispatches WHERE ticket_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_handoffs WHERE ticket_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ticket_agents WHERE ticket_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ticket_transitions WHERE ticket_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM transition_attempts WHERE ticket_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM approval_notifications WHERE approval_id IN (SELECT id FROM human_approvals WHERE ticket_id = ?)`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM human_approvals WHERE ticket_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ticket_attachments WHERE ticket_id = ?`, id); err != nil {
		return err
	}
	for _, statement := range []string{
		`DELETE FROM lead_notifications WHERE question_id IN (SELECT id FROM ticket_questions WHERE ticket_id = ?) OR message_id IN (SELECT id FROM ticket_messages WHERE ticket_id = ?)`,
		`DELETE FROM ticket_questions WHERE ticket_id = ?`,
		`DELETE FROM ticket_messages WHERE ticket_id = ?`,
		`DELETE FROM ticket_retros WHERE ticket_id = ?`,
		`DELETE FROM pull_request_items WHERE pull_request_id IN (SELECT id FROM pull_requests WHERE ticket_id = ?)`,
		`DELETE FROM pull_request_rounds WHERE pull_request_id IN (SELECT id FROM pull_requests WHERE ticket_id = ?)`,
		`DELETE FROM pull_requests WHERE ticket_id = ?`,
		`DELETE FROM review_comments WHERE finding_id IN (SELECT f.id FROM review_findings f JOIN reviews r ON r.id = f.review_id WHERE r.ticket_id = ?)`,
		`DELETE FROM review_findings WHERE review_id IN (SELECT id FROM reviews WHERE ticket_id = ?)`,
		`DELETE FROM review_verdicts WHERE review_id IN (SELECT id FROM reviews WHERE ticket_id = ?)`,
		`DELETE FROM review_rounds WHERE review_id IN (SELECT id FROM reviews WHERE ticket_id = ?)`,
		`DELETE FROM reviews WHERE ticket_id = ?`,
		`DELETE FROM ticket_trace_spans WHERE ticket_id = ?`,
	} {
		args := []any{id}
		if strings.Count(statement, "?") == 2 {
			args = append(args, id)
		}
		if _, err := tx.ExecContext(ctx, statement, args...); err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM tickets WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// Version 0 is the original tickets-only schema. Existing tickets remain unassigned.
//
// Adding schema version N needs three changes together:
//  1. raise the `version > N-1` guard below to `version > N`, or every
//     database at the new version fails with "unsupported database version";
//  2. make the previous `version == N-1` branch set `PRAGMA user_version = N`;
//  3. update migration tests that drop and re-add columns to rebuild an older
//     schema, so they still end at the latest version.
func migrate(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > 20 {
		return fmt.Errorf("unsupported database version %d", version)
	}
	if version == 0 {
		_, err = tx.Exec(`
			ALTER TABLE tickets ADD COLUMN project TEXT NOT NULL DEFAULT '';
			ALTER TABLE tickets ADD COLUMN workflow TEXT NOT NULL DEFAULT '';
			ALTER TABLE tickets ADD COLUMN stage TEXT NOT NULL DEFAULT '';
			CREATE INDEX tickets_project_workflow_stage ON tickets(project, workflow, stage);
			CREATE TABLE projects (name TEXT PRIMARY KEY, config TEXT NOT NULL);
			CREATE TABLE ticket_transitions (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				ticket_id INTEGER NOT NULL,
				from_stage TEXT NOT NULL,
				to_stage TEXT NOT NULL,
				created_at TEXT NOT NULL
			);
			CREATE INDEX ticket_transitions_ticket ON ticket_transitions(ticket_id);
			PRAGMA user_version = 1;
		`)
		if err != nil {
			return err
		}
		version = 1
	}
	if version == 1 {
		_, err = tx.Exec(`
			CREATE TABLE ticket_agents (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				ticket_id INTEGER NOT NULL,
				runtime TEXT NOT NULL,
				host_id TEXT NOT NULL,
				workspace_id TEXT NOT NULL DEFAULT '',
				agent_id TEXT NOT NULL,
				claimed_at TEXT NOT NULL,
				released_at TEXT
			);
			CREATE UNIQUE INDEX ticket_agents_current ON ticket_agents(ticket_id) WHERE released_at IS NULL;
			CREATE INDEX ticket_agents_ticket ON ticket_agents(ticket_id);
			PRAGMA user_version = 2;
		`)
		if err != nil {
			return err
		}
		version = 2
	}
	if version == 2 {
		_, err = tx.Exec(`CREATE TABLE ticket_dispatches (
			id TEXT PRIMARY KEY, ticket_id INTEGER NOT NULL, status TEXT NOT NULL,
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL, error TEXT NOT NULL DEFAULT ''
		);
		CREATE UNIQUE INDEX ticket_dispatches_active ON ticket_dispatches(ticket_id) WHERE status IN ('preparing', 'launching');
		PRAGMA user_version = 3;`)
		if err != nil {
			return err
		}
		version = 3
	}
	if version == 3 {
		_, err = tx.Exec(`CREATE TABLE transition_attempts (
			id TEXT PRIMARY KEY, ticket_id INTEGER NOT NULL, status TEXT NOT NULL,
			result TEXT NOT NULL, created_at TEXT NOT NULL, workspace TEXT NOT NULL DEFAULT ''
		);
		CREATE UNIQUE INDEX transition_attempts_active ON transition_attempts(ticket_id) WHERE status = 'running';
		CREATE UNIQUE INDEX transition_attempts_workspace ON transition_attempts(workspace) WHERE status = 'running' AND workspace != '';
		CREATE INDEX transition_attempts_ticket ON transition_attempts(ticket_id, created_at);
		PRAGMA user_version = 4;`)
		if err != nil {
			return err
		}
		version = 4
	}
	if version == 4 {
		_, err = tx.Exec(`CREATE TABLE human_approvals (
			id TEXT PRIMARY KEY, ticket_id INTEGER NOT NULL, stage TEXT NOT NULL, stage_version TEXT NOT NULL,
			target TEXT NOT NULL, check_name TEXT NOT NULL, workflow_digest TEXT NOT NULL,
			agent TEXT NOT NULL, attempt_id TEXT NOT NULL, created_at TEXT NOT NULL, accepted_at TEXT,
			UNIQUE(ticket_id, stage_version, target, check_name, workflow_digest, agent)
		);
		CREATE INDEX human_approvals_ticket ON human_approvals(ticket_id);
		CREATE TABLE approval_notifications (
			approval_id TEXT PRIMARY KEY, status TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
			last_error TEXT NOT NULL DEFAULT '', next_attempt_at TEXT NOT NULL, lease_until TEXT NOT NULL DEFAULT ''
		);
		PRAGMA user_version = 5;`)
		if err != nil {
			return err
		}
		version = 5
	}
	if version == 5 {
		if _, err := tx.Exec(`ALTER TABLE tickets ADD COLUMN archived_at TEXT;
		CREATE INDEX tickets_archived_at ON tickets(archived_at);
		PRAGMA user_version = 6;`); err != nil {
			return err
		}
		version = 6
	}
	if version == 6 {
		if _, err := tx.Exec(`ALTER TABLE ticket_agents ADD COLUMN name TEXT NOT NULL DEFAULT '';
   CREATE INDEX ticket_agents_named ON ticket_agents(ticket_id, name, id);
   CREATE TABLE agent_handoffs (
    id TEXT PRIMARY KEY, ticket_id INTEGER NOT NULL, from_agent TEXT NOT NULL, to_agent TEXT NOT NULL,
    stage TEXT NOT NULL, stage_version TEXT NOT NULL, workflow_digest TEXT NOT NULL,
    source_agent TEXT NOT NULL, agent_id TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'pending',
    attempts INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '',
    launch_attempted INTEGER NOT NULL DEFAULT 0, next_attempt_at TEXT NOT NULL,
    lease_until TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL
   );
   CREATE INDEX agent_handoffs_ticket ON agent_handoffs(ticket_id, created_at);
   CREATE UNIQUE INDEX agent_handoffs_active ON agent_handoffs(ticket_id) WHERE status IN ('pending','delivering','failed');
   PRAGMA user_version = 7;`); err != nil {
			return err
		}
		if err := backfillAgentNames(tx); err != nil {
			return err
		}
		version = 7
	}

	if version == 7 {
		if _, err := tx.Exec(`ALTER TABLE ticket_agents ADD COLUMN auth_session_id TEXT NOT NULL DEFAULT '';
		PRAGMA user_version = 8;`); err != nil {
			return err
		}
		version = 8
	}

	if version == 8 {
		if _, err := tx.Exec(`CREATE TABLE reviews (
			id TEXT PRIMARY KEY, ticket_id INTEGER NOT NULL, stage TEXT NOT NULL, stage_version TEXT NOT NULL,
			workflow_digest TEXT NOT NULL, stage_agent TEXT NOT NULL, status TEXT NOT NULL,
			round INTEGER NOT NULL, max_rounds INTEGER NOT NULL, base_commit TEXT NOT NULL, approved_commit TEXT,
			checked_commit TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, finished_at TEXT
		);
		CREATE UNIQUE INDEX reviews_active ON reviews(ticket_id) WHERE status IN ('reviewing', 'changes_requested', 'escalated');
		CREATE INDEX reviews_ticket ON reviews(ticket_id, created_at);
		CREATE TABLE review_rounds (
			review_id TEXT NOT NULL, number INTEGER NOT NULL, scope TEXT NOT NULL, prev_commit TEXT NOT NULL,
			head_commit TEXT NOT NULL, changed_files TEXT NOT NULL, granted_by TEXT NOT NULL DEFAULT '',
			submitted_at TEXT NOT NULL, PRIMARY KEY (review_id, number)
		);
		CREATE TABLE review_verdicts (
			review_id TEXT NOT NULL, round INTEGER NOT NULL, reviewer TEXT NOT NULL, agent TEXT NOT NULL,
			verdict TEXT, summary TEXT NOT NULL DEFAULT '', submitted_at TEXT, PRIMARY KEY (review_id, round, reviewer)
		);
		CREATE TABLE review_findings (
			id INTEGER PRIMARY KEY AUTOINCREMENT, review_id TEXT NOT NULL, number INTEGER NOT NULL, reviewer TEXT NOT NULL,
			round_opened INTEGER NOT NULL, severity TEXT NOT NULL, status TEXT NOT NULL, file TEXT NOT NULL DEFAULT '',
			line INTEGER, title TEXT NOT NULL, body TEXT NOT NULL, reopen_count INTEGER NOT NULL DEFAULT 0,
			UNIQUE (review_id, number)
		);
		CREATE TABLE review_comments (
			id INTEGER PRIMARY KEY AUTOINCREMENT, finding_id INTEGER NOT NULL, round INTEGER NOT NULL, actor TEXT NOT NULL,
			role TEXT NOT NULL, action TEXT NOT NULL, commit_hash TEXT NOT NULL DEFAULT '', message TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		);
		CREATE INDEX review_comments_finding ON review_comments(finding_id, id);
		ALTER TABLE agent_handoffs ADD COLUMN purpose TEXT NOT NULL DEFAULT 'stage';
		ALTER TABLE agent_handoffs ADD COLUMN review_id TEXT NOT NULL DEFAULT '';
		ALTER TABLE ticket_dispatches ADD COLUMN base_ref TEXT NOT NULL DEFAULT '';
		PRAGMA user_version = 9;`); err != nil {
			return err
		}
		version = 9
	}

	if version == 9 {
		if _, err := tx.Exec(`CREATE TABLE pull_requests (
			id TEXT PRIMARY KEY, ticket_id INTEGER NOT NULL, stage TEXT NOT NULL, stage_version TEXT NOT NULL, stage_agent TEXT NOT NULL,
			repository TEXT NOT NULL, number INTEGER NOT NULL, url TEXT NOT NULL, agent_login TEXT NOT NULL, head_branch TEXT NOT NULL,
			base_branch TEXT NOT NULL, status TEXT NOT NULL, round INTEGER NOT NULL DEFAULT 0, extra_rounds INTEGER NOT NULL DEFAULT 0,
			round_open INTEGER NOT NULL DEFAULT 0, submitted_head TEXT NOT NULL, observation TEXT NOT NULL DEFAULT '{}', observed_at TEXT,
			poll_failures INTEGER NOT NULL DEFAULT 0, poll_error TEXT NOT NULL DEFAULT '', escalation TEXT NOT NULL DEFAULT '',
			merge_commit TEXT, merged_at TEXT, merged_by TEXT, created_at TEXT NOT NULL, finished_at TEXT,
			next_poll_at TEXT, no_check_polls INTEGER NOT NULL DEFAULT 0, warning TEXT NOT NULL DEFAULT '',
			resume_message TEXT NOT NULL DEFAULT '', resume_by TEXT NOT NULL DEFAULT ''
		);
		CREATE UNIQUE INDEX pull_requests_active ON pull_requests(ticket_id) WHERE status IN ('watching', 'escalated', 'closed');
		CREATE INDEX pull_requests_ticket ON pull_requests(ticket_id, created_at);
		CREATE TABLE pull_request_rounds (
			pull_request_id TEXT NOT NULL, number INTEGER NOT NULL, start_head TEXT NOT NULL, remote_head TEXT NOT NULL,
			conditions TEXT NOT NULL, items TEXT NOT NULL, granted_by TEXT NOT NULL DEFAULT '', message TEXT NOT NULL DEFAULT '',
			opened_at TEXT NOT NULL, submitted_at TEXT, submitted_head TEXT, PRIMARY KEY (pull_request_id, number)
		);
		CREATE TABLE pull_request_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT, pull_request_id TEXT NOT NULL, kind TEXT NOT NULL, label TEXT NOT NULL,
			external_id TEXT NOT NULL, reply_to TEXT NOT NULL DEFAULT '', url TEXT NOT NULL, author TEXT NOT NULL DEFAULT '',
			path TEXT NOT NULL DEFAULT '', line INTEGER, excerpt TEXT NOT NULL DEFAULT '', run_id TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL, last_external_at TEXT NOT NULL, last_agent_at TEXT,
			UNIQUE (pull_request_id, label), UNIQUE (pull_request_id, kind, external_id)
		);
		ALTER TABLE agent_handoffs ADD COLUMN pull_request_id TEXT NOT NULL DEFAULT '';
		PRAGMA user_version = 10;`); err != nil {
			return err
		}
		version = 10
	}

	if version == 10 {
		if _, err := tx.Exec(migrateLead); err != nil {
			return err
		}
		version = 11
	}
	if version == 11 {
		// The server URL a lead was started with; its dispatches use it.
		if _, err := tx.Exec(`ALTER TABLE lead_sessions ADD COLUMN server_url TEXT NOT NULL DEFAULT '';
PRAGMA user_version = 12;`); err != nil {
			return err
		}
		version = 12
	}
	if version == 12 {
		// The handoff loop looks for due work several times a second; this keeps
		// the lookup to the few undelivered rows however long the history grows.
		if _, err := tx.Exec(`CREATE INDEX agent_handoffs_due ON agent_handoffs(created_at) WHERE status IN ('pending','delivering');
PRAGMA user_version = 13;`); err != nil {
			return err
		}
		version = 13
	}
	if version == 13 {
		if _, err := tx.Exec(`CREATE TABLE ticket_retros (
  id INTEGER PRIMARY KEY AUTOINCREMENT, ticket_id INTEGER NOT NULL, number INTEGER NOT NULL, stage TEXT NOT NULL,
  author TEXT NOT NULL, agent_name TEXT NOT NULL DEFAULT '', ticket_agent_id INTEGER, agent_id TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL, created_at TEXT NOT NULL, UNIQUE (ticket_id, number)
);
PRAGMA user_version = 14;`); err != nil {
			return err
		}
		version = 14
	}
	if version == 14 {
		// Retro requests are agent_handoffs rows with purpose 'retro': not stage
		// handoffs, and at most one per session on a ticket.
		if _, err := tx.Exec(`DROP INDEX agent_handoffs_active;
CREATE UNIQUE INDEX agent_handoffs_active ON agent_handoffs(ticket_id) WHERE status IN ('pending','delivering','failed') AND purpose NOT IN ('question','message','retro');
CREATE UNIQUE INDEX agent_handoffs_retro ON agent_handoffs(ticket_id, agent_id) WHERE purpose = 'retro';
PRAGMA user_version = 15;`); err != nil {
			return err
		}
		version = 15
	}
	if version == 15 {
		// Retro notices: one open batch per project, covering a range of retros.
		if _, err := tx.Exec(`ALTER TABLE lead_notifications ADD COLUMN project TEXT NOT NULL DEFAULT '';
ALTER TABLE lead_notifications ADD COLUMN retro_from INTEGER;
ALTER TABLE lead_notifications ADD COLUMN retro_to INTEGER;
CREATE UNIQUE INDEX lead_notifications_retro ON lead_notifications(project) WHERE kind = 'retro' AND status IN ('pending','failed');
PRAGMA user_version = 16;`); err != nil {
			return err
		}
		version = 16
	}
	if version == 16 {
		// A dispatch records where Paseo placed it, and one whose launch outcome
		// is unconfirmed stays reserved until Agency resolves it.
		if _, err := tx.Exec(`ALTER TABLE ticket_dispatches ADD COLUMN host_id TEXT NOT NULL DEFAULT '';
ALTER TABLE ticket_dispatches ADD COLUMN workspace_id TEXT NOT NULL DEFAULT '';
DROP INDEX ticket_dispatches_active;
CREATE UNIQUE INDEX ticket_dispatches_active ON ticket_dispatches(ticket_id) WHERE status IN ('preparing', 'launching', 'unconfirmed');
PRAGMA user_version = 17;`); err != nil {
			return err
		}
		version = 17
	}
	if version == 17 {
		// Queued rows carry the W3C traceparent of the span that queued them, so
		// their later deliveries continue that trace.
		if _, err := tx.Exec(`ALTER TABLE agent_handoffs ADD COLUMN trace_parent TEXT NOT NULL DEFAULT '';
ALTER TABLE approval_notifications ADD COLUMN trace_parent TEXT NOT NULL DEFAULT '';
ALTER TABLE lead_notifications ADD COLUMN trace_parent TEXT NOT NULL DEFAULT '';
ALTER TABLE ticket_dispatches ADD COLUMN trace_parent TEXT NOT NULL DEFAULT '';
PRAGMA user_version = 18;`); err != nil {
			return err
		}
		version = 18
	}
	if version == 18 {
		// The commit the worktree actually started from, which can differ from
		// what base_ref names once dispatch fetches the remote.
		if _, err := tx.Exec(`ALTER TABLE ticket_dispatches ADD COLUMN base_commit TEXT NOT NULL DEFAULT '';
PRAGMA user_version = 19;`); err != nil {
			return err
		}
		version = 19
	}
	if version == 19 {
		// The ticket's trace: one durable span per ticket, stage visit and agent
		// turn, kept here so a restart can end them with the same IDs.
		if _, err := tx.Exec(`CREATE TABLE ticket_trace_spans (
  span_id TEXT PRIMARY KEY,
  ticket_id INTEGER NOT NULL,
  kind TEXT NOT NULL,
  trace_id TEXT NOT NULL,
  parent_span_id TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL,
  stage TEXT NOT NULL DEFAULT '',
  agent_name TEXT NOT NULL DEFAULT '',
  agent_id TEXT NOT NULL DEFAULT '',
  auth_session_id TEXT NOT NULL DEFAULT '',
  start_time INTEGER NOT NULL,
  end_time INTEGER,
  attributes TEXT NOT NULL DEFAULT '[]',
  links TEXT NOT NULL DEFAULT '[]'
);
CREATE INDEX ticket_trace_spans_ticket ON ticket_trace_spans(ticket_id, kind, end_time);
PRAGMA user_version = 20;`); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// SetAgentObserver lets deliveries queue behind a recipient's running turn.
func (s *Store) SetAgentObserver(observe AgentObserver) { s.observe = observe }

const migrateLead = `
CREATE TABLE lead_sessions (
  id TEXT PRIMARY KEY, project TEXT NOT NULL, agent_name TEXT NOT NULL, status TEXT NOT NULL,
  runtime TEXT NOT NULL DEFAULT 'paseo', host_id TEXT NOT NULL DEFAULT '', workspace_id TEXT NOT NULL DEFAULT '',
  agent_id TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '', started_by TEXT NOT NULL,
  created_at TEXT NOT NULL, ended_at TEXT, ended_by TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX lead_sessions_current ON lead_sessions(project) WHERE status IN ('preparing', 'launching', 'active');
CREATE TABLE ticket_questions (
  id INTEGER PRIMARY KEY AUTOINCREMENT, ticket_id INTEGER NOT NULL, number INTEGER NOT NULL,
  stage TEXT NOT NULL, stage_version TEXT NOT NULL, agent_name TEXT NOT NULL, ticket_agent_id INTEGER NOT NULL,
  body TEXT NOT NULL, status TEXT NOT NULL, escalation TEXT NOT NULL DEFAULT '', escalated_by TEXT NOT NULL DEFAULT '',
  answer TEXT NOT NULL DEFAULT '', answered_by TEXT NOT NULL DEFAULT '', cancel_reason TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL, finished_at TEXT, UNIQUE (ticket_id, number)
);
CREATE UNIQUE INDEX ticket_questions_open ON ticket_questions(ticket_id) WHERE status IN ('open', 'escalated');
CREATE TABLE ticket_messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT, ticket_id INTEGER NOT NULL, number INTEGER NOT NULL, stage TEXT NOT NULL,
  sender TEXT NOT NULL, direction TEXT NOT NULL, agent_name TEXT NOT NULL DEFAULT '', ticket_agent_id INTEGER,
  body TEXT NOT NULL, interrupt INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL, cancel_reason TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL, delivered_at TEXT, UNIQUE (ticket_id, number)
);
CREATE TABLE lead_notifications (
  id TEXT PRIMARY KEY, kind TEXT NOT NULL, question_id INTEGER, message_id INTEGER,
  lead_session_id TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '', next_attempt_at TEXT NOT NULL, lease_until TEXT NOT NULL DEFAULT ''
);
CREATE INDEX lead_notifications_status ON lead_notifications(status, next_attempt_at);
ALTER TABLE tickets ADD COLUMN created_by TEXT NOT NULL DEFAULT '';
ALTER TABLE ticket_dispatches ADD COLUMN dispatched_by TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_handoffs ADD COLUMN question_id INTEGER;
ALTER TABLE agent_handoffs ADD COLUMN message_id INTEGER;
ALTER TABLE agent_handoffs ADD COLUMN behavior TEXT NOT NULL DEFAULT 'steer';
DROP INDEX agent_handoffs_active;
CREATE UNIQUE INDEX agent_handoffs_active ON agent_handoffs(ticket_id) WHERE status IN ('pending','delivering','failed') AND purpose NOT IN ('question','message');
CREATE INDEX agent_handoffs_collaboration ON agent_handoffs(ticket_id) WHERE purpose IN ('question','message');
PRAGMA user_version = 11;`
