package apimapping

import (
	"agency/internal/agentstate"
	"agency/internal/api"
	"agency/internal/github"
	"agency/internal/tickets"
	"agency/internal/verification"
	"agency/internal/workflow"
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
	return api.Config{ApiVersion: c.APIVersion, Kind: c.Kind, Metadata: api.Metadata{Project: c.Metadata.Project}, Spec: api.Spec{Repository: c.Spec.Repository, AgentRuntime: mapPtr(c.Spec.AgentRuntime, toRuntime), Agents: optSlice(MapSlice(c.Spec.Agents, toAgentDefinition)), Lead: mapPtr(c.Spec.Lead, func(l workflow.Lead) api.LeadConfig { return api.LeadConfig{Agent: l.Agent, Prompt: Opt(l.Prompt)} }), Retro: mapPtr(c.Spec.Retro, func(r workflow.Retro) api.RetroConfig {
		return api.RetroConfig{Enabled: Opt(r.Enabled), Prompt: Opt(r.Prompt), NotifyLead: Opt(r.NotifyLead)}
	}), Workflows: mapWorkflows(c.Spec.Workflows)}}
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
		return api.Paseo{ProjectKey: Opt(p.ProjectKey), Host: Opt(p.Host)}
	})}
}
func toWorkflow(v workflow.Workflow) api.Workflow {
	return api.Workflow{Stages: MapSlice(v.Stages, func(s workflow.Stage) api.Stage {
		return api.Stage{Name: s.Name, Agent: Opt(s.Agent), Prompt: Opt(s.Prompt), Verification: mapPtr(&s.Verification, toVerification), PullRequest: mapPtr(s.PullRequest, func(p workflow.PullRequest) api.PullRequestConfig {
			return api.PullRequestConfig{MaxRounds: Opt(p.MaxRounds), RequireUpToDate: Opt(p.RequireUpToDate)}
		})}
	})}
}
func toAgentDefinition(a workflow.AgentDefinition) api.AgentDefinition {
	return api.AgentDefinition{Name: a.Name, Prompt: Opt(a.Prompt), Provider: api.Provider{Kind: api.ProviderKind(a.Provider.Kind), Name: Opt(a.Provider.Name), Opencode: mapPtr(a.Provider.Opencode, toProviderSettings), Mock: mapPtr(a.Provider.Mock, toProviderSettings), Codex: mapPtr(a.Provider.Codex, toProviderSettings), Claude: mapPtr(a.Provider.Claude, toProviderSettings)}}
}
func toProviderSettings(p workflow.ProviderSettings) api.ProviderSettings {
	return api.ProviderSettings{Model: Opt(p.Model), Thinking: Opt(p.Thinking), Mode: Opt(p.Mode)}
}
func fromAgentDefinition(a api.AgentDefinition) workflow.AgentDefinition {
	return workflow.AgentDefinition{Name: a.Name, Prompt: value(a.Prompt), Provider: workflow.Provider{Kind: string(a.Provider.Kind), Name: value(a.Provider.Name), Opencode: mapPtr(a.Provider.Opencode, fromProviderSettings), Mock: mapPtr(a.Provider.Mock, fromProviderSettings), Codex: mapPtr(a.Provider.Codex, fromProviderSettings), Claude: mapPtr(a.Provider.Claude, fromProviderSettings)}}
}
func fromProviderSettings(p api.ProviderSettings) workflow.ProviderSettings {
	return workflow.ProviderSettings{Model: value(p.Model), Thinking: value(p.Thinking), Mode: value(p.Mode)}
}

func toReviewConfig(r workflow.Review) api.ReviewConfig {
	return api.ReviewConfig{MaxRounds: Opt(r.MaxRounds), Reviewers: MapSlice(r.Reviewers, func(x workflow.Reviewer) api.Reviewer {
		return api.Reviewer{Name: x.Name, Agent: x.Agent, Prompt: Opt(x.Prompt)}
	})}
}
func fromReviewConfig(r api.ReviewConfig) workflow.Review {
	return workflow.Review{MaxRounds: value(r.MaxRounds), Reviewers: MapSlice(r.Reviewers, func(x api.Reviewer) workflow.Reviewer {
		return workflow.Reviewer{Name: x.Name, Agent: x.Agent, Prompt: value(x.Prompt)}
	})}
}

