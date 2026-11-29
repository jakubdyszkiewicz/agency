package tickets

import (
	"strings"
	"testing"
	"time"

	"agency/internal/workflow"
)

func TestBaseBranchOfTheDispatchBase(t *testing.T) {
	for ref, want := range map[string]string{
		"main":                     "main",
		"origin/main":              "main",
		"refs/heads/main":          "main",
		"refs/remotes/origin/main": "main",
		"release/1.2":              "release/1.2",
		"origin/release/1.2":       "release/1.2",
		"refs/tags/v1.0":           "",
		"v1.0.0":                   "v1.0.0",
		"0123456789abcdef0123456789abcdef01234567": "",
		"abc1234":     "",
		"HEAD":        "",
		"main~2":      "",
		"main^":       "",
		"@{upstream}": "",
		"":            "",
		"-delete":     "",
	} {
		if got := baseBranchOf(ref); got != want {
			t.Errorf("baseBranchOf(%q) = %q, want %q", ref, got, want)
		}
	}
}

func TestPollBackoffDoublesUpToFifteenMinutes(t *testing.T) {
	interval := time.Minute
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute}
	for i, w := range want {
		if got := pollBackoff(interval, i+1); got != w {
			t.Errorf("failure %d: %s, want %s", i+1, got, w)
		}
	}
}

func TestGuidanceNamesTheBase(t *testing.T) {
	if g := pullRequestGuidance("release/1.2", ""); !strings.Contains(g, "gh pr create --base release/1.2") {
		t.Fatal(g)
	}
	if g := pullRequestGuidance("", ""); !strings.Contains(g, "default branch") || strings.Contains(g, "--base") {
		t.Fatal(g)
	}
}

func TestHandoffMessageReactsToCommentsAndThreads(t *testing.T) {
	w := &prRow{Repository: "github.com/acme/widgets", Number: 7, URL: "u", HeadBranch: "h", BaseBranch: "main"}
	items := []PullRequestItem{
		{Label: "T1", Kind: "thread", ReplyTo: "555", Author: "a"},
		{Label: "C1", Kind: "comment", externalID: "IC_node1", Author: "b"},
		{Label: "K1", Kind: "check"},
	}
	round := &PullRequestRound{Number: 1, Items: []string{"T1", "C1", "K1"}, Conditions: []string{"behind"}}
	msg := pullRequestHandoffMessage(HandoffJob{AgentHandoff: AgentHandoff{Purpose: "pull_request"}}, Ticket{ID: 1}, w, round, items, 20, workflowVerificationNone(), "")
	for _, want := range []string{
		"gh api -X POST repos/acme/widgets/pulls/comments/555/reactions -f content=eyes",
		`subjectId: "IC_node1", content: EYES`,
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("missing %q in:\n%s", want, msg)
		}
	}
	if strings.Index(msg, "react with 👀") > strings.Index(msg, "Conditions to fix first") {
		t.Error("reaction step must come before conditions")
	}
	if strings.Count(msg, "content=eyes")+strings.Count(msg, "content: EYES") != 2 {
		t.Error("expected exactly one reaction per comment and thread")
	}
}

func TestHandoffMessageHasNoReactionForChecksOnly(t *testing.T) {
	w := &prRow{Repository: "github.com/acme/widgets", Number: 7}
	items := []PullRequestItem{{Label: "K1", Kind: "check"}}
	round := &PullRequestRound{Number: 1, Items: []string{"K1"}, Conditions: []string{"behind"}}
	msg := pullRequestHandoffMessage(HandoffJob{AgentHandoff: AgentHandoff{Purpose: "pull_request"}}, Ticket{ID: 1}, w, round, items, 20, workflowVerificationNone(), "")
	if strings.Contains(msg, "👀") || strings.Contains(msg, "reactions") {
		t.Errorf("unexpected reaction step:\n%s", msg)
	}
}

func workflowVerificationNone() workflow.Verification { return workflow.Verification{} }
