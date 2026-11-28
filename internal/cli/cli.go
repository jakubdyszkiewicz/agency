package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/agentstate"
	"agency/internal/server"
	"agency/internal/tickets"
	"agency/internal/tracing"
	"agency/internal/version"
	"agency/internal/workflow"
)

const usage = `Usage:
  agency version
  agency serve
  agency token issue --name NAME [--scope SCOPES]
  agency apply -f FILE [--server URL]
  agency project show [--server URL] [PROJECT]
  agency project retro list [--since TIME] [--server URL] [-o json] [PROJECT]
  agency project lead start [--replace] [--server URL] PROJECT
  agency project lead stop [--server URL] PROJECT
  agency project lead show [--server URL] PROJECT
  agency ticket create --title TITLE [--description TEXT] [--project PROJECT] [--workflow WORKFLOW] [--server URL]
  agency ticket list [--project PROJECT] [--workflow WORKFLOW] [--status STATUS] [--archived] [--server URL]
  agency ticket edit [--title TITLE] [--description TEXT | --description-file FILE] [--server URL] ID
  agency ticket show [--server URL] ID
  agency ticket dispatch [--agent-runtime=paseo] [--paseo-provider=PROVIDER] [--paseo-thinking=LEVEL] [--base=main] [--server URL] ID
  agency ticket instructions [--server URL] ID
  agency ticket claim [--agent-id ID] [--host-id ID] [--workspace-id ID] [--handoff] [--server URL] ID
  agency ticket transition [--server URL] ID
  agency ticket accept [--approval APPROVAL_ID] [--server URL] ID
  agency ticket delete [--server URL] ID
  agency ticket archive [--force] [--server URL] ID
  agency ticket review show [--round N] [--server URL] ID
  agency ticket review reply [--fixed] [--dispute] [--resolve] [--reopen] [-m MESSAGE] [--server URL] ID FINDING
  agency ticket review submit [-m SUMMARY] [--server URL] ID
  agency ticket review decide --dismiss|--uphold [--all] [-m MESSAGE] [--server URL] ID [FINDING]
  agency ticket review finding add [--severity S] [--file FILE] [--line N] [--title TITLE] [-m BODY] [-f FILE] [--server URL] ID
  agency ticket review finding edit [--severity S] [--file FILE] [--line N] [--title TITLE] [-m BODY] [--server URL] ID FINDING
  agency ticket review finding delete [--server URL] ID FINDING
  agency ticket pr escalate -m MESSAGE [--server URL] ID
  agency ticket pr resume [--rounds N] [-m MESSAGE] [--server URL] ID
  agency ticket question ask -m MESSAGE [--server URL] ID
  agency ticket question list [--status open|escalated] [--project PROJECT] [--server URL]
  agency ticket question show [--server URL] ID [Q1]
  agency ticket question answer -m MESSAGE [--server URL] ID Q1
  agency ticket question escalate -m MESSAGE [--server URL] ID Q1
  agency ticket message send [--interrupt] -m MESSAGE [--server URL] ID
  agency ticket message list [--server URL] ID
  agency ticket verification list [--server URL] [-o json] ID
  agency ticket trace [--since TIME] [--errors] [--all] [--server URL] [-o json] ID
  agency ticket retro submit [-m TEXT] [--file FILE] [--server URL] ID
  agency ticket retro list [--server URL] ID
  agency ticket retro request [--server URL] [-o json] ID
  agency ticket attachment upload ID FILE [--commit COMMIT] [--server URL]
  agency ticket attachment list ID [--server URL]
  agency ticket attachment download ID ATTACHMENT_ID --file FILE [--server URL]
  agency ticket attachment delete ID ATTACHMENT_ID [--server URL]

Version (also --version) prints the version, commit and build date of the executable.
AGENCY_SERVER sets the default server URL (http://127.0.0.1:8080).
AGENCY_TOKEN supplies the bearer token for API requests.
AGENCY_SIGNING_KEY supplies the signing key for offline admin token issuance.
Verification list shows every verification attempt of a ticket: each check's result, command and the tail of the output of failed checks; -o json has the complete output. Ticket show summarizes the last attempt's checks and what leaving the stage verifies.
Ticket trace prints every operation Agency performed for a ticket as a tree with start time, duration, status and key attributes; --errors keeps failed spans and their ancestors, --since limits it to spans running since then, -o json has every span and attribute.
AGENCY_SERVER_TRACE_DB_PATH sets the SQLite file agency serve records ticket traces in (default: the database path with -trace.db).
Review commands run the agent review of a stage: the reviewer adds findings and submits, the stage agent replies, an admin decides escalations.
Pull request commands belong to a pull request stage: the stage agent escalates when it cannot make progress, an admin resumes the PR or starts over after it was closed.
AGENCY_SERVER_GITHUB_TOKEN, AGENCY_SERVER_GITHUB_TOKEN_FILE and AGENCY_SERVER_GITHUB_POLL_INTERVAL configure how agency serve reads GitHub for pull request stages.
AGENCY_SERVER_AGENT_STATE_INTERVAL sets how often agency serve observes ticket agents; AGENCY_SERVER_AGENT_IDLE_GRACE how long an agent stays idle before its ticket awaits input.
AGENCY_SERVER_RETRO_ARCHIVE_TIMEOUT sets how long after a retro request was created archiving its done ticket needs --force (default 15m, at most 24h).
AGENCY_SERVER_RETRO_NOTIFY_DELAY sets how long a project lead's notice of new retros waits so that retros recorded close together share it (default 1m, at most 10m); it applies only to projects with spec.retro.notifyLead: true.
Project retro list shows the retros of every ticket of a project, archived ones included; --since limits it to an RFC 3339 time or a duration such as 36h or 7d. Admins and the project's lead may read it.
The project lead is an optional long-lived agent per project (spec.lead). An admin starts it with project lead start; it runs in the project's main directory, creates and dispatches tickets of its project, answers the workers' questions and steers them with messages. Every message between the lead and a worker goes through Agency. A worker asks with question ask and ends its turn; Agency wakes it with the answer. Without a running lead, questions go to the admin and worker messages stay on the ticket.
Dispatch launches an agent in a new worktree; instructions prints a handoff without launching.
Output defaults to Markdown with YAML frontmatter, stage instructions and next-transition commands.
Use -o json or --output json on any data command for structured output.
Options may appear before or after positional arguments.
`

