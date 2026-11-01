package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"awf/internal/server"
	"awf/internal/tickets"
	"awf/internal/workflow"
)

const usage = `Usage:
  awf serve [--addr 127.0.0.1:8080] [--db awf.db]
  awf apply -f FILE [--server URL]
  awf project show [--server URL] PROJECT
  awf ticket create --title TITLE [--description TEXT] [--project PROJECT --workflow WORKFLOW] [--server URL]
  awf ticket show [--server URL] ID
  awf ticket dispatch [--agent-runtime=paseo] [--paseo-provider=PROVIDER] [--paseo-thinking=LEVEL] [--base=main] [--server URL] ID
  awf ticket instructions [--server URL] ID
  awf ticket claim [--agent-id ID] [--host-id ID] [--workspace-id ID] [--handoff] [--server URL] ID
  awf ticket transition --to STAGE [--server URL] ID
  awf ticket accept [--approval APPROVAL_ID] [--server URL] ID
  awf ticket delete [--server URL] ID
  awf ticket archive [--server URL] ID
  awf ticket attachment upload ID FILE [--stage STAGE] [--commit COMMIT] [--server URL]
  awf ticket attachment list ID [--server URL]
  awf ticket attachment download ID ATTACHMENT_ID --file FILE [--server URL]
  awf ticket attachment delete ID ATTACHMENT_ID [--server URL]

AWF_SERVER sets the default server URL (http://127.0.0.1:8080).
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
	case "serve":
		err = serve(ctx, args[1:], stderr)
	case "apply":
		err = apply(ctx, args[1:], out, stderr)
	case "project":
		err = project(ctx, args[1:], out, stderr)
	case "ticket":
		err = ticket(ctx, args[1:], out, stderr)
	default:
		err = fmt.Errorf("unknown command %q; run awf --help", args[0])
	}
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

func flags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func serve(ctx context.Context, args []string, stderr io.Writer) error {
	fs := flags("serve", stderr)
	addr := fs.String("addr", "127.0.0.1:8080", "HTTP listen address")
	dbPath := fs.String("db", "awf.db", "SQLite database file")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("serve takes no positional arguments")
	}
	store, err := tickets.Open(*dbPath)
	if err != nil {
		return err
	}
	defer store.Close()
	notificationsCtx, stopNotifications := context.WithCancel(ctx)
	notificationsDone := make(chan struct{})
	go func() { defer close(notificationsDone); store.RunApprovalNotifications(notificationsCtx) }()
	defer func() { stopNotifications(); <-notificationsDone }()
	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler: server.New(store), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second,
	}
	finished := make(chan struct{})
	shutdown := make(chan error, 1)
	defer close(finished)
	go func() {
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			shutdown <- srv.Shutdown(shutdownCtx)
		case <-finished:
		}
	}()
	fmt.Fprintf(stderr, "awf listening on http://%s (database: %s)\n", listener.Addr(), *dbPath)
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

func serverFlag(fs *flag.FlagSet) *string {
	defaultServer := os.Getenv("AWF_SERVER")
	if defaultServer == "" {
		defaultServer = "http://127.0.0.1:8080"
	}
	return fs.String("server", defaultServer, "awf server URL")
}

func request(ctx context.Context, baseURL, method, path string, input any, expectedStatus int, output any) error {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("server must be an http or https URL without a query or fragment")
	}
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(baseURL, "/")+path, body)
	if err != nil {
		return err
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	if method == http.MethodPost && strings.HasSuffix(path, "/transitions") {
		client.Timeout = workflow.MaxVerificationDuration + 30*time.Second
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("contact awf server: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != expectedStatus {
		var failure struct {
			Error        string                      `json:"error"`
			Verification *tickets.VerificationResult `json:"verification"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&failure); err == nil && failure.Error != "" {
			if failure.Verification != nil {
				return &tickets.VerificationFailure{Result: *failure.Verification}
			}
			return fmt.Errorf("server returned %s: %s", resp.Status, failure.Error)
		}
		return fmt.Errorf("server returned %s", resp.Status)
	}
	if output == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(output); err != nil {
		return fmt.Errorf("decode server response: %w", err)
	}
	return nil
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
		return errors.New("usage: awf apply -f FILE [--server URL]")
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
	if err := request(ctx, *baseURL, http.MethodPost, "/api/projects/apply", config, http.StatusOK, &result); err != nil {
		return err
	}
	return printApply(out, *format, result)
}

