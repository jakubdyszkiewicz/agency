package workflow

import (
	"errors"
	"fmt"
	"io"
	"regexp"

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
	Workflows map[string]Workflow `json:"workflows" yaml:"workflows"`
}

type Workflow struct {
	InitialStage string           `json:"initialStage" yaml:"initialStage"`
	Stages       map[string]Stage `json:"stages" yaml:"stages"`
	Transitions  []Transition     `json:"transitions,omitempty" yaml:"transitions,omitempty"`
}

type Stage struct {
	Prompt   string `json:"prompt,omitempty" yaml:"prompt,omitempty"`
	Terminal bool   `json:"terminal,omitempty" yaml:"terminal,omitempty"`
}

type Transition struct {
	From string `json:"from" yaml:"from"`
	To   string `json:"to" yaml:"to"`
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
	return config, config.Validate()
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
	for name, w := range c.Spec.Workflows {
		if !namePattern.MatchString(name) {
			return fmt.Errorf("invalid workflow name %q", name)
		}
		if _, ok := w.Stages[w.InitialStage]; !ok || w.InitialStage == "" {
			return fmt.Errorf("workflow %q: initialStage must name a declared stage", name)
		}
		for stage := range w.Stages {
			if !namePattern.MatchString(stage) {
				return fmt.Errorf("workflow %q: invalid stage name %q", name, stage)
			}
		}
		for _, edge := range w.Transitions {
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