func Run(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_, err := io.WriteString(out, usage)
		return err
	}
	var err error
	switch args[0] {
	case "version", "--version", "-version":
		err = versionCommand(args[1:], out, stderr)
	case "token":
		err = tokenCommand(args[1:], out, stderr)
	case "serve":
		err = serve(ctx, args[1:], stderr)
	case "apply":
		err = apply(ctx, args[1:], out, stderr)
	case "project":
		err = project(ctx, args[1:], out, stderr)
	case "ticket":
		err = ticket(ctx, args[1:], out, stderr)
	default:
		err = fmt.Errorf("unknown command %q; run agency --help", args[0])
	}
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

func versionCommand(args []string, out, stderr io.Writer) error {
	fs := flags("version", stderr)
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("version takes no arguments")
	}
	_, err := fmt.Fprintln(out, version.Get())
	return err
}

func flags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func serve(ctx context.Context, args []string, stderr io.Writer) error {
	fs := flags("serve", stderr)
	addr := serverEnv("AGENCY_SERVER_ADDR", "127.0.0.1:8080")
	dbPath := serverEnv("AGENCY_SERVER_DB_PATH", "agency.db")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("serve takes no positional arguments")
	}
	signingKey := os.Getenv("AGENCY_SIGNING_KEY")
	if len(signingKey) < 32 {
		return errors.New("AGENCY_SIGNING_KEY must be at least 32 bytes")
	}
	agentServerURL := os.Getenv("AGENCY_SERVER_ADVERTISED_URL")
	if agentServerURL != "" {
		if _, err := newAPI(agentServerURL, time.Second); err != nil {
			return fmt.Errorf("invalid AGENCY_SERVER_ADVERTISED_URL: %w", err)
		}
	}
	tracePath := serverEnv("AGENCY_SERVER_TRACE_DB_PATH", defaultTracePath(dbPath))
	recorder, traceErr := tracing.Open(tracePath)
	if traceErr != nil {
		// Tracing must not take ticket work down.
		slog.Error("ticket trace disabled", "path", tracePath, "error", traceErr)
		recorder = tracing.Disabled(traceErr)
	}
	defer func() {
		closing, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = recorder.Close(closing)
	}()
	store, err := tickets.Open(dbPath)
	if err != nil {
		return err
	}
	defer store.Close()
	store.SetTrace(recorder)
	store.StopOnDone(ctx)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	handoffHost, handoffPort, _ := net.SplitHostPort(listener.Addr().String())
	if handoffHost == "" || handoffHost == "0.0.0.0" || handoffHost == "::" {
		handoffHost = "127.0.0.1"
	}
	serverURL := "http://" + net.JoinHostPort(handoffHost, handoffPort)
	if agentServerURL != "" {
		serverURL = agentServerURL
	}
	pollInterval, err := durationSetting("AGENCY_SERVER_GITHUB_POLL_INTERVAL", time.Minute, maxGitHubPollInterval)
	if err != nil {
		return err
	}
	agentStateInterval, err := durationSetting("AGENCY_SERVER_AGENT_STATE_INTERVAL", defaultAgentStateInterval, maxAgentTiming)
	if err != nil {
		return err
	}
	idleGrace, err := durationSetting("AGENCY_SERVER_AGENT_IDLE_GRACE", tickets.IdleGrace, maxAgentTiming)
	if err != nil {
		return err
	}
	retroDelay, err := durationSetting("AGENCY_SERVER_RETRO_NOTIFY_DELAY", tickets.RetroNoticeDelay, maxRetroNoticeDelay)
	if err != nil {
		return err
	}
	store.SetRetroNoticeDelay(retroDelay)
	retroArchiveTimeout, err := durationSetting("AGENCY_SERVER_RETRO_ARCHIVE_TIMEOUT", tickets.RetroArchiveTimeout, maxRetroArchiveTimeout)
	if err != nil {
		return err
	}
	store.SetRetroArchiveTimeout(retroArchiveTimeout)
	warnPullRequestSetup(ctx, store, stderr)
	notificationsCtx, stopNotifications := context.WithCancel(ctx)
	notificationsDone, handoffsDone, agentsDone, pullRequestsDone, leadsDone, dispatchesDone := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	agents := agentstate.NewMonitor(agentruntime.Paseo{})
	store.SetAgentObserver(agents.Get)
	agents.OnChange(store.RecordAgentStates)
	store.SetIdleGrace(idleGrace)
	go func() { defer close(notificationsDone); store.RunApprovalNotifications(notificationsCtx) }()
	go func() { defer close(handoffsDone); store.RunHandoffs(notificationsCtx, serverURL, nil) }()
	go func() { defer close(leadsDone); store.RunLeadNotifications(notificationsCtx) }()
	go func() { defer close(dispatchesDone); server.RunDispatchReconciler(notificationsCtx, store) }()
	go func() {
		defer close(agentsDone)
		agents.Run(notificationsCtx, agentStateInterval, store.ObservedAgents)
	}()
	go func() { defer close(pullRequestsDone); store.RunPullRequests(notificationsCtx, pollInterval) }()
	defer func() {
		stopNotifications()
		<-agentsDone
		<-handoffsDone
		<-leadsDone
		<-dispatchesDone
		<-notificationsDone
		<-pullRequestsDone
	}()
	apiHandler := server.NewAuthenticated(store, agentServerURL, []byte(signingKey), agents.Get, server.WithIdleGrace(idleGrace), server.WithTrace(recorder))
	srv := &http.Server{
		Handler: apiHandler, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second,
	}
	finished := make(chan struct{})
	shutdown := make(chan error, 1)
	defer close(finished)
	go func() {
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			shutdown <- srv.Shutdown(shutdownCtx)
		case <-finished:
		}
	}()
	fmt.Fprintf(stderr, "agency listening on http://%s (database: %s)\n", listener.Addr(), dbPath)
	err = srv.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		if err := <-shutdown; err != nil {
			_ = srv.Close()
			return err
		}
		return nil
	}
	return err
}