//nolint:dupl // the mirror of fromVerification, between different types
func toVerification(v workflow.Verification) api.Verification {
	return api.Verification{Review: mapPtr(v.Review, toReviewConfig), Execution: Opt(v.Execution), Gates: optSlice(MapSlice(v.Gates, func(g workflow.Gate) api.Gate { return api.Gate{Name: g.Name} })), Checks: PtrSlice(MapSlice(v.Checks, func(c workflow.Check) api.Check {
		return api.Check{Name: c.Name, Kind: c.Kind, Command: mapPtr(c.Command, func(x workflow.Command) api.Command {
			return api.Command{Run: x.Run, WorkingDirectory: Opt(x.WorkingDirectory), Timeout: Opt(x.Timeout)}
		}), Attachment: mapPtr(c.Attachment, func(x workflow.AttachmentCheck) api.AttachmentCheck {
			return api.AttachmentCheck{Types: x.Types}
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
	return workflow.Config{APIVersion: c.ApiVersion, Kind: c.Kind, Metadata: workflow.Metadata{Project: c.Metadata.Project}, Spec: workflow.Spec{Repository: c.Spec.Repository, AgentRuntime: mapPtr(c.Spec.AgentRuntime, fromRuntime), Agents: MapSlice(value(c.Spec.Agents), fromAgentDefinition), Lead: mapPtr(c.Spec.Lead, func(l api.LeadConfig) workflow.Lead { return workflow.Lead{Agent: l.Agent, Prompt: value(l.Prompt)} }), Retro: mapPtr(c.Spec.Retro, func(r api.RetroConfig) workflow.Retro {
		return workflow.Retro{Enabled: value(r.Enabled), Prompt: value(r.Prompt), NotifyLead: value(r.NotifyLead)}
	}), Workflows: workflows}}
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
		return workflow.Paseo{ProjectKey: value(p.ProjectKey), Host: value(p.Host)}
	})}
}
func fromWorkflow(v api.Workflow) workflow.Workflow {
	return workflow.Workflow{Stages: MapSlice(v.Stages, func(s api.Stage) workflow.Stage {
		return workflow.Stage{Name: s.Name, Agent: value(s.Agent), Prompt: value(s.Prompt), Verification: fromVerification(value(s.Verification)), PullRequest: mapPtr(s.PullRequest, func(p api.PullRequestConfig) workflow.PullRequest {
			return workflow.PullRequest{MaxRounds: value(p.MaxRounds), RequireUpToDate: value(p.RequireUpToDate)}
		})}
	})}
}

//nolint:dupl // the mirror of toVerification, between different types
func fromVerification(v api.Verification) workflow.Verification {
	return workflow.Verification{Review: mapPtr(v.Review, fromReviewConfig), Execution: value(v.Execution), Gates: MapSlice(value(v.Gates), func(g api.Gate) workflow.Gate { return workflow.Gate{Name: g.Name} }), Checks: MapSlice(value(v.Checks), func(c api.Check) workflow.Check {
		return workflow.Check{Name: c.Name, Kind: c.Kind, Command: mapPtr(c.Command, func(x api.Command) workflow.Command {
			return workflow.Command{Run: x.Run, WorkingDirectory: value(x.WorkingDirectory), Timeout: value(x.Timeout)}
		}), Attachment: mapPtr(c.Attachment, func(x api.AttachmentCheck) workflow.AttachmentCheck {
			return workflow.AttachmentCheck{Types: x.Types}
		})}
	})}
}
func toAgent(v tickets.Agent) api.Agent {
	return api.Agent{Name: Opt(v.Name), Runtime: v.Runtime, HostId: v.HostID, WorkspaceId: Opt(v.WorkspaceID), AgentId: v.AgentID, ClaimedAt: v.ClaimedAt}
}
func ToGate(v tickets.HumanGate) api.HumanGate {
	return api.HumanGate{Id: v.ID, TicketId: v.TicketID, Stage: v.Stage, To: v.To, Name: v.Name, AttemptId: v.AttemptID, Status: v.Status, CreatedAt: v.CreatedAt, AcceptedAt: v.AcceptedAt, Wakeup: mapPtr(v.Wakeup, func(w tickets.Wakeup) api.Wakeup {
		return api.Wakeup{Status: w.Status, Attempts: int64(w.Attempts), Error: Opt(w.Error)}
	})}
}
func toCheck(v verification.CheckResult) api.CheckResult {
	var code *int64
	if v.ExitCode != nil {
		n := int64(*v.ExitCode)
		code = &n
	}
	return api.CheckResult{Name: v.Name, Kind: v.Kind, Status: v.Status, Command: v.Command, WorkingDirectory: v.Directory, ExitCode: code, Stdout: v.Stdout, Stderr: v.Stderr, StdoutTruncated: Opt(v.StdoutTruncated), StderrTruncated: Opt(v.StderrTruncated), DurationMs: v.DurationMS, Error: Opt(v.Error)}
}
func ToVerificationResult(v tickets.VerificationResult) api.VerificationResult {
	return api.VerificationResult{Id: v.ID, TicketId: v.TicketID, From: v.From, To: v.To, Status: v.Status, Workspace: Opt(v.Workspace), Commit: Opt(v.Commit), WorkflowDigest: v.WorkflowDigest, Definition: toVerification(v.Definition), Gates: optSlice(MapSlice(v.Gates, ToGate)), Review: mapPtr(v.Review, ToReviewSummary), PullRequest: mapPtr(v.PullRequest, ToPullRequestSummary), Actor: Opt(v.Actor), Agent: mapPtr(v.Agent, toAgent), Checks: PtrSlice(MapSlice(v.Checks, toCheck)), Error: Opt(v.Error), ChecksFrom: Opt(v.ChecksFrom), StartedAt: v.StartedAt, FinishedAt: v.FinishedAt}
}
func ToTicket(v tickets.Ticket) api.Ticket {
	return api.Ticket{Agents: optSlice(MapSlice(v.Agents, toAgent)), Handoff: mapPtr(v.Handoff, toHandoff), NextAction: (*api.TicketNextAction)(Opt(v.NextAction)), Id: v.ID, Title: v.Title, Description: v.Description, Project: Opt(v.Project), Workflow: Opt(v.Workflow), Stage: Opt(v.Stage), CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt, Agent: mapPtr(v.Agent, toAgent), ArchivedAt: v.ArchivedAt, Prompt: Opt(v.Prompt), PreviousStage: Opt(v.PreviousStage), NextStages: optSlice(v.NextStages), Terminal: Opt(v.Terminal), Verification: mapPtr(v.Verification, ToVerificationResult), StageVerification: mapPtr(v.StageVerification, toVerification), HumanGates: optSlice(MapSlice(v.HumanGates, ToGate)), Review: mapPtr(v.Review, ToReviewSummary), PullRequest: mapPtr(v.PullRequest, ToPullRequestSummary), Status: api.TicketStatus(v.Status), StatusReason: Opt(v.StatusReason), AgentState: mapPtr(v.AgentState, toAgentState), CreatedBy: Opt(v.CreatedBy), Question: mapPtr(v.Question, ToQuestion), RetroCount: v.RetroCount, RetroPending: v.RetroPending, RetroRequests: optSlice(MapSlice(v.RetroRequests, ToRetroRequest))}
}
func toAgentState(o agentstate.Observation) api.AgentState {
	return api.AgentState{AgentId: o.AgentID, State: api.AgentStateState(o.State), PendingPermissions: optSlice(o.PendingPermissions), Detail: Opt(o.Detail), Since: o.Since, ObservedAt: o.ObservedAt}
}
func ToAttachment(v tickets.Attachment) api.Attachment {
	return api.Attachment{Id: v.ID, TicketId: v.TicketID, Filename: v.Filename, Mime: v.MIME, Size: int64(v.Size), CreatedAt: v.CreatedAt, Stage: Opt(v.Stage), Commit: Opt(v.Commit)}
}

func toHandoff(h tickets.AgentHandoff) api.AgentHandoff {
	return api.AgentHandoff{Id: h.ID, FromAgent: h.FromAgent, ToAgent: h.ToAgent, Stage: h.Stage, Status: h.Status, Attempts: h.Attempts, Error: Opt(h.Error), AgentId: Opt(h.AgentID), Purpose: Opt(h.Purpose), ReviewId: Opt(h.ReviewID), PullRequestId: Opt(h.PullRequestID), Label: Opt(h.Label), Behavior: (*api.AgentHandoffBehavior)(Opt(h.Behavior))}
}

func ToReviewSummary(r tickets.ReviewSummary) api.ReviewSummary {
	return api.ReviewSummary{Id: r.ID, TicketId: r.TicketID, Stage: r.Stage, Status: api.ReviewSummaryStatus(r.Status), Round: r.Round, MaxRounds: r.MaxRounds,
		Turn: (*api.ReviewSummaryTurn)(Opt(r.Turn)), StageAgent: r.StageAgent, Reviewer: r.Reviewer, ReviewerAgent: r.ReviewerAgent, OpenBlockingFindings: r.OpenBlockingFindings, UndecidedSuggestions: r.UndecidedSuggestions, AppliedSuggestions: r.AppliedSuggestions, DeclinedSuggestions: r.DeclinedSuggestions,
		BaseCommit: r.BaseCommit, HeadCommit: r.HeadCommit, ApprovedCommit: Opt(r.ApprovedCommit), DiffRange: Opt(r.DiffRange), CreatedAt: r.CreatedAt, FinishedAt: r.FinishedAt}
}

func ToFinding(f tickets.Finding) api.Finding {
	return api.Finding{Number: f.Number, Reviewer: f.Reviewer, RoundOpened: f.RoundOpened, Severity: api.FindingSeverity(f.Severity), Status: api.FindingStatus(f.Status),
		File: Opt(f.File), Line: Opt(f.Line), Title: f.Title, Body: f.Body, ReopenCount: f.ReopenCount,
		Comments: MapSlice(f.Comments, func(c tickets.FindingComment) api.FindingComment {
			return api.FindingComment{Id: c.ID, Round: c.Round, Actor: c.Actor, Role: api.FindingCommentRole(c.Role), Action: api.FindingCommentAction(c.Action), Commit: Opt(c.Commit), Message: Opt(c.Message), CreatedAt: c.CreatedAt}
		})}
}

func ToReview(r tickets.Review) api.Review {
	return api.Review{Id: r.ID, TicketId: r.TicketID, Stage: r.Stage, Status: api.ReviewStatus(r.Status), Round: r.Round, MaxRounds: r.MaxRounds,
		Turn: (*api.ReviewTurn)(Opt(r.Turn)), StageAgent: r.StageAgent, Reviewer: r.Reviewer, ReviewerAgent: r.ReviewerAgent, OpenBlockingFindings: r.OpenBlockingFindings, UndecidedSuggestions: r.UndecidedSuggestions, AppliedSuggestions: r.AppliedSuggestions, DeclinedSuggestions: r.DeclinedSuggestions,
		BaseCommit: r.BaseCommit, HeadCommit: r.HeadCommit, ApprovedCommit: Opt(r.ApprovedCommit), DiffRange: Opt(r.DiffRange), CreatedAt: r.CreatedAt, FinishedAt: r.FinishedAt,
		Rounds: MapSlice(r.Rounds, func(x tickets.ReviewRound) api.ReviewRound {
			return api.ReviewRound{Number: x.Number, Scope: api.ReviewRoundScope(x.Scope), PrevCommit: x.PrevCommit, HeadCommit: x.HeadCommit, DiffRange: Opt(x.DiffRange), ChangedFiles: x.ChangedFiles, GrantedBy: Opt(x.GrantedBy), SubmittedAt: x.SubmittedAt,
				Verdicts: MapSlice(x.Verdicts, func(v tickets.ReviewVerdict) api.ReviewVerdict {
					return api.ReviewVerdict{Reviewer: v.Reviewer, Agent: v.Agent, Verdict: (*api.ReviewVerdictVerdict)(Opt(v.Verdict)), Summary: Opt(v.Summary), SubmittedAt: v.SubmittedAt}
				})}
		}),
		Findings: MapSlice(r.Findings, ToFinding)}
}

func ToPullRequestItem(i tickets.PullRequestItem) api.PullRequestItem {
	return api.PullRequestItem{Label: i.Label, Kind: api.PullRequestItemKind(i.Kind), Url: i.URL, Author: Opt(i.Author), Path: Opt(i.Path), Line: Opt(i.Line), Excerpt: Opt(i.Excerpt),
		RunId: Opt(i.RunID), ReplyTo: Opt(i.ReplyTo), Status: api.PullRequestItemStatus(i.Status)}
}

func ToPullRequestSummary(p tickets.PullRequestSummary) api.PullRequestSummary {
	return api.PullRequestSummary{Id: p.ID, TicketId: p.TicketID, Stage: p.Stage, StageAgent: Opt(p.StageAgent), Repository: p.Repository, Number: p.Number, Url: p.URL,
		Status: api.PullRequestSummaryStatus(p.Status), AgentLogin: p.AgentLogin, HeadBranch: p.HeadBranch, BaseBranch: p.BaseBranch, Draft: Opt(p.Draft), Round: p.Round,
		MaxRounds: p.MaxRounds, RoundOpen: p.RoundOpen, Ready: p.Ready,
		Checks:     api.PullRequestChecks{Total: p.Checks.Total, Passed: p.Checks.Passed, Failed: p.Checks.Failed, Pending: p.Checks.Pending},
		Conditions: MapSlice(p.Conditions, func(c string) api.PullRequestSummaryConditions { return api.PullRequestSummaryConditions(c) }),
		Items:      MapSlice(p.Items, ToPullRequestItem), OpenItems: Opt(p.OpenItems), ReviewDecision: Opt(p.ReviewDecision), Escalation: Opt(p.Escalation), PollError: Opt(p.PollError),
		ObservedAt: p.ObservedAt, MergeCommit: Opt(p.MergeCommit), MergedAt: p.MergedAt, MergedBy: Opt(p.MergedBy), Warning: Opt(p.Warning), RequireUpToDate: Opt(p.RequireUpToDate), BaseHead: Opt(p.BaseHead), BehindBy: p.BehindBy, CreatedAt: p.CreatedAt, FinishedAt: p.FinishedAt}
}

func ToPullRequest(p tickets.PullRequest) api.PullRequest {
	return api.PullRequest{Summary: ToPullRequestSummary(p.Summary),
		CheckRuns: MapSlice(p.CheckRuns, func(c github.Check) api.PullRequestCheck {
			return api.PullRequestCheck{Name: c.Name, Status: c.Status, Conclusion: Opt(c.Conclusion), Url: Opt(c.URL), RunId: Opt(c.RunID)}
		}),
		Rounds: MapSlice(p.Rounds, func(r tickets.PullRequestRound) api.PullRequestRound {
			return api.PullRequestRound{Number: r.Number, StartHead: r.StartHead, RemoteHead: Opt(r.RemoteHead),
				Conditions: MapSlice(r.Conditions, func(c string) api.PullRequestRoundConditions { return api.PullRequestRoundConditions(c) }), Items: r.Items,
				GrantedBy: Opt(r.GrantedBy), Message: Opt(r.Message), OpenedAt: r.OpenedAt, SubmittedAt: r.SubmittedAt, SubmittedHead: Opt(r.SubmittedHead)}
		}),
		Items: MapSlice(p.Items, ToPullRequestItem)}
}

func ToLeadSession(l tickets.LeadSession) api.LeadSession {
	return api.LeadSession{Id: l.ID, Project: l.Project, AgentName: l.AgentName, Status: api.LeadSessionStatus(l.Status), HostId: l.HostID, WorkspaceId: l.WorkspaceID, AgentId: l.AgentID,
		Error: Opt(l.Error), StartedBy: l.StartedBy, CreatedAt: l.CreatedAt, EndedAt: l.EndedAt, EndedBy: Opt(l.EndedBy)}
}

func ToLeadState(l tickets.LeadState) api.LeadState {
	return api.LeadState{Project: l.Project, Configured: l.Configured, Session: mapPtr(l.Session, ToLeadSession), AgentState: mapPtr(l.AgentState, toAgentState), Recent: optSlice(MapSlice(l.Recent, ToLeadSession))}
}

func ToQuestion(q tickets.Question) api.TicketQuestion {
	return api.TicketQuestion{TicketId: q.TicketID, Project: Opt(q.Project), TicketTitle: Opt(q.TicketTitle), Number: q.Number, Label: q.Label, Stage: q.Stage, AgentName: q.AgentName, Body: q.Body,
		Status: api.TicketQuestionStatus(q.Status), Escalation: Opt(q.Escalation), EscalatedBy: Opt(q.EscalatedBy), Answer: Opt(q.Answer), AnsweredBy: Opt(q.AnsweredBy),
		CancelReason: Opt(q.CancelReason), NeedsAdmin: Opt(q.NeedsAdmin), DeliveryError: Opt(q.DeliveryError), CreatedAt: q.CreatedAt, FinishedAt: q.FinishedAt}
}

func ToMessage(m tickets.Message) api.TicketMessage {
	return api.TicketMessage{TicketId: m.TicketID, Number: m.Number, Label: m.Label, Stage: m.Stage, Sender: m.Sender, Direction: api.TicketMessageDirection(m.Direction), AgentName: Opt(m.AgentName),
		Body: m.Body, Interrupt: m.Interrupt, Status: api.TicketMessageStatus(m.Status), CancelReason: Opt(m.CancelReason), CreatedAt: m.CreatedAt, DeliveredAt: m.DeliveredAt}
}

func ToRetro(r tickets.Retro) api.TicketRetro {
	return api.TicketRetro{TicketId: r.TicketID, Number: r.Number, Label: r.Label, Stage: r.Stage, Author: r.Author, AgentName: Opt(r.AgentName), AgentId: Opt(r.AgentID), Body: r.Body, CreatedAt: r.CreatedAt}
}

func ToProjectRetro(r tickets.ProjectRetro) api.ProjectRetro {
	return api.ProjectRetro{TicketId: r.TicketID, TicketTitle: r.TicketTitle, TicketWorkflow: r.TicketWorkflow, TicketArchived: r.TicketArchived, Number: r.Number, Label: r.Label, Stage: r.Stage, Author: r.Author, AgentName: Opt(r.AgentName), AgentId: Opt(r.AgentID), Body: r.Body, CreatedAt: r.CreatedAt}
}

func ToRetroRequest(r tickets.RetroRequest) api.RetroRequest {
	return api.RetroRequest{Id: r.ID, AgentName: r.AgentName, AgentId: r.AgentID, Status: api.RetroRequestStatus(r.Status), Attempts: r.Attempts, Error: Opt(r.Error), Retros: append([]string{}, r.Retros...), CreatedAt: r.CreatedAt}
}
