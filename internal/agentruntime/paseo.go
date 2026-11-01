package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Paseo struct{}

type PaseoError struct{ Code, Message string }

func (e *PaseoError) Error() string { return e.Code + ": " + e.Message }

// ArchiveWorkspace targets the saved workspace ID even when its agent is already
// archived or missing. The active list includes background workspaces.
func (Paseo) ArchiveWorkspace(ctx context.Context, hostID, workspaceID string) (string, error) {
	if workspaceID == "" {
		return "not_linked", nil
	}
	var status struct {
		ID string `json:"serverId"`
	}
	if err := paseoCommand(ctx, &status, "status", "--json"); err != nil {
		return "", err
	}
	if status.ID == "" || status.ID != hostID {
		return "", errors.New("the linked workspace is not on the local Paseo host")
	}
	var workspaces []struct {
		ID string `json:"workspaceId"`
	}
	if err := paseoCommand(ctx, &workspaces, "workspace", "ls", "--background", "--json"); err != nil {
		return "", err
	}
	found := false
	for _, workspace := range workspaces {
		if workspace.ID == workspaceID {
			found = true
			break
		}
	}
	if !found {
		return "not_active", nil
	}
	if err := paseoCommand(ctx, nil, "workspace", "archive", workspaceID, "--json"); err != nil {
		var failure *PaseoError
		if errors.As(err, &failure) && failure.Code == "WORKSPACE_ARCHIVE_FAILED" && strings.HasPrefix(failure.Message, "Workspace not found:") {
			return "not_active", nil
		}
		return "", err
	}
	return "archived", nil
}

func (Paseo) Notify(ctx context.Context, hostID, agentID, message string) error {
	var status struct {
		ID string `json:"serverId"`
	}
	if err := paseoCommand(ctx, &status, "status", "--json"); err != nil {
		return err
	}
	if status.ID == "" || status.ID != hostID {
		return errors.New("the assigned agent is not on the local Paseo host")
	}
	var agent struct {
		ID       string `json:"Id"`
		Archived bool   `json:"Archived"`
	}
	if err := paseoCommand(ctx, &agent, "inspect", agentID, "--json"); err != nil {
		return err
	}
	if agent.ID != agentID || agent.Archived {
		return errors.New("the assigned Paseo agent is unavailable or archived")
	}
	return paseoCommand(ctx, nil, "send", agentID, "--behavior", "steer", "--no-wait", "--json", "--", message)
}

// Resolve checks against the recorded runtime identity, never a client-supplied cwd.
func (Paseo) ResolveWorkspace(ctx context.Context, hostID, workspaceID, agentID string) (string, error) {
	if hostID == "" || workspaceID == "" || agentID == "" {
		return "", errors.New("verification requires a claimed ticket with a registered worker workspace")
	}
	var status struct {
		ID string `json:"serverId"`
	}
	if err := paseoCommand(ctx, &status, "status", "--json"); err != nil {
		return "", err
	}
	if status.ID != hostID {
		return "", errors.New("worker workspace is on another Paseo host; local verification cannot run it")
	}
	var workspaces []struct {
		ID        string `json:"workspaceId"`
		Directory string `json:"cwd"`
	}
	if err := paseoCommand(ctx, &workspaces, "workspace", "ls", "--json"); err != nil {
		return "", err
	}
	var directory string
	for _, w := range workspaces {
		if w.ID == workspaceID {
			directory = w.Directory
			break
		}
	}
	if !filepath.IsAbs(directory) {
		return "", errors.New("the registered worker workspace is unavailable on the AWF server")
	}
	root, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return "", fmt.Errorf("resolve worker workspace: %w", err)
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return "", errors.New("worker workspace is not a local directory")
	}
	var agent struct {
		ID        string `json:"Id"`
		Directory string `json:"Cwd"`
	}
	if err := paseoCommand(ctx, &agent, "inspect", agentID, "--json"); err != nil {
		return "", err
	}
	agentRoot, err := filepath.EvalSymlinks(agent.Directory)
	if err != nil || agent.ID != agentID || agentRoot != root {
		return "", errors.New("the saved agent no longer matches its registered workspace")
	}
	return root, nil
}

func independentEnvironment() []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if key != "PASEO_AGENT_ID" && key != "PASEO_AGENT_CWD" {
			env = append(env, entry)
		}
	}
	return env
}

func paseoCommand(ctx context.Context, output any, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "paseo", args...)
	command.Env = independentEnvironment()
	data, err := command.Output()
	var response struct {
		Error *PaseoError `json:"error"`
	}
	if json.Unmarshal(data, &response) == nil && response.Error != nil {
		return response.Error
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return fmt.Errorf("paseo %s: %s", args[0], strings.TrimSpace(string(exit.Stderr)))
		}
		return fmt.Errorf("paseo %s: %w", args[0], err)
	}
	if output != nil {
		if err := json.Unmarshal(data, output); err != nil {
			return fmt.Errorf("decode paseo %s response: %w", args[0], err)
		}
	}
	return nil
}