// defaultTracePath puts the trace database next to the ticket database:
// agency.db becomes agency-trace.db.
func defaultTracePath(dbPath string) string {
	if base, ok := strings.CutSuffix(dbPath, ".db"); ok {
		return base + "-trace.db"
	}
	return dbPath + "-trace.db"
}

func serverEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func serverFlag(fs *flag.FlagSet) *string {
	defaultServer := os.Getenv("AGENCY_SERVER")
	if defaultServer == "" {
		defaultServer = "http://127.0.0.1:8080"
	}
	return fs.String("server", defaultServer, "agency server URL")
}

func apply(ctx context.Context, args []string, out, stderr io.Writer) error {
	fs := flags("apply", stderr)
	file := fs.String("f", "", "project workflow YAML file (required)")
	baseURL := serverFlag(fs)
	format := outputFlag(fs)
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *file == "" || fs.NArg() != 0 {
		return errors.New("usage: agency apply -f FILE [--server URL]")
	}
	f, err := os.Open(*file)
	if err != nil {
		return err
	}
	defer f.Close()
	config, err := workflow.Parse(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return err
	}
	var result tickets.ApplyResult
	if err := apiCall(ctx, *baseURL, "apply", "", config, http.StatusOK, &result); err != nil {
		return err
	}
	return printApply(out, *format, result)
}

