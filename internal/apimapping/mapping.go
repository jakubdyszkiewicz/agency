package apimapping

import (
	"awf/internal/api"
	"awf/internal/tickets"
	"awf/internal/verification"
	"awf/internal/workflow"
)

func Opt[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}
func MapSlice[A, B any](in []A, f func(A) B) []B {
	if in == nil {
		return nil
	}
	out := make([]B, len(in))
	for i, v := range in {
		out[i] = f(v)
	}
	return out
}
func PtrSlice[T any](s []T) *[]T {
	if s == nil {
		return nil
	}
	return &s
}
func optSlice[T any](s []T) *[]T {
	if len(s) == 0 {
		return nil
	}
	return &s
}
func mapPtr[A, B any](v *A, f func(A) B) *B {
	if v == nil {
		return nil
	}
	b := f(*v)
	return &b
}
func ToConfig(c workflow.Config) api.Config {
	return api.Config{ApiVersion: c.APIVersion, Kind: c.Kind, Metadata: api.Metadata{Project: c.Metadata.Project}, Spec: api.Spec{AgentRuntime: mapPtr(c.Spec.AgentRuntime, toRuntime), Workflows: mapWorkflows(c.Spec.Workflows)}}
}
func mapWorkflows(m map[string]workflow.Workflow) map[string]api.Workflow {
	if m == nil {
		return nil
	}
	out := make(map[string]api.Workflow, len(m))
	for k, v := range m {
		out[k] = toWorkflow(v)
	}
	return out
}
func toRuntime(v workflow.AgentRuntime) api.AgentRuntime {
	return api.AgentRuntime{Type: v.Type, Paseo: mapPtr(v.Paseo, func(p workflow.Paseo) api.Paseo {
		return api.Paseo{ProjectKey: p.ProjectKey, Provider: Opt(p.Provider), Model: Opt(p.Model), Thinking: Opt(p.Thinking), Mode: Opt(p.Mode), Host: Opt(p.Host)}
	})}
}
func toWorkflow(v workflow.Workflow) api.Workflow {
	var stages map[string]api.Stage
	if v.Stages != nil {
		stages = make(map[string]api.Stage, len(v.Stages))
		for k, s := range v.Stages {
			stages[k] = api.Stage{Prompt: Opt(s.Prompt), Terminal: Opt(s.Terminal)}
		}
	}
	return api.Workflow{InitialStage: v.InitialStage, StartStage: v.StartStage, Stages: stages, Transitions: optSlice(MapSlice(v.Transitions, func(t workflow.Transition) api.Transition {
		return api.Transition{From: t.From, To: t.To, Verification: mapPtr(t.Verification, toVerification)}
	}))}
}
func toVerification(v workflow.Verification) api.Verification {
	return api.Verification{Execution: v.Execution, Checks: PtrSlice(MapSlice(v.Checks, func(c workflow.Check) api.Check {
		return api.Check{Name: c.Name, Kind: c.Kind, Command: mapPtr(c.Command, func(x workflow.Command) api.Command {
			return api.Command{Run: x.Run, WorkingDirectory: Opt(x.WorkingDirectory), Timeout: Opt(x.Timeout)}
		})}
	}))}
}
func FromConfig(c api.Config) workflow.Config {
	var workflows map[string]workflow.Workflow
	if c.Spec.Workflows != nil {
		workflows = make(map[string]workflow.Workflow, len(c.Spec.Workflows))
		for k, v := range c.Spec.Workflows {
			workflows[k] = fromWorkflow(v)
		}
	}
	return workflow.Config{APIVersion: c.ApiVersion, Kind: c.Kind, Metadata: workflow.Metadata{Project: c.Metadata.Project}, Spec: workflow.Spec{AgentRuntime: mapPtr(c.Spec.AgentRuntime, fromRuntime), Workflows: workflows}}
}
func value[T any](v *T) T {
	if v == nil {
		var z T
		return z
	}
	return *v
}
func fromRuntime(v api.AgentRuntime) workflow.AgentRuntime {
	return workflow.AgentRuntime{Type: v.Type, Paseo: mapPtr(v.Paseo, func(p api.Paseo) workflow.Paseo {
		return workflow.Paseo{ProjectKey: p.ProjectKey, Provider: value(p.Provider), Model: value(p.Model), Thinking: value(p.Thinking), Mode: value(p.Mode), Host: value(p.Host)}
	})}
}
func fromWorkflow(v api.Workflow) workflow.Workflow {
	var stages map[string]workflow.Stage
	if v.Stages != nil {
		stages = make(map[string]workflow.Stage, len(v.Stages))
		for k, s := range v.Stages {
			stages[k] = workflow.Stage{Prompt: value(s.Prompt), Terminal: value(s.Terminal)}
		}
	}
	return workflow.Workflow{InitialStage: v.InitialStage, StartStage: v.StartStage, Stages: stages, Transitions: MapSlice(value(v.Transitions), func(t api.Transition) workflow.Transition {
		return workflow.Transition{From: t.From, To: t.To, Verification: mapPtr(t.Verification, fromVerification)}
	})}
}
func fromVerification(v api.Verification) workflow.Verification {
	return workflow.Verification{Execution: v.Execution, Checks: MapSlice(value(v.Checks), func(c api.Check) workflow.Check {
		return workflow.Check{Name: c.Name, Kind: c.Kind, Command: mapPtr(c.Command, func(x api.Command) workflow.Command {
			return workflow.Command{Run: x.Run, WorkingDirectory: value(x.WorkingDirectory), Timeout: value(x.Timeout)}
		})}
	})}
}
func toAgent(v tickets.Agent) api.Agent {
	return api.Agent{Runtime: v.Runtime, HostId: v.HostID, WorkspaceId: Opt(v.WorkspaceID), AgentId: v.AgentID, ClaimedAt: v.ClaimedAt}
}
func ToGate(v tickets.HumanGate) api.HumanGate {
	return api.HumanGate{Id: v.ID, TicketId: v.TicketID, Stage: v.Stage, To: v.To, CheckName: v.CheckName, AttemptId: v.AttemptID, Status: v.Status, CreatedAt: v.CreatedAt, AcceptedAt: v.AcceptedAt, Wakeup: mapPtr(v.Wakeup, func(w tickets.Wakeup) api.Wakeup {
		return api.Wakeup{Status: w.Status, Attempts: int64(w.Attempts), Error: Opt(w.Error)}
	})}
}
func toCheck(v verification.CheckResult) api.CheckResult {
	var code *int64
	if v.ExitCode != nil {
		n := int64(*v.ExitCode)
		code = &n
	}
	return api.CheckResult{Name: v.Name, Kind: v.Kind, Status: v.Status, Command: v.Command, WorkingDirectory: v.Directory, ExitCode: code, Stdout: v.Stdout, Stderr: v.Stderr, StdoutTruncated: Opt(v.StdoutTruncated), StderrTruncated: Opt(v.StderrTruncated), DurationMs: v.DurationMS, Error: Opt(v.Error), ApprovalId: Opt(v.ApprovalID)}
}
func ToVerificationResult(v tickets.VerificationResult) api.VerificationResult {
	return api.VerificationResult{Id: v.ID, TicketId: v.TicketID, From: v.From, To: v.To, Status: v.Status, Workspace: Opt(v.Workspace), Commit: Opt(v.Commit), WorkflowDigest: v.WorkflowDigest, Definition: toVerification(v.Definition), Agent: mapPtr(v.Agent, toAgent), Checks: PtrSlice(MapSlice(v.Checks, toCheck)), Error: Opt(v.Error), StartedAt: v.StartedAt, FinishedAt: v.FinishedAt}
}
func ToTicket(v tickets.Ticket) api.Ticket {
	return api.Ticket{Id: v.ID, Title: v.Title, Description: v.Description, Project: Opt(v.Project), Workflow: Opt(v.Workflow), Stage: Opt(v.Stage), CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt, Agent: mapPtr(v.Agent, toAgent), ArchivedAt: v.ArchivedAt, Prompt: Opt(v.Prompt), PreviousStage: Opt(v.PreviousStage), NextStages: optSlice(v.NextStages), Terminal: Opt(v.Terminal), Verification: mapPtr(v.Verification, ToVerificationResult), HumanGates: optSlice(MapSlice(v.HumanGates, ToGate))}
}
func ToAttachment(v tickets.Attachment) api.Attachment {
	return api.Attachment{Id: v.ID, TicketId: v.TicketID, Filename: v.Filename, Mime: v.MIME, Size: int64(v.Size), CreatedAt: v.CreatedAt, Stage: Opt(v.Stage), Commit: Opt(v.Commit)}
}
