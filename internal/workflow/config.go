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
	Agents       []AgentDefinition   `json:"agents,omitempty" yaml:"agents,omitempty"`
	Workflows    map[string]Workflow `json:"workflows" yaml:"workflows"`
}

type AgentRuntime struct {
	Type  string `json:"type" yaml:"type"`
	Paseo *Paseo `json:"paseo,omitempty" yaml:"paseo,omitempty"`
}

type Paseo struct {
	ProjectKey string `json:"projectKey" yaml:"projectKey"`
	Host       string `json:"host,omitempty" yaml:"host,omitempty"`
}

type AgentDefinition struct {
	Name     string   `json:"name" yaml:"name"`
	Provider Provider `json:"provider" yaml:"provider"`
	Prompt   string   `json:"prompt,omitempty" yaml:"prompt,omitempty"`
}
type Provider struct {
	Opencode *ProviderSettings `json:"opencode,omitempty" yaml:"opencode,omitempty"`
	Kind     string            `json:"kind" yaml:"kind"`
	Codex    *ProviderSettings `json:"codex,omitempty" yaml:"codex,omitempty"`
	Mock     *ProviderSettings `json:"mock,omitempty" yaml:"mock,omitempty"`
	Claude   *ProviderSettings `json:"claude,omitempty" yaml:"claude,omitempty"`
}
type ProviderSettings struct {
	Model    string `json:"model,omitempty" yaml:"model,omitempty"`
	Thinking string `json:"thinking,omitempty" yaml:"thinking,omitempty"`
	Mode     string `json:"mode,omitempty" yaml:"mode,omitempty"`
}

func (p Provider) Settings() ProviderSettings {
	if p.Kind == "opencode" && p.Opencode != nil {
		return *p.Opencode
	}
	if p.Kind == "mock" && p.Mock != nil {
		return *p.Mock
	}
	if p.Kind == "codex" && p.Codex != nil {
		return *p.Codex
	}
	if p.Kind == "claude" && p.Claude != nil {
		return *p.Claude
	}
	return ProviderSettings{}
}
func (c Config) Agent(name string) (AgentDefinition, bool) {
	for _, a := range c.Spec.Agents {
		if a.Name == name {
			return a, true
		}
	}
	return AgentDefinition{}, false
}

type Workflow struct {
	InitialStage string       `json:"initialStage" yaml:"initialStage"`
	StartStage   string       `json:"startStage" yaml:"startStage"`
	Stages       []Stage      `json:"stages" yaml:"stages"`
	Transitions  []Transition `json:"transitions,omitempty" yaml:"transitions,omitempty"`
}

type Stage struct {
	Name     string `json:"name" yaml:"name"`
	Agent    string `json:"agent,omitempty" yaml:"agent,omitempty"`
	Prompt   string `json:"prompt,omitempty" yaml:"prompt,omitempty"`
	Terminal bool   `json:"terminal,omitempty" yaml:"terminal,omitempty"`
}

type Transition struct {
	From         string `json:"from" yaml:"from"`
	To           string `json:"to" yaml:"to"`
	Verification `yaml:",inline"`
}

const MaxVerificationDuration = 30 * time.Minute