func project(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "lead" {
		return projectLeadCommand(ctx, args[1:], out, stderr)
	}
	if len(args) > 0 && args[0] == "retro" {
		return projectRetroCommand(ctx, args[1:], out, stderr)
	}
	if len(args) == 0 || args[0] != "show" {
		return errors.New("expected project show, project lead or project retro; run agency --help")
	}
	fs := flags("project show", stderr)
	baseURL := serverFlag(fs)
	format := outputFlag(fs)
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	name := tokenProject()
	if fs.NArg() == 1 {
		name = fs.Arg(0)
	}
	if fs.NArg() > 1 || name == "" {
		return errors.New("usage: agency project show [--server URL] PROJECT")
	}
	var config workflow.Config
	if err := apiCall(ctx, *baseURL, "project", name, nil, http.StatusOK, &config); err != nil {
		return err
	}
	return printProject(out, *format, config)
}

func ticket(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("expected ticket create, list, edit, delete, show, instructions, dispatch, claim, transition, accept, archive, question, message, verification, trace, retro, review, pr or attachment; run agency --help")
	}
	action := args[0]
	switch action {
	case "list":
		return listTickets(ctx, args[1:], out, stderr)
	case "edit":
		return editTicket(ctx, args[1:], out, stderr)
	case "question":
		return questionCommand(ctx, args[1:], out, stderr)
	case "message":
		return messageCommand(ctx, args[1:], out, stderr)
	case "retro":
		return retroCommand(ctx, args[1:], out, stderr)
	case "verification":
		return verificationCommand(ctx, args[1:], out, stderr)
	case "trace":
		return traceCommand(ctx, args[1:], out, stderr)
	}
	if action == "attachment" {
		return attachmentCommand(ctx, args[1:], out, stderr)
	}
	if action == "review" {
		return reviewCommand(ctx, args[1:], out, stderr)
	}
	if action == "pr" {
		return pullRequestCommand(ctx, args[1:], out, stderr)
	}
	if action != "create" && action != "delete" && action != "show" && action != "dispatch" && action != "instructions" && action != "claim" && action != "transition" && action != "accept" && action != "archive" {
		return fmt.Errorf("unknown ticket command %q", action)
	}
	fs := flags("ticket "+action, stderr)
	baseURL := serverFlag(fs)
	format := outputFlag(fs)
	var in tickets.CreateInput
	var approvalID string
	var force bool
	if action == "archive" {
		fs.BoolVar(&force, "force", false, "archive even though retros are still being collected, discarding the outstanding retro requests")
	}
	if action == "accept" {
		fs.StringVar(&approvalID, "approval", "", "exact human approval ID (defaults to the single current gate)")
	}
	var claim tickets.ClaimInput
	var dispatch dispatchOptions
	if action == "dispatch" {
		fs.StringVar(&dispatch.Runtime, "agent-runtime", "", "agent runtime (defaults to project configuration)")
		fs.StringVar(&dispatch.Provider, "paseo-provider", "", "override the Paseo provider")
		fs.StringVar(&dispatch.Model, "paseo-model", "", "override the Paseo model")
		fs.StringVar(&dispatch.Thinking, "paseo-thinking", "", "override Paseo thinking effort")
		fs.StringVar(&dispatch.Mode, "paseo-mode", "", "override the Paseo permission mode")
		fs.StringVar(&dispatch.Base, "base", "main", "Git revision to branch the generated worktree from; a branch that exists on origin is fetched and branched from origin/<base>")
	}
	if action == "claim" {
		claim.DispatchID = os.Getenv("AGENCY_DISPATCH_ID")
		fs.StringVar(&claim.Runtime, "runtime", "paseo", "agent runtime")
		fs.StringVar(&claim.AgentID, "agent-id", os.Getenv("PASEO_AGENT_ID"), "Paseo agent ID (defaults to PASEO_AGENT_ID)")
		fs.StringVar(&claim.HostID, "host-id", os.Getenv("AGENCY_PASEO_HOST_ID"), "Paseo host ID (defaults to AGENCY_PASEO_HOST_ID or daemon discovery)")
		fs.StringVar(&claim.WorkspaceID, "workspace-id", os.Getenv("AGENCY_PASEO_WORKSPACE_ID"), "optional Paseo workspace ID")
		fs.BoolVar(&claim.Handoff, "handoff", false, "explicitly replace the ticket's current agent association")
	}
	if action == "create" {
		fs.StringVar(&in.Title, "title", "", "ticket title (required)")
		fs.StringVar(&in.Description, "description", "", "ticket description")
		fs.StringVar(&in.Project, "project", "", "project name (requires --workflow)")
		fs.StringVar(&in.Workflow, "workflow", "", "workflow name (requires --project)")
	}
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if action == "create" && in.Project == "" && in.Workflow != "" {
		// A project lead's tickets belong to its own project.
		in.Project = tokenProject()
	}
	operation, status := "create", http.StatusCreated
	var input any
	var id int64
	if action == "create" {
		if fs.NArg() != 0 {
			return errors.New("create takes no positional arguments")
		}
		if err := in.Validate(); err != nil {
			return err
		}
		input = in
	} else {
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: agency ticket %s [flags] ID", action)
		}
		var err error
		id, err = strconv.ParseInt(fs.Arg(0), 10, 64)
		if err != nil || id <= 0 {
			return errors.New("ticket ID must be a positive integer")
		}
		ticketID := strconv.FormatInt(id, 10)
		switch action {
		case "archive":
			var result tickets.ArchiveResult
			if err := apiCall(ctx, *baseURL, "archive", ticketID, force, http.StatusOK, &result); err != nil {
				return err
			}
			return printArchive(out, *format, result)
		case "accept":
			return acceptTicket(ctx, id, approvalID, *baseURL, *format, out)
		case "dispatch":
			return dispatchTicket(ctx, id, *baseURL, dispatch, *format, out, stderr)
		case "claim":
			claim, err = resolveClaim(ctx, claim)
			if err != nil {
				return err
			}
			operation = "claim"
			input, status = claim, http.StatusOK
		case "delete":
			operation, status = "delete", http.StatusNoContent
		case "show", "instructions":
			operation, status = "get", http.StatusOK
		case "transition":
			operation = "transition"
			input = map[string]string{"agent_id": os.Getenv("PASEO_AGENT_ID")}
			status = http.StatusOK
		}
	}
	if action == "delete" {
		if err := apiCall(ctx, *baseURL, operation, strconv.FormatInt(id, 10), input, status, nil); err != nil {
			return err
		}
		return printDelete(out, *format, id)
	}
	var result tickets.Ticket
	if err := apiCall(ctx, *baseURL, operation, strconv.FormatInt(id, 10), input, status, &result); err != nil {
		var failure *tickets.VerificationFailure
		if errors.As(err, &failure) {
			if printErr := printVerificationFailure(out, *format, failure.Result); printErr != nil {
				return printErr
			}
		}
		return err
	}
	return printTicket(out, *format, action, *baseURL, result)
}

