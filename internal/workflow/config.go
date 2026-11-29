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
	// Repository is the project's repository as HOST/OWNER/NAME.
	Repository   string            `json:"repository" yaml:"repository"`
	AgentRuntime *AgentRuntime     `json:"agentRuntime,omitempty" yaml:"agentRuntime,omitempty"`
	Agents       []AgentDefinition `json:"agents,omitempty" yaml:"agents,omitempty"`
	// Lead is the optional long-lived agent that grooms features, dispatches
	// tickets and answers the workers' questions.
	Lead *Lead `json:"lead,omitempty" yaml:"lead,omitempty"`
	// Retro configures automatic retro collection when a ticket reaches done.
	Retro     *Retro              `json:"retro,omitempty" yaml:"retro,omitempty"`
	Workflows map[string]Workflow `json:"workflows" yaml:"workflows"`
}

// Lead configures the project lead: a named agent that no stage or reviewer uses.
type Lead struct {
	Agent  string `json:"agent" yaml:"agent"`
	Prompt string `json:"prompt,omitempty" yaml:"prompt,omitempty"`
}

// Retro configures asking each stage agent of a ticket for a retro when the
// ticket reaches done. It is disabled unless Enabled is set.
type Retro struct {
	Enabled bool `json:"enabled,omitempty" yaml:"enabled,omitempty"`
	// Prompt is appended to Agency's built-in retro prompt.
	Prompt string `json:"prompt,omitempty" yaml:"prompt,omitempty"`
	// NotifyLead sends the project lead a notice when new retros are recorded.
	// It is off by default; the lead then reads retros when asked.
	NotifyLead bool `json:"notifyLead,omitempty" yaml:"notifyLead,omitempty"`
}

// RetroNotifyLead reports whether the lead is notified of new retros.
func (c Config) RetroNotifyLead() bool { return c.Spec.Retro != nil && c.Spec.Retro.NotifyLead }

// RetroEnabled reports whether the project collects retros automatically.
func (c Config) RetroEnabled() bool { return c.Spec.Retro != nil && c.Spec.Retro.Enabled }

type AgentRuntime struct {
	Type  string `json:"type" yaml:"type"`
	Paseo *Paseo `json:"paseo,omitempty" yaml:"paseo,omitempty"`
}

type Paseo struct {
	ProjectKey string `json:"projectKey,omitempty" yaml:"projectKey,omitempty"`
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
	Name     string            `json:"name,omitempty" yaml:"name,omitempty"`
	Codex    *ProviderSettings `json:"codex,omitempty" yaml:"codex,omitempty"`
	Mock     *ProviderSettings `json:"mock,omitempty" yaml:"mock,omitempty"`
	Claude   *ProviderSettings `json:"claude,omitempty" yaml:"claude,omitempty"`
}

// PaseoName selects the configured Paseo provider, falling back to the kind.
func (p Provider) PaseoName() string {
	if p.Name != "" {
		return p.Name
	}
	return p.Kind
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
	InitialStage string       `json:"-" yaml:"-"`
	StartStage   string       `json:"-" yaml:"-"`
	Stages       []Stage      `json:"stages" yaml:"stages"`
	Transitions  []Transition `json:"-" yaml:"-"`
}

type Stage struct {
	Name         string       `json:"name" yaml:"name"`
	Agent        string       `json:"agent,omitempty" yaml:"agent,omitempty"`
	Prompt       string       `json:"prompt,omitempty" yaml:"prompt,omitempty"`
	Terminal     bool         `json:"-" yaml:"-"`
	Verification Verification `json:"verification,omitempty" yaml:"verification,omitempty"`
	// PullRequest marks a stage whose agent opens a pull request and looks
	// after it until a human merges it.
	PullRequest *PullRequest `json:"pullRequest,omitempty" yaml:"pullRequest,omitempty"`
}

// PullRequest configures a pull request stage.
type PullRequest struct {
	MaxRounds int `json:"maxRounds,omitempty" yaml:"maxRounds,omitempty"`
	// RequireUpToDate makes Agency itself require the branch to contain the base
	// branch's current head before the PR counts as ready to merge.
	RequireUpToDate bool `json:"requireUpToDate,omitempty" yaml:"requireUpToDate,omitempty"`
}

