package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
)

// LeadRequest describes a project lead launch. SessionID is the lead session,
// which is also the credential's session binding.
type LeadRequest struct {
	Project, ProjectKey, AgentName, SessionID, ServerURL, Token, Prompt string
	Provider, Model, Thinking, Mode                                     string
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// PrepareLead resolves the Paseo project of the lead's project and returns a
// workspace on its main directory: the checkout registered in Paseo, with no
// worktree and no new branch. It reuses the project's existing local workspace
// for that directory and creates one without isolation otherwise.
func (Paseo) PrepareLead(ctx context.Context, in LeadRequest) (Workspace, error) {
	var status struct {
		ServerID string `json:"serverId"`
	}
	if err := paseoCommand(ctx, &status, "status", "--json"); err != nil {
		return Workspace{}, err
	}
	if status.ServerID == "" {
		return Workspace{}, errors.New("Paseo did not return a stable host ID")
	}
	projects, err := paseoProjects(ctx, status.ServerID)
	if err != nil {
		return Workspace{}, err
	}
	var source, projectID string
	for _, project := range projects {
		if project.Key != in.ProjectKey {
			continue
		}
		if projectID != "" {
			return Workspace{}, fmt.Errorf("Paseo project key %q matches multiple active projects on this host", in.ProjectKey)
		}
		projectID, source = project.ID, project.Path
	}
	if projectID == "" || source == "" {
		return Workspace{}, fmt.Errorf("Paseo project key %q is not registered on this host", in.ProjectKey)
	}
	if !filepath.IsAbs(source) {
		return Workspace{}, errors.New("Paseo project must identify an absolute local repository path")
	}
	var existing []struct {
		ID         string `json:"workspaceId"`
		Directory  string `json:"cwd"`
		Isolation  string `json:"isolation"`
		Background bool   `json:"background"`
	}
	if err := paseoCommand(ctx, &existing, "workspace", "ls", "--background", "--json"); err != nil {
		return Workspace{}, err
	}
	var found string
	for _, w := range existing {
		if w.Isolation == "local" && samePath(w.Directory, source) && (found == "" || !w.Background) {
			found = w.ID
		}
	}
	if found != "" {
		return Workspace{ID: found, Directory: source, HostID: status.ServerID}, nil
	}
	var created struct {
		ID        string `json:"workspaceId"`
		Directory string `json:"cwd"`
	}
	if err := paseoCommand(ctx, &created, "workspace", "create", "--project", projectID, "--path", source, "--isolation", "local", "--title", "AWF lead: "+in.Project, "--no-background", "--json"); err != nil {
		return Workspace{}, err
	}
	w := Workspace{ID: created.ID, Directory: created.Directory, HostID: status.ServerID}
	if w.ID == "" || !filepath.IsAbs(w.Directory) {
		return w, errors.New("Paseo returned an incomplete workspace; inspect the created workspace before retrying")
	}
	return w, nil
}

// LaunchLead starts the lead in the workspace. The lead gets AWF_SERVER and
// AWF_TOKEN and no Paseo connection settings: it reaches workers through AWF.
func (Paseo) LaunchLead(ctx context.Context, in LeadRequest, w Workspace) (Agent, error) {
	args := []string{"run", "--workspace", w.ID, "--provider", in.Provider, "--title", "AWF lead: " + in.Project,
		"--env", "AWF_SERVER=" + in.ServerURL, "--env", "AWF_TOKEN=" + in.Token,
		"--label", "awf-project=" + in.Project, "--label", "awf-lead=" + in.SessionID, "--label", "awf-server=" + in.ServerURL, "--label", "awf-agent=" + in.AgentName,
		"--no-wait", "--json"}
	for _, option := range [][2]string{{"--model", in.Model}, {"--thinking", in.Thinking}, {"--mode", in.Mode}} {
		if option[1] != "" {
			args = append(args, option[0], option[1])
		}
	}
	args = append(args, "--", in.Prompt)
	var launched struct {
		ID string `json:"agentId"`
	}
	err := paseoCommand(ctx, &launched, args...)
	if err == nil && launched.ID == "" {
		err = errors.New("Paseo did not return an agent ID")
	}
	return Agent{ID: launched.ID}, err
}

// FindLeadAgent reconciles a launch whose outcome is unknown with the session's
// label. It returns an empty ID when no agent carries it.
func (Paseo) FindLeadAgent(ctx context.Context, hostID, sessionID string) (string, error) {
	var status struct {
		ID string `json:"serverId"`
	}
	if err := paseoCommand(ctx, &status, "status", "--json"); err != nil {
		return "", err
	}
	if status.ID != hostID {
		return "", errors.New("the lead workspace is on another Paseo host")
	}
	var agents []struct {
		ID string `json:"id"`
	}
	if err := paseoCommand(ctx, &agents, "ls", "--global", "--label", "awf-lead="+sessionID, "--json"); err != nil {
		return "", err
	}
	if len(agents) > 1 {
		return "", errors.New("multiple Paseo sessions match the lead session; resolve the duplicate before retrying")
	}
	if len(agents) == 1 {
		return agents[0].ID, nil
	}
	return "", nil
}