func (Paseo) Prepare(ctx context.Context, in Request) (Workspace, error) {
	if len(in.DispatchID) < 8 {
		return Workspace{}, errors.New("dispatch ID is missing or invalid")
	}
	var status struct {
		ServerID string `json:"serverId"`
		Home     string `json:"home"`
	}
	if err := paseoCommand(ctx, &status, "status", "--json"); err != nil {
		return Workspace{}, err
	}
	if status.ServerID == "" {
		return Workspace{}, errors.New("Paseo did not return a stable host ID")
	}
	var projects []struct {
		ID   string `json:"projectId"`
		Path string `json:"path"`
	}
	if err := paseoCommand(ctx, &projects, "project", "ls", "--json"); err != nil {
		return Workspace{}, err
	}
	if !filepath.IsAbs(status.Home) {
		return Workspace{}, errors.New("Paseo status did not return an absolute local home directory")
	}
	data, err := os.ReadFile(filepath.Join(status.Home, "projects", "projects.json"))
	if err != nil {
		return Workspace{}, fmt.Errorf("read Paseo project registry: %w", err)
	}
	var registry []struct {
		ID         string  `json:"projectId"`
		Key        string  `json:"projectKey"`
		ArchivedAt *string `json:"archivedAt"`
	}
	if err := json.Unmarshal(data, &registry); err != nil {
		return Workspace{}, fmt.Errorf("decode Paseo project registry: %w", err)
	}
	var source, projectID string
	for _, record := range registry {
		if record.Key != in.ProjectKey || record.ArchivedAt != nil {
			continue
		}
		for _, project := range projects {
			if project.ID != record.ID {
				continue
			}
			if projectID != "" {
				return Workspace{}, fmt.Errorf("Paseo project key %q matches multiple active projects on this host", in.ProjectKey)
			}
			projectID, source = project.ID, project.Path
		}
	}
	if projectID == "" || source == "" {
		return Workspace{}, fmt.Errorf("Paseo project key %q is not registered on this host", in.ProjectKey)
	}
	if !filepath.IsAbs(source) {
		return Workspace{}, errors.New("Paseo project must identify an absolute local repository path")
	}
	if info, err := os.Stat(source); err != nil || !info.IsDir() {
		return Workspace{}, errors.New("Paseo project repository is not available locally")
	}
	branch := fmt.Sprintf("awf/%s-%d-%s", in.Project, in.TicketID, strings.ToLower(in.DispatchID[:8]))
	title := fmt.Sprintf("AWF #%d: %s", in.TicketID, in.Title)
	var created struct {
		ID        string `json:"workspaceId"`
		Directory string `json:"cwd"`
	}
	if err := paseoCommand(ctx, &created, "workspace", "create", "--project", projectID, "--path", source, "--isolation", "worktree", "--mode", "branch-off", "--new-branch", branch, "--base", in.Base, "--title", title, "--no-background", "--json"); err != nil {
		return Workspace{}, err
	}
	w := Workspace{ID: created.ID, Directory: created.Directory, Branch: branch, HostID: status.ServerID}
	if w.ID == "" || !filepath.IsAbs(w.Directory) {
		return w, errors.New("Paseo returned an incomplete workspace; inspect the created workspace before retrying")
	}
	// Copy the current CLI outside the checkout. Target projects need not contain AWF source.
	cache, err := os.UserCacheDir()
	if err != nil {
		return w, err
	}
	w.BinDirectory = filepath.Join(cache, "awf", "dispatch", in.DispatchID, "bin")
	if err := os.MkdirAll(w.BinDirectory, 0700); err != nil {
		return w, err
	}
	executable, err := os.Executable()
	if err != nil {
		return w, err
	}
	src, err := os.Open(executable)
	if err != nil {
		return w, err
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join(w.BinDirectory, "awf"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return w, err
	}
	_, copyErr := io.Copy(dst, src)
	closeErr := dst.Close()
	if copyErr != nil {
		return w, copyErr
	}
	return w, closeErr
}

func (Paseo) Launch(ctx context.Context, in Request, w Workspace) (Agent, error) {
	args := []string{"run", "--workspace", w.ID, "--cwd", w.Directory, "--provider", in.Provider, "--title", fmt.Sprintf("AWF #%d: %s", in.TicketID, in.Title),
		"--env", "PATH=" + w.BinDirectory + string(os.PathListSeparator) + os.Getenv("PATH"),
		"--env", "AWF_SERVER=" + in.ServerURL, "--env", "AWF_PASEO_HOST_ID=" + w.HostID, "--env", "AWF_PASEO_WORKSPACE_ID=" + w.ID, "--env", "AWF_DISPATCH_ID=" + in.DispatchID,
		"--label", "awf-ticket=" + strconv.FormatInt(in.TicketID, 10), "--label", "awf-project=" + in.Project, "--label", "awf-dispatch=" + in.DispatchID, "--label", "awf-server=" + in.ServerURL,
		"--no-wait", "--json"}
	if in.AgentName != "" {
		args = append(args, "--label", "awf-agent="+in.AgentName)
	}
	if in.HandoffID != "" {
		args = append(args, "--label", "awf-handoff="+in.HandoffID)
	}
	for _, option := range [][2]string{{"--model", in.Model}, {"--thinking", in.Thinking}, {"--mode", in.Mode}} {
		if option[1] != "" {
			args = append(args, option[0], option[1])
		}
	}
	args = append(args, "--", in.Prompt)
	var result Agent
	var launched struct {
		ID string `json:"agentId"`
	}
	err := paseoCommand(ctx, &launched, args...)
	result.ID = launched.ID
	if err == nil && result.ID == "" {
		err = errors.New("Paseo did not return an agent ID")
	}
	return result, err
}

func (Paseo) Stop(ctx context.Context, id string) error {
	return paseoCommand(ctx, nil, "stop", id, "--json")
}

// FindHandoffAgent reconciles a create whose response was lost. Labels are scoped
// to the durable handoff ID; no session-status/idle check is involved.
func (Paseo) FindHandoffAgent(ctx context.Context, hostID, handoffID string) (string, error) {
	var status struct {
		ID string `json:"serverId"`
	}
	if err := paseoCommand(ctx, &status, "status", "--json"); err != nil {
		return "", err
	}
	if status.ID != hostID {
		return "", errors.New("handoff workspace is on another Paseo host")
	}
	var agents []struct {
		ID string `json:"id"`
	}
	if err := paseoCommand(ctx, &agents, "ls", "--global", "--label", "awf-handoff="+handoffID, "--json"); err != nil {
		return "", err
	}
	if len(agents) > 1 {
		return "", errors.New("multiple Paseo sessions match the handoff; resolve the duplicate before retrying")
	}
	if len(agents) == 1 {
		return agents[0].ID, nil
	}
	return "", nil
}

func (p Paseo) CreateHandoffAgent(ctx context.Context, in Request, hostID, workspaceID, sourceID string) (string, error) {
	directory, err := p.ResolveWorkspace(ctx, hostID, workspaceID, sourceID)
	if err != nil {
		return "", err
	}
	executable, err := prepareHandoffCLI(in.HandoffID)
	if err != nil {
		return "", err
	}
	bin := filepath.Dir(executable)
	in.Prompt = "AWF is preparing a ticket handoff for you. Do not claim a ticket, run commands, or change files yet. End this turn. AWF will send your assignment after recording ownership."
	if in.Mode == "" && in.Provider == "codex" {
		in.Mode = "auto-review"
	}
	in.Title = in.AgentName + ": " + in.Title
	a, err := p.Launch(ctx, in, Workspace{ID: workspaceID, HostID: hostID, Directory: directory, BinDirectory: bin})
	return a.ID, err
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

// prepareHandoffCLI refreshes atomically, including when resuming an old session
// whose original PATH/environment was not retained by its provider.
func prepareHandoffCLI(id string) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	bin := filepath.Join(cache, "awf", "handoffs", id, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		return "", err
	}
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	src, err := os.Open(executable)
	if err != nil {
		return "", err
	}
	defer src.Close()
	dst, err := os.CreateTemp(bin, "awf-next-")
	if err != nil {
		return "", err
	}
	defer os.Remove(dst.Name())
	if err := dst.Chmod(0700); err != nil {
		dst.Close()
		return "", err
	}
	_, copyErr := io.Copy(dst, src)
	closeErr := dst.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	path := filepath.Join(bin, "awf")
	if err := os.Rename(dst.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}

// NotifyWithCLI supplies executable, endpoint, and caller identity explicitly;
// resumed providers need not preserve the environment from their initial run.
func (p Paseo) NotifyWithCLI(ctx context.Context, hostID, agentID, id, serverURL, message string) error {
	path, err := prepareHandoffCLI(id)
	if err != nil {
		return err
	}
	command := "AWF_SERVER=" + shellQuote(serverURL) + " PASEO_AGENT_ID=" + shellQuote(agentID) + " " + shellQuote(path)
	message = "Your AWF session ID is " + agentID + ". Use the exact AWF commands below; the executable is provided for this assignment. Do not search for or copy an AWF executable from Docker or another checkout. This remains valid even if awf is not on PATH.\n\n" + strings.ReplaceAll(message, "awf ticket", command+" ticket")
	return p.Notify(ctx, hostID, agentID, message)
}