const DefaultPullRequestRounds, MaxPullRequestRounds = 20, 100

// Rounds is how many times Agency may wake the agent before it asks an admin.
func (p PullRequest) Rounds() int {
	if p.MaxRounds == 0 {
		return DefaultPullRequestRounds
	}
	return p.MaxRounds
}

type Transition struct {
	From         string `json:"from" yaml:"from"`
	To           string `json:"to" yaml:"to"`
	Verification `yaml:",inline"`
}

// MaxVerificationDuration bounds a single check's timeout.
const MaxVerificationDuration = 30 * time.Minute

// MaxTotalVerificationDuration bounds the timeouts of all checks of a transition
// added together.
const MaxTotalVerificationDuration = 2 * time.Hour

// VerificationOverhead is the allowance on top of the check timeouts for the Paseo
// work around them: workspace lookup, terminals, Git snapshots and gates.
const VerificationOverhead = 5 * time.Minute

// MaxTransitionDuration is the longest a transition request can run, with a margin
// for writing the response.
const MaxTransitionDuration = MaxTotalVerificationDuration + VerificationOverhead + 30*time.Second

// Budget bounds the whole verification: every check's timeout plus the overhead.
func (v Verification) Budget() time.Duration {
	total := VerificationOverhead
	for _, c := range v.Checks {
		if c.Command == nil {
			continue
		}
		d, err := c.Command.Duration()
		if err != nil {
			d = MaxVerificationDuration
		}
		total += d
	}
	return total
}

type Gate struct {
	Name string `json:"name" yaml:"name"`
}
type Verification struct {
	Gates     []Gate  `json:"gates,omitempty" yaml:"gates,omitempty"`
	Execution string  `json:"execution,omitempty" yaml:"execution,omitempty"`
	Checks    []Check `json:"checks,omitempty" yaml:"checks,omitempty"`
	Review    *Review `json:"review,omitempty" yaml:"review,omitempty"`
}

// Review asks another named agent to review the stage's committed work. It is
// evaluated after command checks and before gates.
type Review struct {
	MaxRounds int        `json:"maxRounds,omitempty" yaml:"maxRounds,omitempty"`
	Reviewers []Reviewer `json:"reviewers" yaml:"reviewers"`
}

type Reviewer struct {
	Name   string `json:"name" yaml:"name"`
	Agent  string `json:"agent" yaml:"agent"`
	Prompt string `json:"prompt,omitempty" yaml:"prompt,omitempty"`
}

const DefaultReviewRounds, MaxReviewRounds = 3, 10

// Rounds is the number of reviewer verdicts allowed before escalation.
func (r Review) Rounds() int {
	if r.MaxRounds == 0 {
		return DefaultReviewRounds
	}
	return r.MaxRounds
}

type Check struct {
	Name    string   `json:"name" yaml:"name"`
	Kind    string   `json:"kind" yaml:"kind"`
	Command *Command `json:"command,omitempty" yaml:"command,omitempty"`
	// Attachment is set for kind attachment: the check passes when an
	// attachment of one of its types was uploaded in the stage being left.
	Attachment *AttachmentCheck `json:"attachment,omitempty" yaml:"attachment,omitempty"`
}

// AttachmentCheck lists the media types that satisfy an attachment check.
type AttachmentCheck struct {
	Types []string `json:"types" yaml:"types"`
}

var mediaTypePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9!#$&^_.+-]*/([a-z0-9][a-z0-9!#$&^_.+-]*|\*)$`)

// Matches reports whether a stored media type, ignoring parameters and case,
// is one of the check's types.
func (a AttachmentCheck) Matches(mediaType string) bool {
	mediaType = strings.ToLower(strings.TrimSpace(strings.SplitN(mediaType, ";", 2)[0]))
	for _, t := range a.Types {
		t = strings.ToLower(t)
		if t == mediaType || (strings.HasSuffix(t, "/*") && strings.HasPrefix(mediaType, strings.TrimSuffix(t, "*"))) {
			return true
		}
	}
	return false
}