type Gate struct {
	Name string `json:"name" yaml:"name"`
}
type Verification struct {
	Gates     []Gate  `json:"gates,omitempty" yaml:"gates,omitempty"`
	Execution string  `json:"execution,omitempty" yaml:"execution,omitempty"`
	Checks    []Check `json:"checks,omitempty" yaml:"checks,omitempty"`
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

func (w Workflow) Stage(name string) (Stage, bool) {
	for _, s := range w.Stages {
		if s.Name == name {
			return s, true
		}
	}
	return Stage{}, false
}
func (w Workflow) StageDefinition(name string) Stage { s, _ := w.Stage(name); return s }
func (v Verification) Required() bool                { return len(v.Checks) > 0 || len(v.Gates) > 0 }

func (v Verification) Validate() error {
	if v.Execution != "worker-workspace" && v.Execution != "" {
		return errors.New("execution must be worker-workspace; other execution modes are not implemented")
	}
	if len(v.Checks) > 16 || len(v.Gates) > 16 {
		return errors.New("a transition may contain at most 16 checks and 16 gates")
	}
	names := map[string]bool{}
	for _, c := range v.Checks {
		if !namePattern.MatchString(c.Name) || names[c.Name] {
			return fmt.Errorf("invalid or duplicate check name %q", c.Name)
		}
		names[c.Name] = true
		if c.Kind != "command" || c.Command == nil {
			return fmt.Errorf("check %q: supported check kind is command", c.Name)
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
	names = map[string]bool{}
	for _, g := range v.Gates {
		if !namePattern.MatchString(g.Name) || names[g.Name] {
			return fmt.Errorf("invalid or duplicate gate name %q", g.Name)
		}
		names[g.Name] = true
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
		w.Stages = append([]Stage(nil), w.Stages...)
		if w.InitialStage != "backlog" {
			w.StartStage = w.InitialStage
			w.InitialStage = "backlog"
		}
		if _, ok := w.Stage("backlog"); !ok {
			w.Stages = append([]Stage{{Name: "backlog"}}, w.Stages...)
		}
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
	if c.APIVersion != "awf/v1" || c.Kind != "Project" {
		return errors.New("expected apiVersion awf/v1 and kind Project")
	}
	if !namePattern.MatchString(c.Metadata.Project) {
		return errors.New("metadata.project must be a name containing letters, digits, underscores or hyphens, starting with a letter or digit")
	}
	if len(c.Spec.Workflows) == 0 {
		return errors.New("spec.workflows must contain at least one workflow")
	}
	if runtime := c.Spec.AgentRuntime; runtime != nil {
		if runtime.Type != "paseo" || runtime.Paseo == nil || strings.TrimSpace(runtime.Paseo.ProjectKey) == "" {
			return errors.New("agentRuntime requires type paseo and paseo.projectKey")
		}
	}
	agents := map[string]bool{}
	for _, a := range c.Spec.Agents {
		if !namePattern.MatchString(a.Name) || agents[a.Name] {
			return fmt.Errorf("invalid or duplicate agent name %q", a.Name)
		}
		agents[a.Name] = true
		settings := map[string]*ProviderSettings{"codex": a.Provider.Codex, "claude": a.Provider.Claude, "mock": a.Provider.Mock, "opencode": a.Provider.Opencode}
		if settings[a.Provider.Kind] == nil {
			return fmt.Errorf("agent %q: provider requires a supported kind and its matching settings block", a.Name)
		}
		for kind, value := range settings {
			if kind != a.Provider.Kind && value != nil {
				return fmt.Errorf("agent %q: provider settings %q do not match kind %q", a.Name, kind, a.Provider.Kind)
			}
		}
	}
	for name, w := range c.Spec.Workflows {
		if !namePattern.MatchString(name) {
			return fmt.Errorf("invalid workflow name %q", name)
		}
		if _, ok := w.Stage(w.InitialStage); !ok || w.InitialStage == "" {
			return fmt.Errorf("workflow %q: initialStage must name a declared stage", name)
		}
		if w.InitialStage != "backlog" {
			return fmt.Errorf("workflow %q: initialStage must be backlog", name)
		}
		if _, ok := w.Stage(w.StartStage); !ok || w.StartStage == "" || w.StartStage == "backlog" {
			return fmt.Errorf("workflow %q: startStage must name a declared working stage", name)
		}
		if w.StageDefinition("backlog").Terminal {
			return fmt.Errorf("workflow %q: backlog cannot be terminal", name)
		}
		stageNames := map[string]bool{}
		for _, def := range w.Stages {
			stage := def.Name
			if stageNames[stage] {
				return fmt.Errorf("workflow %q: duplicate stage %q", name, stage)
			}
			stageNames[stage] = true
			if def.Agent != "" && !agents[def.Agent] {
				return fmt.Errorf("workflow %q: stage %q references unknown agent %q", name, stage, def.Agent)
			}

			if !namePattern.MatchString(stage) {
				return fmt.Errorf("workflow %q: invalid stage name %q", name, stage)
			}
		}
		edges := map[string]bool{}
		for _, edge := range w.Transitions {
			key := edge.From + "\x00" + edge.To
			verified, seen := edges[key]
			if seen && (verified || edge.Required()) {
				return fmt.Errorf("workflow %q: duplicate transition %s to %s", name, edge.From, edge.To)
			}
			edges[key] = verified || edge.Required()
			if err := edge.Verification.Validate(); err != nil {
				return fmt.Errorf("workflow %q, transition %s to %s: %w", name, edge.From, edge.To, err)
			}
			if _, ok := w.Stage(edge.From); !ok {
				return fmt.Errorf("workflow %q: transition source %q is not a declared stage", name, edge.From)
			}
			if _, ok := w.Stage(edge.To); !ok {
				return fmt.Errorf("workflow %q: transition target %q is not a declared stage", name, edge.To)
			}
		}
	}
	return nil
}