// maxGitHubPollInterval bounds AGENCY_SERVER_GITHUB_POLL_INTERVAL. There is no
// lower bound: short intervals suit tests against a fake gh, while every poll
// against GitHub spends rate limit.
const maxGitHubPollInterval = 15 * time.Minute

// defaultAgentStateInterval is how often Agency observes the agents of active
// tickets unless AGENCY_SERVER_AGENT_STATE_INTERVAL says otherwise.
const defaultAgentStateInterval = 3 * time.Second

// maxAgentTiming bounds AGENCY_SERVER_AGENT_STATE_INTERVAL and
// AGENCY_SERVER_AGENT_IDLE_GRACE.
const maxAgentTiming = 10 * time.Minute

// maxRetroNoticeDelay bounds AGENCY_SERVER_RETRO_NOTIFY_DELAY.
const maxRetroNoticeDelay = 10 * time.Minute

// maxRetroArchiveTimeout bounds AGENCY_SERVER_RETRO_ARCHIVE_TIMEOUT.
const maxRetroArchiveTimeout = 24 * time.Hour

// durationSetting reads a positive duration of at most max from the
// environment variable name, or returns def when it is unset.
func durationSetting(name string, def, max time.Duration) (time.Duration, error) {
	value := os.Getenv(name)
	if value == "" {
		return def, nil
	}
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 || d > max {
		return 0, fmt.Errorf("%s must be a positive duration of at most %s, for example %s", name, max, def)
	}
	return d, nil
}

// warnPullRequestSetup logs when a project has a pull request stage but the
// server cannot read GitHub.
func warnPullRequestSetup(ctx context.Context, store *tickets.Store, stderr io.Writer) {
	has, err := store.HasPullRequestStages(ctx)
	if err != nil || !has {
		return
	}
	if os.Getenv("AGENCY_SERVER_GITHUB_TOKEN") == "" && os.Getenv("AGENCY_SERVER_GITHUB_TOKEN_FILE") == "" {
		fmt.Fprintln(stderr, "warning: a project has a pull request stage but neither AGENCY_SERVER_GITHUB_TOKEN nor AGENCY_SERVER_GITHUB_TOKEN_FILE is set; Agency cannot watch pull requests")
	}
	if _, err := exec.LookPath("gh"); err != nil {
		fmt.Fprintln(stderr, "warning: a project has a pull request stage but the gh CLI is not installed on the Agency server; Agency cannot watch pull requests")
	}
}