// Description is the requirement as a sentence for workers and the UI.
func (a AttachmentCheck) Description() string {
	return "an attachment of type " + strings.Join(a.Types, " or ") + " uploaded in this stage"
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
	if name == "backlog" {
		return Stage{Name: "backlog"}, true
	}
	if name == "done" {
		return Stage{Name: "done", Terminal: true}, true
	}
	for _, s := range w.Stages {
		if s.Name == name {
			return s, true
		}
	}
	return Stage{}, false
}

// PreviousStage is the stage whose transition leads into the named stage. The
// backlog is not a stage of the workflow, so the first stage has none.
func (w Workflow) PreviousStage(name string) (Stage, bool) {
	for _, e := range w.Transitions {
		if e.To == name && e.From != "backlog" {
			return w.Stage(e.From)
		}
	}
	return Stage{}, false
}

func (w Workflow) StageDefinition(name string) Stage { s, _ := w.Stage(name); return s }
func (v Verification) empty() bool {
	return len(v.Checks) == 0 && len(v.Gates) == 0 && v.Review == nil && v.Execution == ""
}

// Repository is a parsed HOST/OWNER/NAME.
type Repository struct{ Host, Owner, Name string }

func (r Repository) String() string { return r.Host + "/" + r.Owner + "/" + r.Name }

