package workflow_test

import (
	"os"
	"strings"
	"testing"

	"awf/internal/workflow"
)

func TestParse(t *testing.T) {
	data, err := os.ReadFile("../../examples/awf-workflow.yaml")
	if err != nil {
		t.Fatal(err)
	}
	valid := string(data)
	config, err := workflow.Parse(strings.NewReader(valid))
	if err != nil {
		t.Fatal(err)
	}
	if config.Metadata.Project != "example-project" || len(config.Spec.Workflows) != 2 || config.Spec.Workflows["feature"].InitialStage != "backlog" {
		t.Fatalf("unexpected config: %+v", config)
	}
	for name, input := range map[string]string{
		"wrong version":         strings.Replace(valid, "awf/v1alpha1", "awf/v99", 1),
		"wrong kind":            strings.Replace(valid, "ProjectWorkflows", "Other", 1),
		"missing project":       strings.Replace(valid, "project: example-project", "project: ''", 1),
		"invalid name":          strings.Replace(valid, "project: example-project", "project: a/b", 1),
		"invalid workflow name": strings.Replace(valid, "feature:", "bad/name:", 1),
		"invalid stage name":    strings.Replace(valid, "        design:", "        bad/name:", 1),
		"missing initial":       strings.Replace(valid, "startStage: design", "startStage: missing", 1),
		"bad edge":              strings.Replace(valid, "to: implement", "to: missing", 1),
		"unknown field":         strings.Replace(valid, "terminal: true", "termnal: true", 1),
		"unsupported checks":    strings.Replace(valid, "to: implement", "to: implement\n          verification: {}", 1),
		"duplicate key":         strings.Replace(valid, "project: example-project", "project: example-project\n  project: other", 1),
		"multiple documents":    valid + "\n---\n" + valid,
		"no workflows":          "apiVersion: awf/v1alpha1\nkind: ProjectWorkflows\nmetadata: {project: test}\nspec: {workflows: {}}",
		"empty":                 "",
		"null":                  "null",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := workflow.Parse(strings.NewReader(input)); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestLegacyWorkflowGainsBacklog(t *testing.T) {
	legacy := "apiVersion: awf/v1alpha1\nkind: ProjectWorkflows\nmetadata: {project: old}\nspec:\n  workflows:\n    feature:\n      initialStage: design\n      stages:\n        design: {prompt: Write a design}\n        done: {terminal: true}\n"
	c, err := workflow.Parse(strings.NewReader(legacy))
	if err != nil {
		t.Fatal(err)
	}
	w := c.Spec.Workflows["feature"]
	if w.InitialStage != "backlog" || w.StartStage != "design" || w.Transitions[0].From != "backlog" || w.Transitions[0].To != "design" {
		t.Fatalf("legacy normalization: %+v", w)
	}
	if _, ok := w.Stages["backlog"]; !ok {
		t.Fatal("backlog missing")
	}
}
