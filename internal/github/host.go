// Package github reads pull requests from GitHub for Agency's pull request
// stage. Access is read only and goes through the PullRequestHost interface so
// that the gh implementation can be replaced.
package github

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Repo names a GitHub repository.
type Repo struct{ Owner, Name string }

func (r Repo) String() string { return r.Owner + "/" + r.Name }

// Ref names one pull request.
type Ref struct {
	Repo
	Number int
	// CompareHead, when set, asks the observation to compare the PR's base
	// branch with this head branch, so that Observation.Comparison tells
	// whether the head contains the base.
	CompareHead string
}

func (r Ref) String() string { return fmt.Sprintf("%s#%d", r.Repo, r.Number) }

// Found is a pull request listed for a head branch.
type Found struct {
	Number          int    `json:"number"`
	URL             string `json:"url"`
	State           string `json:"state"` // OPEN or MERGED
	IsDraft         bool   `json:"is_draft"`
	Author          string `json:"author"`
	AuthorType      string `json:"author_type"`
	HeadBranch      string `json:"head_branch"`
	HeadOID         string `json:"head_oid"`
	BaseBranch      string `json:"base_branch"`
	CrossRepository bool   `json:"cross_repository"`
}

// Check is a check run or commit status on the head commit.
type Check struct {
	Name       string `json:"name"`
	Status     string `json:"status"`               // completed, in_progress or queued
	Conclusion string `json:"conclusion,omitempty"` // success, failure, timed_out, ...
	URL        string `json:"url,omitempty"`
	RunID      string `json:"run_id,omitempty"` // workflow run of a check run
}

// Failed reports whether the check concluded in a way the agent must fix. A
// stale check (GitHub gave up on it) needs a re-run like a failed one.
func (c Check) Failed() bool {
	if c.Status != "completed" {
		return false
	}
	switch c.Conclusion {
	case "failure", "timed_out", "cancelled", "startup_failure", "action_required", "stale":
		return true
	}
	return false
}

// Passed reports whether the check concluded without needing work.
func (c Check) Passed() bool {
	if c.Status != "completed" {
		return false
	}
	switch c.Conclusion {
	case "success", "skipped", "neutral":
		return true
	}
	return false
}

// Pending reports whether the check has not concluded yet.
func (c Check) Pending() bool { return c.Status != "completed" }

// ThreadComment is one comment of a review thread.
type ThreadComment struct {
	ID         string    `json:"id"`
	DatabaseID int64     `json:"database_id,omitempty"`
	Author     string    `json:"author"`
	AuthorType string    `json:"author_type,omitempty"`
	Body       string    `json:"body"`
	URL        string    `json:"url"`
	CreatedAt  time.Time `json:"created_at"`
}

// Thread is a review thread.
type Thread struct {
	ID         string          `json:"id"`
	IsResolved bool            `json:"is_resolved"`
	IsOutdated bool            `json:"is_outdated"`
	Path       string          `json:"path,omitempty"`
	Line       int             `json:"line,omitempty"`
	Comments   []ThreadComment `json:"comments"`
}

// Comment is a conversation comment or the body of a submitted review.
type Comment struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"` // comment or review
	Author     string    `json:"author"`
	AuthorType string    `json:"author_type,omitempty"`
	Body       string    `json:"body"`
	URL        string    `json:"url"`
	CreatedAt  time.Time `json:"created_at"`
}

// Comparison is GitHub's comparison of a PR's base branch with its head branch.
type Comparison struct {
	BaseOID  string `json:"base_oid"`
	HeadOID  string `json:"head_oid"`
	Status   string `json:"status,omitempty"`
	AheadBy  int    `json:"ahead_by"`
	BehindBy int    `json:"behind_by"`
}

// Observation is everything one poll reads about a pull request.
type Observation struct {
	ID               string     `json:"id"`
	Number           int        `json:"number"`
	URL              string     `json:"url"`
	State            string     `json:"state"` // OPEN, CLOSED or MERGED
	Merged           bool       `json:"merged"`
	MergedAt         *time.Time `json:"merged_at,omitempty"`
	MergedBy         string     `json:"merged_by,omitempty"`
	MergeCommit      string     `json:"merge_commit,omitempty"`
	IsDraft          bool       `json:"is_draft"`
	Author           string     `json:"author"`
	AuthorType       string     `json:"author_type,omitempty"`
	HeadBranch       string     `json:"head_branch"`
	HeadOID          string     `json:"head_oid"`
	BaseBranch       string     `json:"base_branch"`
	CrossRepository  bool       `json:"cross_repository,omitempty"`
	Mergeable        string     `json:"mergeable,omitempty"`
	MergeStateStatus string     `json:"merge_state_status,omitempty"`
	ReviewDecision   string     `json:"review_decision,omitempty"`
	ReviewRequests   []string   `json:"review_requests,omitempty"`
	// ChecksHead is the commit the checks belong to. It differs from HeadOID
	// only while GitHub updates the pull request, in which case Checks is empty.
	ChecksHead string `json:"checks_head,omitempty"`
	// Comparison is set only when the observation asked for it and GitHub
	// answered. Absent means unknown.
	Comparison *Comparison `json:"comparison,omitempty"`
	Checks     []Check     `json:"checks"`
	Threads    []Thread    `json:"threads"`
	Comments   []Comment   `json:"comments"`
	ObservedAt time.Time   `json:"observed_at"`
}

// Result is the outcome of observing one pull request.
type Result struct {
	Observation *Observation
	Err         error
	// Requests is how many gh invocations the batch this result came from
	// needed, and RateLimit the limit GitHub reported after the batch; they
	// describe the cost of a poll and are zero when unknown.
	Requests  int
	RateLimit *RateLimit
}

// RateLimit is GitHub's GraphQL rate limit after a batch.
type RateLimit struct {
	Limit, Remaining, Cost int
	ResetAt                time.Time
}

// RateLimitError means GitHub asked Agency to wait until Reset.
type RateLimitError struct {
	Reset   time.Time
	Message string
}

func (e *RateLimitError) Error() string {
	if e.Reset.IsZero() {
		return e.Message
	}
	return fmt.Sprintf("%s (resets at %s)", e.Message, e.Reset.UTC().Format(time.RFC3339))
}

// PullRequestHost is Agency's read-only view of a code host.
type PullRequestHost interface {
	// FindPullRequests lists the open and merged pull requests whose head
	// branch is branch, newest first.
	FindPullRequests(ctx context.Context, repo Repo, branch string) ([]Found, error)
	// Observe reads the pull requests. It returns one result per ref, in order.
	// Batching, pagination and rate limits are the host's business.
	Observe(ctx context.Context, refs []Ref) []Result
}

// ParseRepository splits HOST/OWNER/NAME into the repo of a github.com host.
func ParseRepository(value string) (Repo, error) {
	parts := strings.Split(value, "/")
	if len(parts) != 3 || parts[0] != "github.com" || parts[1] == "" || parts[2] == "" {
		return Repo{}, fmt.Errorf("repository %q is not a github.com/OWNER/NAME repository", value)
	}
	return Repo{Owner: parts[1], Name: parts[2]}, nil
}