var repositoryPattern = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9.-]*)/([A-Za-z0-9][A-Za-z0-9._-]*)/([A-Za-z0-9._-]+)$`)

// ParseRepository parses HOST/OWNER/NAME.
func ParseRepository(value string) (Repository, error) {
	m := repositoryPattern.FindStringSubmatch(value)
	if m == nil {
		return Repository{}, fmt.Errorf("repository %q must look like HOST/OWNER/NAME, for example github.com/example/project", value)
	}
	return Repository{Host: m[1], Owner: m[2], Name: m[3]}, nil
}

// PaseoProjectKey is the configured Paseo project key, or the key Paseo gives
// a project whose Git remote is the repository.
func (c Config) PaseoProjectKey() string {
	if p := c.Spec.AgentRuntime; p != nil && p.Paseo != nil && strings.TrimSpace(p.Paseo.ProjectKey) != "" {
		return p.Paseo.ProjectKey
	}
	if c.Spec.Repository != "" {
		return "remote:" + c.Spec.Repository
	}
	return ""
}

func (v Verification) Required() bool {
	return len(v.Checks) > 0 || len(v.Gates) > 0 || v.Review != nil
}

func (v Verification) Validate() error {
	if v.Execution != "worker-workspace" && v.Execution != "" {
		return errors.New("execution must be worker-workspace; other execution modes are not implemented")
	}
	if len(v.Checks) > 16 || len(v.Gates) > 16 {
		return errors.New("a transition may contain at most 16 checks and 16 gates")
	}
	var total time.Duration
	names := map[string]bool{}
	for _, c := range v.Checks {
		if !namePattern.MatchString(c.Name) || names[c.Name] {
			return fmt.Errorf("invalid or duplicate check name %q", c.Name)
		}
		names[c.Name] = true
		if c.Kind == "attachment" {
			if c.Command != nil {
				return fmt.Errorf("check %q: command is not allowed on an attachment check", c.Name)
			}
			if c.Attachment == nil {
				return fmt.Errorf("check %q: attachment.types is required", c.Name)
			}
			if n := len(c.Attachment.Types); n < 1 || n > 8 {
				return fmt.Errorf("check %q: attachment.types needs between 1 and 8 media types", c.Name)
			}
			for _, t := range c.Attachment.Types {
				if !mediaTypePattern.MatchString(strings.ToLower(t)) {
					return fmt.Errorf("check %q: invalid media type %q; use type/subtype or type/*", c.Name, t)
				}
			}
			continue
		}
		if c.Kind != "command" || c.Command == nil {
			return fmt.Errorf("check %q: supported check kinds are command and attachment", c.Name)
		}
		if c.Attachment != nil {
			return fmt.Errorf("check %q: attachment is not allowed on a command check", c.Name)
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
		d, err := c.Command.Duration()
		if err != nil {
			return fmt.Errorf("check %q: %w", c.Name, err)
		}
		total += d
	}
	if total > MaxTotalVerificationDuration {
		return fmt.Errorf("check timeouts add up to %s; a transition's checks may add up to at most %s", total, MaxTotalVerificationDuration)
	}
	if r := v.Review; r != nil {
		if v.Execution != "worker-workspace" {
			return errors.New("review requires execution worker-workspace")
		}
		if r.MaxRounds < 0 || r.MaxRounds > MaxReviewRounds {
			return fmt.Errorf("review.maxRounds must be between 1 and %d", MaxReviewRounds)
		}
		if len(r.Reviewers) != 1 {
			return errors.New("review.reviewers must contain exactly one reviewer")
		}
		for _, rv := range r.Reviewers {
			if !namePattern.MatchString(rv.Name) || strings.TrimSpace(rv.Agent) == "" {
				return fmt.Errorf("invalid reviewer %q: a name and an agent are required", rv.Name)
			}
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

// Normalized derives the implicit backlog and sequential stage routes.
func (c Config) Normalized() Config {
	workflows := make(map[string]Workflow, len(c.Spec.Workflows))
	for name, w := range c.Spec.Workflows {
		w.Stages = append([]Stage(nil), w.Stages...)
		w.InitialStage = "backlog"
		w.StartStage = ""
		w.Transitions = nil
		if len(w.Stages) > 0 {
			w.StartStage = w.Stages[0].Name
			w.Transitions = append(w.Transitions, Transition{From: "backlog", To: w.StartStage})
			for i, stage := range w.Stages {
				next := "done"
				if i+1 < len(w.Stages) {
					next = w.Stages[i+1].Name
				}
				w.Transitions = append(w.Transitions, Transition{From: stage.Name, To: next, Verification: stage.Verification})
			}
		}
		workflows[name] = w
	}
	c.Spec.Workflows = workflows
	if rt := c.Spec.AgentRuntime; rt != nil && rt.Type == "paseo" {
		copied := Paseo{}
		if rt.Paseo != nil {
			copied = *rt.Paseo
		}
		if strings.TrimSpace(copied.ProjectKey) == "" && c.Spec.Repository != "" {
			copied.ProjectKey = "remote:" + c.Spec.Repository
		}
		runtime := *rt
		runtime.Paseo = &copied
		c.Spec.AgentRuntime = &runtime
	}
	return c
}

func (c Config) Validate() error {
	if c.APIVersion != "agency/v1" || c.Kind != "Project" {
		return errors.New("expected apiVersion agency/v1 and kind Project")
	}
	if !namePattern.MatchString(c.Metadata.Project) {
		return errors.New("metadata.project must be a name containing letters, digits, underscores or hyphens, starting with a letter or digit")
	}
	if len(c.Spec.Workflows) == 0 {
		return errors.New("spec.workflows must contain at least one workflow")
	}
	if c.Spec.Repository == "" {
		return errors.New("spec.repository is required: name the project's repository as HOST/OWNER/NAME, for example github.com/example/project")
	}
	repository, err := ParseRepository(c.Spec.Repository)
	if err != nil {
		return fmt.Errorf("spec.repository: %w", err)
	}
	if runtime := c.Spec.AgentRuntime; runtime != nil {
		if runtime.Type != "paseo" || c.PaseoProjectKey() == "" {
			return errors.New("agentRuntime requires type paseo")
		}
	}
	agents := map[string]bool{}
	for _, a := range c.Spec.Agents {
		if !namePattern.MatchString(a.Name) || agents[a.Name] {
			return fmt.Errorf("invalid or duplicate agent name %q", a.Name)
		}
		agents[a.Name] = true
		if a.Provider.Name != "" && strings.TrimSpace(a.Provider.Name) != a.Provider.Name {
			return fmt.Errorf("agent %q: provider name must not have surrounding whitespace", a.Name)
		}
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
	workerAgents := map[string]bool{}
	for _, w := range c.Spec.Workflows {
		for _, def := range w.Stages {
			workerAgents[def.Agent] = true
			if r := def.Verification.Review; r != nil {
				for _, rv := range r.Reviewers {
					workerAgents[rv.Agent] = true
				}
			}
		}
	}
	if lead := c.Spec.Lead; lead != nil {
		switch {
		case !agents[lead.Agent]:
			return fmt.Errorf("spec.lead.agent %q must name an agent in spec.agents", lead.Agent)
		case workerAgents[lead.Agent]:
			return fmt.Errorf("spec.lead.agent %q is used by a stage or reviewer; the lead needs its own agent definition", lead.Agent)
		case c.Spec.AgentRuntime == nil || c.Spec.AgentRuntime.Type != "paseo":
			return errors.New("spec.lead requires a paseo agentRuntime")
		}
	}
	if c.RetroEnabled() && (c.Spec.AgentRuntime == nil || c.Spec.AgentRuntime.Type != "paseo") {
		return errors.New("spec.retro requires a paseo agentRuntime")
	}
	if c.RetroNotifyLead() && c.Spec.Lead == nil {
		return errors.New("spec.retro.notifyLead requires spec.lead")
	}
	for name, w := range c.Spec.Workflows {
		if !namePattern.MatchString(name) {
			return fmt.Errorf("invalid workflow name %q", name)
		}
		if len(w.Stages) == 0 {
			return fmt.Errorf("workflow %q: stages must contain at least one working stage", name)
		}
		stageNames := map[string]bool{}
		pullRequestStages := 0
		for _, def := range w.Stages {
			stage := def.Name
			if stage == "backlog" || stage == "done" {
				return fmt.Errorf("workflow %q: stage %q is reserved", name, stage)
			}
			if err := def.Verification.Validate(); err != nil {
				return fmt.Errorf("workflow %q, stage %s: %w", name, stage, err)
			}
			if stageNames[stage] {
				return fmt.Errorf("workflow %q: duplicate stage %q", name, stage)
			}
			stageNames[stage] = true
			if def.Agent != "" && !agents[def.Agent] {
				return fmt.Errorf("workflow %q: stage %q references unknown agent %q", name, stage, def.Agent)
			}
			if r := def.Verification.Review; r != nil {
				if def.Agent == "" {
					return fmt.Errorf("workflow %q: stage %q requires an agent to use review", name, stage)
				}
				for _, rv := range r.Reviewers {
					if !agents[rv.Agent] {
						return fmt.Errorf("workflow %q: stage %q reviewer %q references unknown agent %q", name, stage, rv.Name, rv.Agent)
					}
					if rv.Agent == def.Agent {
						return fmt.Errorf("workflow %q: stage %q reviewer %q must differ from the stage agent %q", name, stage, rv.Name, def.Agent)
					}
				}
			}

			if pr := def.PullRequest; pr != nil {
				pullRequestStages++
				switch {
				case pullRequestStages > 1:
					return fmt.Errorf("workflow %q: at most one stage may have a pullRequest block", name)
				case def.Agent == "":
					return fmt.Errorf("workflow %q: stage %q requires an agent to use pullRequest", name, stage)
				case c.Spec.AgentRuntime == nil || c.Spec.AgentRuntime.Type != "paseo":
					return fmt.Errorf("workflow %q: stage %q uses pullRequest, which requires a paseo agentRuntime", name, stage)
				case repository.Host != "github.com":
					return fmt.Errorf("workflow %q: stage %q uses pullRequest, which requires a github.com repository (spec.repository is %q)", name, stage, c.Spec.Repository)
				case !def.Verification.empty():
					return fmt.Errorf("workflow %q: stage %q may not combine pullRequest with verification", name, stage)
				case pr.MaxRounds < 0 || pr.MaxRounds > MaxPullRequestRounds:
					return fmt.Errorf("workflow %q: stage %q pullRequest.maxRounds must be between 1 and %d", name, stage, MaxPullRequestRounds)
				}
			}

			if !namePattern.MatchString(stage) {
				return fmt.Errorf("workflow %q: invalid stage name %q", name, stage)
			}
		}
	}
	return nil
}
