package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	paseo "github.com/jakubdyszkiewicz/paseo-go-sdk"
)

type paseoProject struct {
	ID, Key, Path string
}

// findProject resolves a project key to the one project registered with it on
// the daemon. Paths in the response belong to the daemon's host.
func findProject(ctx context.Context, c *paseo.Client, key string) (paseoProject, error) {
	projects, err := c.ListProjects(ctx)
	if err != nil {
		return paseoProject{}, err
	}
	var found paseoProject
	for _, p := range projects {
		if paseo.Value(p.ProjectKey) != key {
			continue
		}
		if found.ID != "" {
			return paseoProject{}, fmt.Errorf("Paseo project key %q matches multiple active projects on this host", key)
		}
		found = paseoProject{ID: p.ProjectId, Key: key, Path: p.ProjectRootPath}
	}
	if found.ID == "" || found.Path == "" {
		return paseoProject{}, fmt.Errorf("Paseo project key %q is not registered on this host", key)
	}
	if !filepath.IsAbs(found.Path) {
		return paseoProject{}, errors.New("Paseo project must identify an absolute local repository path")
	}
	return found, nil
}
