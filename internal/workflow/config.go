package workflow

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

type Config struct {
	APIVersion string   `json:"apiVersion" yaml:"apiVersion"`
	Kind       string   `json:"kind" yaml:"kind"`
	Metadata   Metadata `json:"metadata" yaml:"metadata"`
	Spec       Spec     `json:"spec" yaml:"spec"`
}

type Metadata struct {
	Project string `json:"project" yaml:"project"`
}

type Spec struct {
	AgentRuntime *AgentRuntime       `json:"agentRuntime,omitempty" yaml:"agentRuntime,omitempty"`
	Workflows    map[string]Workflow `json:"workflows" yaml:"workflows"`
}

type AgentRuntime struct {
	Type  string `json:"type" yaml:"type"`
	Paseo *Paseo `json:"paseo,omitempty" yaml:"paseo,omitempty"`
}

type Paseo struct {
	ProjectID string `json:"projectId" yaml:"projectId"`
	Provider  string `json:"provider,omitempty" yaml:"provider,omitempty"`
	Model     string `json:"model,omitempty" yaml:"model,omitempty"`
	Thinking  string `json:"thinking,omitempty" yaml:"thinking,omitempty"`
	Mode      string `json:"mode,omitempty" yaml:"mode,omitempty"`
	Host      string `json:"host,omitempty" yaml:"host,omitempty"`
}

type Workflow struct {
	InitialStage string           `json:"initialStage" yaml:"initialStage"`
	StartStage   string           `json:"startStage" yaml:"startStage"`
	Stages       map[string]Stage `json:"stages" yaml:"stages"`
	Transitions  []Transition     `json:"transitions,omitempty" yaml:"transitions,omitempty"`
}

type Stage struct {
	Prompt   string `json:"prompt,omitempty" yaml:"prompt,omitempty"`
	Terminal bool   `json:"terminal,omitempty" yaml:"terminal,omitempty"`
}

type Transition struct {
	From         string        `json:"from" yaml:"from"`
	To           string        `json:"to" yaml:"to"`
	Verification *Verification `json:"verification,omitempty" yaml:"verification,omitempty"`
}

const MaxVerificationDuration = 30 * time.Minute

type Verification struct {
	Execution string  `json:"execution" yaml:"execution"`
	Checks    []Check `json:"checks" yaml:"checks"`
}

type Check struct {
	Name    string   `json:"name" yaml:"name"`
	Kind    string   `json:"kind" yaml:"kind"`
	Command *Command `json:"command,omitempty" yaml:"command,omitempty"`
}

type Command struct {
	Run              string `json:"run" yaml:"run"`
	WorkingDirectory string `json:"workingDirectory,omitempty" yaml:"workingDirectory,omitempty"`
	Timeout          string `json:"timeout,omitempty" yaml:"timeout,omitempty"`
}

func (c Command) Duration() (time.Duration, error) {
	if c.Timeout == "" {
		return 10 * time.Minute, nil
	}
	d, err := time.ParseDuration(c.Timeout)
	if err != nil || d <= 0 || d > MaxVerificationDuration {
		return 0, errors.New("command timeout must be a positive duration of at most 30m")
	}
	return d, nil
}

func (v Verification) Validate() error {
	if v.Execution != "worker-workspace" && v.Execution != "" {
		return errors.New("verification.execution must be worker-workspace; other execution modes are not implemented")
	}
	if len(v.Checks) == 0 || len(v.Checks) > 16 {
		return errors.New("verification.checks must contain 1 to 16 checks")
	}
	names := map[string]bool{}
	for _, c := range v.Checks {
		if !namePattern.MatchString(c.Name) || names[c.Name] {
			return fmt.Errorf("invalid or duplicate check name %q", c.Name)
		}
		names[c.Name] = true
		if c.Kind == "human-approval" {
			if c.Command != nil {
				return fmt.Errorf("check %q: human-approval has no command settings", c.Name)
			}
			continue
		}
		if c.Kind != "command" || c.Command == nil {
			return fmt.Errorf("check %q: supported kinds are command and human-approval", c.Name)
		}
		if v.Execution != "worker-workspace" {
			return fmt.Errorf("check %q: commands require execution worker-workspace", c.Name)
		}
		if strings.TrimSpace(c.Command.Run) == "" {
			return fmt.Errorf("check %q: command.run is required", c.Name)
		}
		path := filepath.Clean(c.Command.WorkingDirectory)
		if filepath.IsAbs(path) || path == ".." || strings.HasPrefix(path, ".."+string(filepath.Separator)) {
			return fmt.Errorf("check %q: workingDirectory must stay inside the worker workspace", c.Name)
		}
		if _, err := c.Command.Duration(); err != nil {
			return fmt.Errorf("check %q: %w", c.Name, err)
		}
	}
	return nil
}

var namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)

func Parse(r io.Reader) (Config, error) {
	d := yaml.NewDecoder(r)
	d.KnownFields(true)
	var config Config
	if err := d.Decode(&config); err != nil {
		return Config{}, fmt.Errorf("decode workflow: %w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return Config{}, errors.New("expected exactly one workflow document")
	}
	config = config.Normalized()
	return config, config.Validate()
}

// Normalize older definitions without moving existing tickets. Backlog is reserved.
func (c Config) Normalized() Config {
	workflows := make(map[string]Workflow, len(c.Spec.Workflows))
	for name, w := range c.Spec.Workflows {
		stages := make(map[string]Stage, len(w.Stages)+1)
		for name, stage := range w.Stages {
			stages[name] = stage
		}
		if w.InitialStage != "backlog" {
			w.StartStage = w.InitialStage
			w.InitialStage = "backlog"
		}
		stage := stages["backlog"]
		stages["backlog"] = stage
		w.Stages = stages
		w.Transitions = append([]Transition(nil), w.Transitions...)
		found := false
		for _, edge := range w.Transitions {
			if edge.From == "backlog" && edge.To == w.StartStage {
				found = true
			}
		}
		if !found && w.StartStage != "" {
			w.Transitions = append([]Transition{{From: "backlog", To: w.StartStage}}, w.Transitions...)
		}
		workflows[name] = w
	}
	c.Spec.Workflows = workflows
	return c
}

func (c Config) Validate() error {
	if c.APIVersion != "awf/v1alpha1" || c.Kind != "ProjectWorkflows" {
		return errors.New("expected apiVersion awf/v1alpha1 and kind ProjectWorkflows")
	}
	if !namePattern.MatchString(c.Metadata.Project) {
		return errors.New("metadata.project must be a name containing letters, digits, underscores or hyphens, starting with a letter or digit")
	}
	if len(c.Spec.Workflows) == 0 {
		return errors.New("spec.workflows must contain at least one workflow")
	}
	if runtime := c.Spec.AgentRuntime; runtime != nil {
		if runtime.Type != "paseo" || runtime.Paseo == nil || strings.TrimSpace(runtime.Paseo.ProjectID) == "" {
			return errors.New("agentRuntime requires type paseo and paseo.projectId")
		}
	}
	for name, w := range c.Spec.Workflows {
		if !namePattern.MatchString(name) {
			return fmt.Errorf("invalid workflow name %q", name)
		}
		if _, ok := w.Stages[w.InitialStage]; !ok || w.InitialStage == "" {
			return fmt.Errorf("workflow %q: initialStage must name a declared stage", name)
		}
		if w.InitialStage != "backlog" {
			return fmt.Errorf("workflow %q: initialStage must be backlog", name)
		}
		if _, ok := w.Stages[w.StartStage]; !ok || w.StartStage == "" || w.StartStage == "backlog" {
			return fmt.Errorf("workflow %q: startStage must name a declared working stage", name)
		}
		if w.Stages["backlog"].Terminal {
			return fmt.Errorf("workflow %q: backlog cannot be terminal", name)
		}
		for stage := range w.Stages {
			if !namePattern.MatchString(stage) {
				return fmt.Errorf("workflow %q: invalid stage name %q", name, stage)
			}
		}
		edges := map[string]bool{}
		for _, edge := range w.Transitions {
			key := edge.From + "\x00" + edge.To
			verified, seen := edges[key]
			if seen && (verified || edge.Verification != nil) {
				return fmt.Errorf("workflow %q: duplicate transition %s to %s", name, edge.From, edge.To)
			}
			edges[key] = verified || edge.Verification != nil
			if edge.Verification != nil {
				if err := edge.Verification.Validate(); err != nil {
					return fmt.Errorf("workflow %q, transition %s to %s: %w", name, edge.From, edge.To, err)
				}
			}
			if _, ok := w.Stages[edge.From]; !ok {
				return fmt.Errorf("workflow %q: transition source %q is not a declared stage", name, edge.From)
			}
			if _, ok := w.Stages[edge.To]; !ok {
				return fmt.Errorf("workflow %q: transition target %q is not a declared stage", name, edge.To)
			}
		}
	}
	return nil
}
