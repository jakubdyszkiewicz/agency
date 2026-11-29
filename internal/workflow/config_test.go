package workflow_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"agency/internal/workflow"
)

func TestParse(t *testing.T) {
	data, err := os.ReadFile("../../examples/agency-workflow.yaml")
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
		"wrong version":         strings.Replace(valid, "agency/v1", "agency/v99", 1),
		"wrong kind":            strings.Replace(valid, "Project", "Other", 1),
		"missing project":       strings.Replace(valid, "project: example-project", "project: ''", 1),
		"invalid name":          strings.Replace(valid, "project: example-project", "project: a/b", 1),
		"invalid workflow name": strings.Replace(valid, "feature:", "bad/name:", 1),
		"invalid stage name":    strings.Replace(valid, "name: design", "name: bad/name", 1),
		"reserved done":         strings.Replace(valid, "name: design", "name: done", 1),
		"reserved backlog":      strings.Replace(valid, "name: design", "name: backlog", 1),
		"terminal before last":  strings.Replace(valid, "name: design", "name: design\n          terminal: true", 1),
		"unknown field":         strings.Replace(valid, "name: design", "name: design\n          termnal: true", 1),
		"duplicate key":         strings.Replace(valid, "project: example-project", "project: example-project\n  project: other", 1),
		"multiple documents":    valid + "\n---\n" + valid,
		"no workflows":          "apiVersion: agency/v1\nkind: Project\nmetadata: {project: test}\nspec: {repository: github.com/example/project, workflows: {}}",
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

func TestFirstStageFollowsImplicitBacklog(t *testing.T) {
	definition := "apiVersion: agency/v1\nkind: Project\nmetadata: {project: old}\nspec:\n  repository: github.com/example/project\n  workflows:\n    feature:\n      stages:\n        - {name: design, prompt: Write a design}\n"
	c, err := workflow.Parse(strings.NewReader(definition))
	if err != nil {
		t.Fatal(err)
	}
	w := c.Spec.Workflows["feature"]
	if w.InitialStage != "backlog" || w.StartStage != "design" || w.Transitions[0].From != "backlog" || w.Transitions[0].To != "design" {
		t.Fatalf("stage order: %+v", w)
	}
	if _, ok := w.Stage("backlog"); !ok {
		t.Fatal("backlog missing")
	}
}

func TestCommandVerificationSchema(t *testing.T) {
	valid := `apiVersion: agency/v1
kind: Project
metadata: {project: checks}
spec:
  repository: github.com/example/project
  workflows:
    feature:
      stages:
        - name: implement
          verification:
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
	check := c.Spec.Workflows["feature"].Transitions[1].Checks[0]
	if check.Command.Run != "mise run test:unit" || check.Name != "unit-tests" {
		t.Fatalf("wrong check: %+v", check)
	}
	for name, input := range map[string]string{
		"unsupported execution": strings.Replace(valid, "execution: worker-workspace", "execution: git-checkout", 1),
		"unsupported kind":      strings.Replace(valid, "kind: command", "kind: agent-review", 1),
		"empty run":             strings.Replace(valid, "run: mise run test:unit", "run: ''", 1),
		"absolute directory":    strings.Replace(valid, "workingDirectory: .", "workingDirectory: /tmp", 1),
		"parent directory":      strings.Replace(valid, "workingDirectory: .", "workingDirectory: ../other", 1),
		"invalid timeout":       strings.Replace(valid, "timeout: 10m", "timeout: tomorrow", 1),
		"zero timeout":          strings.Replace(valid, "timeout: 10m", "timeout: 0s", 1),
		"too long timeout":      strings.Replace(valid, "timeout: 10m", "timeout: 2h", 1),
		"duplicate names":       valid + "              - name: unit-tests\n                kind: command\n                command: {run: 'true'}\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := workflow.Parse(strings.NewReader(input)); err == nil {
				t.Fatal("expected invalid verification")
			}
		})
	}
}

// A transition's check timeouts add up to at most 2h, the total verification
// limit; longer stages are rejected at apply time instead of being cut off.
func TestCheckTimeoutsAddUpToTheTotalLimit(t *testing.T) {
	stage := func(timeouts ...string) string {
		doc := `apiVersion: agency/v1
kind: Project
metadata: {project: checks}
spec:
  repository: github.com/example/project
  workflows:
    feature:
      stages:
        - name: implement
          verification:
            execution: worker-workspace
            checks:
`
		for i, timeout := range timeouts {
			doc += fmt.Sprintf("              - {name: check-%d, kind: command, command: {run: 'true', timeout: %s}}\n", i, timeout)
		}
		return doc
	}
	for _, timeouts := range [][]string{{"10m", "15m", "10m", "30m"}, {"30m", "30m", "30m", "30m"}} {
		if _, err := workflow.Parse(strings.NewReader(stage(timeouts...))); err != nil {
			t.Fatalf("%v: %v", timeouts, err)
		}
	}
	_, err := workflow.Parse(strings.NewReader(stage("30m", "30m", "30m", "30m", "1s")))
	if err == nil || !strings.Contains(err.Error(), "2h") {
		t.Fatalf("check timeouts adding up to more than 2h: %v", err)
	}
}

func TestNamedAgentsStagesAndGatesValidation(t *testing.T) {
	data, err := os.ReadFile("../../examples/agency-workflow-human.yaml")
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
		"runtime provider removed": strings.Replace(valid, "    type: paseo\n", "    type: paseo\n    paseo:\n      provider: codex\n", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := workflow.Parse(strings.NewReader(input)); err == nil {
				t.Fatal("expected invalid configuration")
			}
		})
	}
}

func TestReviewConfiguration(t *testing.T) {
	data, err := os.ReadFile("../../examples/agency-workflow-review.yaml")
	if err != nil {
		t.Fatal(err)
	}
	valid := string(data)
	config, err := workflow.Parse(strings.NewReader(valid))
	if err != nil {
		t.Fatal(err)
	}
	review := config.Spec.Workflows["feature"].Stages[0].Verification.Review
	if review == nil || review.Rounds() != 3 || len(review.Reviewers) != 1 || review.Reviewers[0].Agent != "design-reviewer" {
		t.Fatalf("review: %+v", review)
	}
	if !config.Spec.Workflows["feature"].Stages[0].Verification.Required() {
		t.Fatal("review alone must count as verification")
	}
	if got := (workflow.Review{}).Rounds(); got != 3 {
		t.Fatalf("default rounds: %d", got)
	}
	reviewer := "                - name: design-review\n                  agent: design-reviewer\n"
	for name, input := range map[string]string{
		"needs worker workspace":  strings.Replace(valid, "            execution: worker-workspace\n", "", 1),
		"two reviewers":           strings.Replace(valid, reviewer, reviewer+"                - name: second\n                  agent: developer\n", 1),
		"no reviewers":            strings.Replace(valid, reviewer, "", 1),
		"unknown reviewer agent":  strings.Replace(valid, "agent: design-reviewer\n                  prompt", "agent: nobody\n                  prompt", 1),
		"reviewer is stage agent": strings.Replace(valid, "agent: design-reviewer\n                  prompt", "agent: developer\n                  prompt", 1),
		"too many rounds":         strings.Replace(valid, "maxRounds: 3", "maxRounds: 11", 1),
		"negative rounds":         strings.Replace(valid, "maxRounds: 3", "maxRounds: -1", 1),
		"invalid reviewer name":   strings.Replace(valid, "name: design-review\n", "name: bad/name\n", 1),
		"stage without agent":     strings.Replace(valid, "          agent: developer\n          prompt: Write the design", "          prompt: Write the design", 1),
		"unknown review field":    strings.Replace(valid, "maxRounds: 3", "maxRounds: 3\n              autoApprove: true", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if input == valid {
				t.Fatal("mutation did not apply")
			}
			if _, err := workflow.Parse(strings.NewReader(input)); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

const pullRequestProject = `apiVersion: agency/v1
kind: Project
metadata: {project: pr}
spec:
  repository: github.com/example/project
  agentRuntime:
    type: paseo
  agents:
    - name: developer
      provider: {kind: codex, codex: {}}
  workflows:
    feature:
      stages:
        - name: implement
          agent: developer
        - name: pull-request
          agent: developer
          pullRequest:
            maxRounds: 7
`

func TestRepositoryIsRequiredAndInfersThePaseoProjectKey(t *testing.T) {
	config, err := workflow.Parse(strings.NewReader(pullRequestProject))
	if err != nil {
		t.Fatal(err)
	}
	if config.Spec.Repository != "github.com/example/project" || config.PaseoProjectKey() != "remote:github.com/example/project" {
		t.Fatalf("config: %+v", config.Spec)
	}
	if p := config.Spec.AgentRuntime.Paseo; p == nil || p.ProjectKey != "remote:github.com/example/project" {
		t.Fatalf("the inferred key is part of the normalized project: %+v", p)
	}
	explicit := strings.Replace(pullRequestProject, "    type: paseo\n", "    type: paseo\n    paseo:\n      projectKey: project-key\n", 1)
	config, err = workflow.Parse(strings.NewReader(explicit))
	if err != nil || config.PaseoProjectKey() != "project-key" {
		t.Fatalf("an explicit key wins: %v %q", err, config.PaseoProjectKey())
	}
	for name, input := range map[string]string{
		"missing":       strings.Replace(pullRequestProject, "  repository: github.com/example/project\n", "", 1),
		"no host":       strings.Replace(pullRequestProject, "github.com/example/project", "example/project", 1),
		"four parts":    strings.Replace(pullRequestProject, "github.com/example/project", "github.com/example/project/extra", 1),
		"empty name":    strings.Replace(pullRequestProject, "github.com/example/project", "github.com/example/", 1),
		"whitespace":    strings.Replace(pullRequestProject, "github.com/example/project", "github.com/exa mple/project", 1),
		"no repository": "apiVersion: agency/v1\nkind: Project\nmetadata: {project: x}\nspec:\n  workflows:\n    f:\n      stages: [{name: a}]\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := workflow.Parse(strings.NewReader(input)); err == nil {
				t.Fatal("expected an error")
			} else if name == "missing" && !strings.Contains(err.Error(), "spec.repository is required") {
				t.Fatalf("the error must explain the new requirement: %v", err)
			}
		})
	}
	// A repository without a GitHub remote is fine without a pull request stage,
	// with an explicit project key.
	other := strings.Replace(strings.Replace(pullRequestProject, "github.com/example/project", "git.example.com/team/project", 1), "          pullRequest:\n            maxRounds: 7\n", "", 1)
	if _, err := workflow.Parse(strings.NewReader(other)); err != nil {
		t.Fatalf("other hosts are fine without a pull request stage: %v", err)
	}
}

func TestPullRequestStageConfiguration(t *testing.T) {
	config, err := workflow.Parse(strings.NewReader(pullRequestProject))
	if err != nil {
		t.Fatal(err)
	}
	stage := config.Spec.Workflows["feature"].Stages[1]
	if stage.PullRequest == nil || stage.PullRequest.Rounds() != 7 {
		t.Fatalf("stage: %+v", stage)
	}
	if got := (workflow.PullRequest{}).Rounds(); got != 20 {
		t.Fatalf("default rounds: %d", got)
	}
	if edge := config.Spec.Workflows["feature"].Transitions[2]; edge.Required() {
		t.Fatal("a pull request stage has no verification")
	}
	withoutRounds := strings.Replace(pullRequestProject, "            maxRounds: 7\n", "            maxRounds: 0\n", 1)
	if c, err := workflow.Parse(strings.NewReader(withoutRounds)); err != nil || c.Spec.Workflows["feature"].Stages[1].PullRequest.Rounds() != 20 {
		t.Fatalf("zero means the default: %v", err)
	}
	for name, input := range map[string]string{
		"too many rounds":         strings.Replace(pullRequestProject, "maxRounds: 7", "maxRounds: 101", 1),
		"negative rounds":         strings.Replace(pullRequestProject, "maxRounds: 7", "maxRounds: -1", 1),
		"unknown field":           strings.Replace(pullRequestProject, "maxRounds: 7", "maxRounds: 7\n            base: main", 1),
		"no agent":                strings.Replace(pullRequestProject, "        - name: pull-request\n          agent: developer\n", "        - name: pull-request\n", 1),
		"no agent runtime":        strings.Replace(pullRequestProject, "  agentRuntime:\n    type: paseo\n", "", 1),
		"not github":              strings.Replace(pullRequestProject, "github.com/example/project", "gitlab.com/example/project", 1),
		"with verification":       strings.Replace(pullRequestProject, "          pullRequest:\n", "          verification:\n            gates: [{name: human}]\n          pullRequest:\n", 1),
		"with execution":          strings.Replace(pullRequestProject, "          pullRequest:\n", "          verification:\n            execution: worker-workspace\n          pullRequest:\n", 1),
		"two pull request stages": pullRequestProject + "        - name: again\n          agent: developer\n          pullRequest: {}\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := workflow.Parse(strings.NewReader(input)); err == nil {
				t.Fatal("expected a validation error")
			}
		})
	}
}

func TestDecodeStoredFillsTheRepositoryFromTheProjectKey(t *testing.T) {
	stored := `{"apiVersion":"agency/v1","kind":"Project","metadata":{"project":"old"},"spec":{"agentRuntime":{"type":"paseo","paseo":{"projectKey":"remote:github.com/example/project"}},"agents":[{"name":"developer","provider":{"kind":"codex","codex":{}}}],"workflows":{"feature":{"stages":[{"name":"build","agent":"developer"}]}}}}`
	config, err := workflow.DecodeStored([]byte(stored))
	if err != nil || config.Spec.Repository != "github.com/example/project" || config.PaseoProjectKey() != "remote:github.com/example/project" {
		t.Fatalf("stored: %+v %v", config.Spec, err)
	}
	for name, key := range map[string]string{"other key": "custom-key", "not a repository": "remote:nonsense"} {
		other := strings.Replace(stored, "remote:github.com/example/project", key, 1)
		config, err := workflow.DecodeStored([]byte(other))
		if err != nil || config.Spec.Repository != "" || config.PaseoProjectKey() != key {
			t.Fatalf("%s: a stored project without a repository stays as it is: %+v %v", name, config.Spec, err)
		}
	}
}

func TestPullRequestExampleIsValid(t *testing.T) {
	data, err := os.ReadFile("../../examples/agency-workflow-pull-request.yaml")
	if err != nil {
		t.Fatal(err)
	}
	config, err := workflow.Parse(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	stage := config.Spec.Workflows["feature"].Stages[1]
	if stage.PullRequest == nil || stage.PullRequest.Rounds() != 20 || config.PaseoProjectKey() != "remote:github.com/example/project" {
		t.Fatalf("example: %+v", stage)
	}
}

func TestLeadValidation(t *testing.T) {
	data, err := os.ReadFile("../../examples/agency-workflow-lead.yaml")
	if err != nil {
		t.Fatal(err)
	}
	valid := string(data)
	config, err := workflow.Parse(strings.NewReader(valid))
	if err != nil {
		t.Fatal(err)
	}
	if config.Spec.Lead == nil || config.Spec.Lead.Agent != "lead" || !strings.Contains(config.Spec.Lead.Prompt, "finishing") {
		t.Fatalf("lead not parsed: %+v", config.Spec.Lead)
	}
	for name, input := range map[string]string{
		"unknown agent":       strings.Replace(valid, "    agent: lead", "    agent: ghost", 1),
		"used by a stage":     strings.Replace(valid, "    agent: lead", "    agent: developer", 1),
		"unknown lead field":  strings.Replace(valid, "    agent: lead", "    agent: lead\n    mode: auto", 1),
		"stage uses the lead": strings.Replace(valid, "name: implement\n          agent: developer", "name: implement\n          agent: lead", 1),
		"no agent runtime":    strings.Replace(valid, "  agentRuntime:\n    type: paseo\n", "", 1),
		"reviewer is lead":    strings.Replace(valid, "          prompt: Implement the approved design and add tests.", "          prompt: Implement.\n          verification:\n            execution: worker-workspace\n            review:\n              reviewers:\n                - {name: r, agent: lead}", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := workflow.Parse(strings.NewReader(input)); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
	without := strings.Replace(valid, "  lead:\n    agent: lead\n    prompt: |\n      Prefer finishing features over starting new ones.\n", "", 1)
	if c, err := workflow.Parse(strings.NewReader(without)); err != nil || c.Spec.Lead != nil {
		t.Fatalf("a project without spec.lead must stay valid: %v", err)
	}
}

func TestRetroNotifyLead(t *testing.T) {
	data, err := os.ReadFile("../../examples/agency-workflow-lead.yaml")
	if err != nil {
		t.Fatal(err)
	}
	with := func(block string) string { return strings.Replace(string(data), "spec:\n", "spec:\n"+block, 1) }
	parse := func(block string) (workflow.Config, error) { return workflow.Parse(strings.NewReader(with(block))) }
	if c, err := parse("  retro:\n    notifyLead: true\n"); err != nil || !c.RetroNotifyLead() {
		t.Fatalf("notifyLead true: %v", err)
	}
	// notifyLead does not need retro collection: submitted retros count too.
	for name, block := range map[string]string{"absent": "", "unset": "  retro:\n    enabled: true\n", "false": "  retro:\n    notifyLead: false\n"} {
		if c, err := parse(block); err != nil || c.RetroNotifyLead() {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := parse("  retro:\n    notifyLead: sometimes\n"); err == nil {
		t.Fatal("notifyLead must be a boolean")
	}
	noLead := strings.Replace(with("  retro:\n    notifyLead: true\n"), "  lead:", "  unusedLead:", 1)
	if _, err := workflow.Parse(strings.NewReader(noLead)); err == nil {
		t.Fatal("notifyLead without spec.lead must be rejected")
	}
}

func TestRetroConfiguration(t *testing.T) {
	data, err := os.ReadFile("../../examples/agency-workflow.yaml")
	if err != nil {
		t.Fatal(err)
	}
	valid := string(data)
	withRetro := func(block string) string {
		return strings.Replace(valid, "spec:\n", "spec:\n"+block, 1)
	}
	c, err := workflow.Parse(strings.NewReader(withRetro("  retro:\n    enabled: true\n    prompt: |\n      Was the template useful?\n")))
	if err != nil || !c.RetroEnabled() || !strings.Contains(c.Spec.Retro.Prompt, "template") {
		t.Fatalf("retro not parsed: %+v %v", c.Spec.Retro, err)
	}
	// A disabled section with a prompt is valid and does nothing.
	if c, err := workflow.Parse(strings.NewReader(withRetro("  retro:\n    enabled: false\n    prompt: x\n"))); err != nil || c.RetroEnabled() {
		t.Fatalf("disabled: %v", err)
	}
	for name, input := range map[string]string{
		"unknown field":   withRetro("  retro:\n    enabled: true\n    reminders: 3\n"),
		"no runtime":      strings.Replace(withRetro("  retro:\n    enabled: true\n"), "  agentRuntime:\n    type: paseo\n", "", 1),
		"enabled is text": withRetro("  retro:\n    enabled: sometimes\n"),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := workflow.Parse(strings.NewReader(input)); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
	// Without spec.retro the stored form, and so the digest, is unchanged.
	base, err := workflow.Parse(strings.NewReader(valid))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(base)
	if err != nil || strings.Contains(string(raw), "retro") || base.Spec.Retro != nil {
		t.Fatalf("an absent spec.retro must not appear in the stored JSON: %s %v", raw, err)
	}
}

func TestPullRequestRequireUpToDate(t *testing.T) {
	config, err := workflow.Parse(strings.NewReader(pullRequestProject))
	if err != nil {
		t.Fatal(err)
	}
	if config.Spec.Workflows["feature"].Stages[1].PullRequest.RequireUpToDate {
		t.Fatal("the setting defaults to false")
	}
	on := strings.Replace(pullRequestProject, "maxRounds: 7", "maxRounds: 7\n            requireUpToDate: true", 1)
	config, err = workflow.Parse(strings.NewReader(on))
	if err != nil || !config.Spec.Workflows["feature"].Stages[1].PullRequest.RequireUpToDate {
		t.Fatalf("requireUpToDate parses: %v", err)
	}
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var stored workflow.Config
	if err := json.Unmarshal(data, &stored); err != nil || !stored.Spec.Workflows["feature"].Stages[1].PullRequest.RequireUpToDate {
		t.Fatalf("the setting round-trips through stored configuration: %v", err)
	}
	if _, err := workflow.Parse(strings.NewReader(strings.Replace(pullRequestProject, "maxRounds: 7", "requireUpToDate: sometimes", 1))); err == nil {
		t.Fatal("a non-boolean is rejected")
	}
	w := config.Spec.Workflows["feature"]
	if previous, ok := w.PreviousStage("pull-request"); !ok || previous.Name != "implement" {
		t.Fatalf("previous stage: %+v %v", previous, ok)
	}
	if previous, ok := w.PreviousStage("implement"); ok {
		t.Fatalf("the first stage has no previous stage: %+v", previous)
	}
}

func TestAttachmentCheckSchema(t *testing.T) {
	valid := `apiVersion: agency/v1
kind: Project
metadata: {project: checks}
spec:
  repository: github.com/example/project
  workflows:
    feature:
      stages:
        - name: qa
          verification:
            checks:
              - name: qa-video
                kind: attachment
                attachment:
                  types: [video/webm, "Image/*"]
`
	c, err := workflow.Parse(strings.NewReader(valid))
	if err != nil {
		t.Fatalf("an attachment-only stage needs no execution: %v", err)
	}
	v := c.Spec.Workflows["feature"].Stages[0].Verification
	if v.Budget() != workflow.VerificationOverhead {
		t.Fatalf("attachment checks must not add to the timeout budget: %s", v.Budget())
	}
	if a := v.Checks[0].Attachment; a == nil || !a.Matches("image/png") || a.Description() != "an attachment of type video/webm or Image/* uploaded in this stage" {
		t.Fatalf("check: %+v", v.Checks[0])
	}
	many := "video/webm, video/mp4, a/b, a/c, a/d, a/e, a/f, a/g, a/h"
	for name, input := range map[string]string{
		"empty types":           strings.Replace(valid, "[video/webm, \"Image/*\"]", "[]", 1),
		"too many types":        strings.Replace(valid, "video/webm, \"Image/*\"", many, 1),
		"invalid media type":    strings.Replace(valid, "video/webm", "video", 1),
		"wildcard subtype":      strings.Replace(valid, "video/webm", "*/webm", 1),
		"missing block":         strings.Replace(valid, "                attachment:\n                  types: [video/webm, \"Image/*\"]\n", "", 1),
		"command on attachment": strings.Replace(valid, "                attachment:", "                command: {run: 'true'}\n                attachment:", 1),
		"attachment on command": strings.Replace(strings.Replace(valid, "kind: attachment", "kind: command\n                command: {run: 'true'}", 1), "          verification:", "          verification:\n            execution: worker-workspace", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := workflow.Parse(strings.NewReader(input)); err == nil {
				t.Fatal("expected invalid attachment check")
			}
		})
	}
}

func TestQAExampleIsValid(t *testing.T) {
	data, err := os.ReadFile("../../examples/agency-workflow-qa.yaml")
	if err != nil {
		t.Fatal(err)
	}
	config, err := workflow.Parse(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	qa := config.Spec.Workflows["feature"].Stages[1]
	if qa.Name != "qa" || len(qa.Verification.Checks) != 1 || qa.Verification.Checks[0].Kind != "attachment" || len(qa.Verification.Gates) != 1 {
		t.Fatalf("qa stage: %+v", qa)
	}
}
