package agentruntime

import (
	"context"
	"errors"
	"path/filepath"

	paseo "github.com/jakubdyszkiewicz/paseo-go-sdk"
	"github.com/jakubdyszkiewicz/paseo-go-sdk/protocol"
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
	var w Workspace
	err := withPaseo(ctx, func(ctx context.Context, c *paseo.Client) error {
		project, err := findProject(ctx, c, in.ProjectKey)
		if err != nil {
			return err
		}
		id, directory, err := projectWorkspace(ctx, c, project, "Agency lead: "+in.Project)
		if err != nil {
			return err
		}
		w = Workspace{ID: id, Directory: directory, HostID: c.ServerID()}
		return nil
	})
	return w, err
}

// projectWorkspace returns the project's workspace on its main directory,
// creating one without isolation when Paseo has none. A terminal opened in it
// runs in the project's checkout.
func projectWorkspace(ctx context.Context, c *paseo.Client, project paseoProject, title string) (string, string, error) {
	var id string
	var directory string
	var err error
	existing, err := listWorkspaces(ctx, c, paseo.WorkspaceFilter{IncludeBackground: true})
	if err != nil {
		return "", "", err
	}
	var found string
	for _, e := range existing {
		if e.Local && samePath(e.Directory, project.Path) && (found == "" || !e.Background) {
			found = e.ID
		}
	}
	if found != "" {
		return found, project.Path, nil
	}
	created, err := c.CreateWorkspace(ctx, protocol.WorkspaceCreateRequest{
		Title:      paseo.Ptr(title),
		Background: paseo.Ptr(false),
		Source:     paseo.DirectorySource(project.Path, project.ID),
	})
	if err != nil {
		return "", "", err
	}
	id, directory = created.Id, paseo.Value(created.WorkspaceDirectory)
	if id == "" || !filepath.IsAbs(directory) {
		return "", "", errors.New("Paseo returned an incomplete workspace; inspect the created workspace before retrying")
	}
	return id, directory, nil
}

// LaunchLead starts the lead in the workspace. The lead gets AGENCY_SERVER and
// AGENCY_TOKEN and no Paseo connection settings: it reaches workers through Agency.
func (Paseo) LaunchLead(ctx context.Context, in LeadRequest, w Workspace) (Agent, error) {
	return launch(ctx, launchSpec{
		workspace: w, title: "Agency lead: " + in.Project, prompt: in.Prompt,
		env: map[string]string{"AGENCY_SERVER": in.ServerURL, "AGENCY_TOKEN": in.Token},
		labels: map[string]string{
			"agency-project": in.Project, "agency-lead": in.SessionID, "agency-server": in.ServerURL, "agency-agent": in.AgentName,
		},
		provider: in.Provider, model: in.Model, thinking: in.Thinking, mode: in.Mode,
	})
}

// FindLeadAgent reconciles a launch whose outcome is unknown with the session's
// label. It returns an empty ID when no agent carries it.
func (Paseo) FindLeadAgent(ctx context.Context, hostID, sessionID string) (string, error) {
	return findLabeled(ctx, hostID, "agency-lead", sessionID, "the lead workspace is on another Paseo host",
		"multiple Paseo sessions match the lead session; resolve the duplicate before retrying")
}
