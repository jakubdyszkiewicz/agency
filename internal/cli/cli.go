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
)

const usage = `Usage:
  awf serve [--addr 127.0.0.1:8080] [--db awf.db]
  awf ticket create --title TITLE [--description TEXT] [--server URL]
  awf ticket delete [--server URL] ID

AWF_SERVER sets the default server URL (http://127.0.0.1:8080).
Create prints the ticket as JSON. Delete prints the deleted ID.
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
	if err := fs.Parse(args); err != nil {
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

func ticket(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("expected ticket create or ticket delete; run awf --help")
	}
	action := args[0]
	if action != "create" && action != "delete" {
		return fmt.Errorf("unknown ticket command %q", action)
	}
	fs := flags("ticket "+action, stderr)
	defaultServer := os.Getenv("AWF_SERVER")
	if defaultServer == "" {
		defaultServer = "http://127.0.0.1:8080"
	}
	baseURL := fs.String("server", defaultServer, "awf server URL")
	var in tickets.CreateInput
	if action == "create" {
		fs.StringVar(&in.Title, "title", "", "ticket title (required)")
		fs.StringVar(&in.Description, "description", "", "ticket description")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	u, err := url.Parse(*baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("server must be an http or https URL without a query or fragment")
	}
	endpoint := strings.TrimRight(*baseURL, "/") + "/api/tickets"
	method := http.MethodPost
	var body io.Reader
	var id int64
	if action == "create" {
		if fs.NArg() != 0 {
			return errors.New("create takes no positional arguments")
		}
		if err := in.Validate(); err != nil {
			return err
		}
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	} else {
		if fs.NArg() != 1 {
			return errors.New("usage: awf ticket delete [--server URL] ID")
		}
		id, err = strconv.ParseInt(fs.Arg(0), 10, 64)
		if err != nil || id <= 0 {
			return errors.New("ticket ID must be a positive integer")
		}
		endpoint += "/" + strconv.FormatInt(id, 10)
		method = http.MethodDelete
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("contact awf server: %w", err)
	}
	defer resp.Body.Close()
	expectedStatus := http.StatusCreated
	if action == "delete" {
		expectedStatus = http.StatusNoContent
	}
	if resp.StatusCode != expectedStatus {
		var failure struct {
			Error string `json:"error"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&failure); err == nil && failure.Error != "" {
			return fmt.Errorf("server returned %s: %s", resp.Status, failure.Error)
		}
		return fmt.Errorf("server returned %s", resp.Status)
	}
	if action == "delete" {
		_, err = fmt.Fprintf(out, "Deleted ticket %d\n", id)
		return err
	}
	var created tickets.Ticket
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&created); err != nil {
		return fmt.Errorf("decode server response: %w", err)
	}
	return json.NewEncoder(out).Encode(created)
}
