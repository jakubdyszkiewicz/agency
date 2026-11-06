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
		"wrong version":         strings.Replace(valid, "awf/v1", "awf/v99", 1),
		"wrong kind":            strings.Replace(valid, "Project", "Other", 1),
		"missing project":       strings.Replace(valid, "project: example-project", "project: ''", 1),
		"invalid name":          strings.Replace(valid, "project: example-project", "project: a/b", 1),
		"invalid workflow name": strings.Replace(valid, "feature:", "bad/name:", 1),
		"invalid stage name":    strings.Replace(valid, "name: design", "name: bad/name", 1),
		"missing initial":       strings.Replace(valid, "startStage: design", "startStage: missing", 1),
		"bad edge":              strings.Replace(valid, "to: implement", "to: missing", 1),
		"unknown field":         strings.Replace(valid, "terminal: true", "termnal: true", 1),
		"unsupported checks":    strings.Replace(valid, "to: implement", "to: implement\n          verification: {}", 1),
		"duplicate key":         strings.Replace(valid, "project: example-project", "project: example-project\n  project: other", 1),
		"multiple documents":    valid + "\n---\n" + valid,
		"no workflows":          "apiVersion: awf/v1\nkind: Project\nmetadata: {project: test}\nspec: {workflows: {}}",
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
	legacy := "apiVersion: awf/v1\nkind: Project\nmetadata: {project: old}\nspec:\n  workflows:\n    feature:\n      initialStage: design\n      stages:\n        - {name: design, prompt: Write a design}\n        - {name: done, terminal: true}\n"
	c, err := workflow.Parse(strings.NewReader(legacy))
	if err != nil {
		t.Fatal(err)
	}
	w := c.Spec.Workflows["feature"]
	if w.InitialStage != "backlog" || w.StartStage != "design" || w.Transitions[0].From != "backlog" || w.Transitions[0].To != "design" {
		t.Fatalf("legacy normalization: %+v", w)
	}
	if _, ok := w.Stage("backlog"); !ok {
		t.Fatal("backlog missing")
	}
}

func TestCommandVerificationSchema(t *testing.T) {
	valid := `apiVersion: awf/v1
kind: Project
metadata: {project: checks}
spec:
  workflows:
    feature:
      initialStage: backlog
      startStage: implement
      stages: [{name: implement}, {name: done, terminal: true}]
      transitions:
        - from: implement
          to: done
          execution: worker-workspace
          checks:
            - name: unit-tests
              kind: command
              command:
                run: mise run test:unit
                workingDirectory: .
                timeout: 10m
`
	c, err := workflow.Parse(strings.NewReader(valid))
	if err != nil {
		t.Fatal(err)
	}
	check := c.Spec.Workflows["feature"].Transitions[1].Verification.Checks[0]
	if check.Command.Run != "mise run test:unit" || check.Name != "unit-tests" {
		t.Fatalf("wrong check: %+v", check)
	}
	for name, input := range map[string]string{
		"unsupported execution":  strings.Replace(valid, "execution: worker-workspace", "execution: git-checkout", 1),
		"unsupported kind":       strings.Replace(valid, "kind: command", "kind: agent-review", 1),
		"empty run":              strings.Replace(valid, "run: mise run test:unit", "run: ''", 1),
		"absolute directory":     strings.Replace(valid, "workingDirectory: .", "workingDirectory: /tmp", 1),
		"parent directory":       strings.Replace(valid, "workingDirectory: .", "workingDirectory: ../other", 1),
		"invalid timeout":        strings.Replace(valid, "timeout: 10m", "timeout: tomorrow", 1),
		"zero timeout":           strings.Replace(valid, "timeout: 10m", "timeout: 0s", 1),
		"too long timeout":       strings.Replace(valid, "timeout: 10m", "timeout: 2h", 1),
		"duplicate names":        valid + "            - name: unit-tests\n              kind: command\n              command: {run: 'true'}\n",
		"duplicate guarded edge": valid + "        - from: implement\n          to: done\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := workflow.Parse(strings.NewReader(input)); err == nil {
				t.Fatal("expected invalid verification")
			}
		})
	}
}

func TestNamedAgentsStagesAndGatesValidation(t *testing.T) {
	data, err := os.ReadFile("../../examples/awf-workflow-human.yaml")
	if err != nil {
		t.Fatal(err)
	}
	valid := string(data)
	for name, input := range map[string]string{
		"duplicate agent":          strings.Replace(valid, "  agents:", "  agents:\n    - name: developer\n      provider: {kind: codex, codex: {}}", 1),
		"duplicate stage":          strings.Replace(valid, "      stages:", "      stages:\n        - name: design", 1),
		"unknown agent":            strings.Replace(valid, "agent: developer", "agent: missing", 1),
		"mismatched provider":      strings.Replace(valid, "kind: codex", "kind: claude", 1),
		"extra provider":           strings.Replace(valid, "kind: codex", "kind: codex\n        claude: {}", 1),
		"duplicate gate":           strings.Replace(valid, "- name: human-acceptance", "- name: human-acceptance\n            - name: human-acceptance", 1),
		"gate kind removed":        strings.Replace(valid, "- name: human-acceptance", "- name: human-acceptance\n              kind: human-approval", 1),
		"human check removed":      strings.Replace(valid, "          gates:", "          execution: worker-workspace\n          checks:\n            - name: invalid\n              kind: human-approval\n          gates:", 1),
		"runtime provider removed": strings.Replace(valid, "projectKey:", "provider: codex\n      projectKey:", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := workflow.Parse(strings.NewReader(input)); err == nil {
				t.Fatal("expected invalid configuration")
			}
		})
	}
}

func TestStoredProjectUpgrade(t *testing.T) {
	raw := []byte(`{"apiVersion":"awf/v1","kind":"Project","metadata":{"project":"old"},"spec":{
 "agentRuntime":{"type":"paseo","paseo":{"projectKey":"remote:github.com/example/project","provider":"codex","model":"old-model","thinking":"high"}},
 "workflows":{"feature":{"initialStage":"design","stages":{"design":{"prompt":"Design"},"done":{"terminal":true}},
 "transitions":[{"from":"design","to":"done","verification":{"execution":"worker-workspace","checks":[{"name":"tests","kind":"command","command":{"run":"true"}},{"name":"accept","kind":"human-approval"}]}}]}}}}`)
	c, err := workflow.DecodeStored(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	w := c.Spec.Workflows["feature"]
	if w.InitialStage != "backlog" || w.StageDefinition("design").Agent != "developer" {
		t.Fatalf("lost stage identity: %+v", w)
	}
	a, ok := c.Agent("developer")
	if !ok || a.Provider.Settings().Model != "old-model" || a.Provider.Settings().Thinking != "high" {
		t.Fatalf("lost provider settings: %+v", a)
	}
	edge := w.Transitions[1]
	if len(edge.Checks) != 1 || len(edge.Gates) != 1 || edge.Gates[0].Name != "accept" {
		t.Fatalf("lost requirements: %+v", edge)
	}
}