func project(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "show" {
		return errors.New("expected project show; run awf --help")
	}
	fs := flags("project show", stderr)
	baseURL := serverFlag(fs)
	format := outputFlag(fs)
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: awf project show [--server URL] PROJECT")
	}
	var config workflow.Config
	if err := request(ctx, *baseURL, http.MethodGet, "/api/projects/"+url.PathEscape(fs.Arg(0)), nil, http.StatusOK, &config); err != nil {
		return err
	}
	return printProject(out, *format, config)
}

func ticket(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("expected ticket create, delete, show, instructions, dispatch, claim or transition; run awf --help")
	}
	action := args[0]
	if action == "attachment" {
		return attachmentCommand(ctx, args[1:], out, stderr)
	}
	if action != "create" && action != "delete" && action != "show" && action != "dispatch" && action != "instructions" && action != "claim" && action != "transition" && action != "accept" && action != "archive" {
		return fmt.Errorf("unknown ticket command %q", action)
	}
	fs := flags("ticket "+action, stderr)
	baseURL := serverFlag(fs)
	format := outputFlag(fs)
	var in tickets.CreateInput
	var target string
	var approvalID string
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
		fs.StringVar(&dispatch.Base, "base", "main", "Git revision to branch the generated worktree from")
	}
	if action == "claim" {
		claim.DispatchID = os.Getenv("AWF_DISPATCH_ID")
		fs.StringVar(&claim.Runtime, "runtime", "paseo", "agent runtime")
		fs.StringVar(&claim.AgentID, "agent-id", os.Getenv("PASEO_AGENT_ID"), "Paseo agent ID (defaults to PASEO_AGENT_ID)")
		fs.StringVar(&claim.HostID, "host-id", os.Getenv("AWF_PASEO_HOST_ID"), "Paseo host ID (defaults to AWF_PASEO_HOST_ID or daemon discovery)")
		fs.StringVar(&claim.WorkspaceID, "workspace-id", os.Getenv("AWF_PASEO_WORKSPACE_ID"), "optional Paseo workspace ID")
		fs.BoolVar(&claim.Handoff, "handoff", false, "explicitly replace the ticket's current agent association")
	}
	if action == "create" {
		fs.StringVar(&in.Title, "title", "", "ticket title (required)")
		fs.StringVar(&in.Description, "description", "", "ticket description")
		fs.StringVar(&in.Project, "project", "", "project name (requires --workflow)")
		fs.StringVar(&in.Workflow, "workflow", "", "workflow name (requires --project)")
	}
	if action == "transition" {
		fs.StringVar(&target, "to", "", "target stage (required)")
	}
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	path := "/api/tickets"
	method, status := http.MethodPost, http.StatusCreated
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
			return fmt.Errorf("usage: awf ticket %s [flags] ID", action)
		}
		var err error
		id, err = strconv.ParseInt(fs.Arg(0), 10, 64)
		if err != nil || id <= 0 {
			return errors.New("ticket ID must be a positive integer")
		}
		path += "/" + strconv.FormatInt(id, 10)
		switch action {
		case "archive":
			var result tickets.ArchiveResult
			if err := request(ctx, *baseURL, http.MethodPost, path+"/archive", nil, http.StatusOK, &result); err != nil {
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
			path += "/claim"
			input, status = claim, http.StatusOK
		case "delete":
			method, status = http.MethodDelete, http.StatusNoContent
		case "show", "instructions":
			method, status = http.MethodGet, http.StatusOK
		case "transition":
			if strings.TrimSpace(target) == "" {
				return errors.New("--to stage is required")
			}
			path += "/transitions"
			input = struct {
				To string `json:"to"`
			}{To: target}
			status = http.StatusOK
		}
	}
	if action == "delete" {
		if err := request(ctx, *baseURL, method, path, input, status, nil); err != nil {
			return err
		}
		return printDelete(out, *format, id)
	}
	var result tickets.Ticket
	if err := request(ctx, *baseURL, method, path, input, status, &result); err != nil {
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
