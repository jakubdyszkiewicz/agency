package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// BatchSize is how many pull requests one GraphQL request observes.
const BatchSize = 20

const (
	pageSize    = 50
	maxPages    = 20
	maxBodySize = 1000
)

// Runner runs gh with arguments and a controlled environment.
type Runner func(ctx context.Context, args []string, env []string) (stdout, stderr []byte, err error)

// GH reads GitHub with the gh CLI. The token is passed to gh as GH_TOKEN; the
// host's own gh login is never used.
type GH struct {
	Token     string
	TokenFile string
	Command   string
	Timeout   time.Duration
	Run       Runner

	requests atomic.Int64
}

// NewGH returns a PullRequestHost that runs gh with the token.
func NewGH(token string) *GH {
	return &GH{Token: token, Command: "gh", Timeout: 60 * time.Second}
}

var _ PullRequestHost = (*GH)(nil)

// Environment is the complete environment of every gh command.
func (g *GH) environment(token string) []string {
	home := os.Getenv("HOME")
	if home == "" {
		home = os.TempDir()
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GH_TOKEN=" + token, "GH_HOST=github.com",
		"GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "GH_NO_EXTENSION_UPDATE_NOTIFIER=1", "NO_COLOR=1", "CLICOLOR=0"}
	if lang := os.Getenv("LANG"); lang != "" {
		env = append(env, "LANG="+lang)
	}
	return env
}

func (g *GH) run(ctx context.Context, args ...string) ([]byte, []byte, error) {
	token := g.Token
	if g.TokenFile != "" {
		data, err := os.ReadFile(g.TokenFile)
		if err != nil {
			return nil, nil, fmt.Errorf("read AGENCY_SERVER_GITHUB_TOKEN_FILE: %w", err)
		}
		token = strings.TrimSpace(string(data))
	}
	if token == "" {
		return nil, nil, errors.New("AGENCY_SERVER_GITHUB_TOKEN or AGENCY_SERVER_GITHUB_TOKEN_FILE must provide a token so Agency can read GitHub")
	}
	timeout := g.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	g.requests.Add(1)
	if g.Run != nil {
		return g.Run(ctx, args, g.environment(token))
	}
	command := g.Command
	if command == "" {
		command = "gh"
	}
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Env = g.environment(token)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("%w (%v)", err, ctx.Err())
	}
	var missing *exec.Error
	if errors.As(err, &missing) {
		err = fmt.Errorf("the gh CLI is not installed on the Agency server: %w", err)
	}
	return stdout.Bytes(), stderr.Bytes(), err
}

type graphQLError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Path    []any  `json:"path"`
}

type graphQLResponse struct {
	Data   map[string]json.RawMessage `json:"data"`
	Errors []graphQLError             `json:"errors"`
}

// query runs one GraphQL query. Partial data is returned together with its
// errors; a request without data is an error.
func (g *GH) query(ctx context.Context, query string) (graphQLResponse, error) {
	stdout, stderr, runErr := g.run(ctx, "api", "graphql", "-f", "query="+query)
	var response graphQLResponse
	parsed := json.Unmarshal(stdout, &response) == nil && response.Data != nil
	if parsed && runErr != nil {
		// gh exits non-zero when the response has errors, even with data.
		return response, nil
	}
	if runErr == nil && parsed {
		return response, nil
	}
	return response, g.failure(ctx, runErr, stdout, stderr, response)
}

func (g *GH) failure(ctx context.Context, runErr error, stdout, stderr []byte, response graphQLResponse) error {
	message := strings.TrimSpace(string(stderr))
	if message == "" && len(response.Errors) > 0 {
		message = response.Errors[0].Message
	}
	if message == "" {
		var plain struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(stdout, &plain) == nil {
			message = plain.Message
		}
	}
	if message == "" && runErr != nil {
		message = runErr.Error()
	}
	if message == "" {
		// Say how the output was unreadable: a truncated response, for one,
		// fails with "unexpected end of JSON input" at its length.
		var anything any
		if err := json.Unmarshal(stdout, &anything); err != nil {
			message = fmt.Sprintf("unreadable response from GitHub (%d bytes: %v)", len(stdout), err)
		} else {
			message = fmt.Sprintf("unreadable response from GitHub (%d bytes without data)", len(stdout))
		}
	}
	message = strings.TrimPrefix(strings.SplitN(message, "\n", 2)[0], "gh: ")
	if isRateLimit(message) {
		return &RateLimitError{Message: "gh: " + message, Reset: g.rateLimitReset(ctx)}
	}
	return errors.New("gh: " + message)
}

func isRateLimit(message string) bool {
	m := strings.ToLower(message)
	return strings.Contains(m, "rate limit") || strings.Contains(m, "rate_limited") || strings.Contains(m, "secondary rate")
}

// rateLimitReset asks the REST rate limit endpoint, which GitHub does not
// count, when the GraphQL limit resets. It returns zero when unknown.
func (g *GH) rateLimitReset(ctx context.Context) time.Time {
	stdout, _, err := g.run(ctx, "api", "rate_limit")
	if err != nil {
		return time.Time{}
	}
	var limits struct {
		Resources struct {
			GraphQL struct {
				Reset int64 `json:"reset"`
			} `json:"graphql"`
		} `json:"resources"`
	}
	if json.Unmarshal(stdout, &limits) != nil || limits.Resources.GraphQL.Reset == 0 {
		return time.Time{}
	}
	return time.Unix(limits.Resources.GraphQL.Reset, 0).UTC()
}

func quote(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

const actor = `author { __typename login }`

const checkNodes = `__typename ... on CheckRun { name status conclusion detailsUrl checkSuite { workflowRun { databaseId } } } ... on StatusContext { context state targetUrl }`
const threadComments = `pageInfo { hasNextPage endCursor } nodes { id databaseId ` + actor + ` body url createdAt }`
const threadNodes = `id isResolved isOutdated path line comments(first: 30) { ` + threadComments + ` }`
const commentNodes = `id ` + actor + ` body url createdAt`
const reviewNodes = `id ` + actor + ` body url submittedAt state`

const watchFragment = `fragment Watch on PullRequest {
  id number url state merged mergedAt isDraft ` + actor + `
  mergedBy { login } mergeCommit { oid }
  headRefName headRefOid baseRefName isCrossRepository
  mergeable mergeStateStatus reviewDecision
  reviewRequests(first: 20) { nodes { requestedReviewer { __typename ... on User { login } ... on Team { slug } } } }
  commits(last: 1) { nodes { commit { oid statusCheckRollup { contexts(first: 100) { pageInfo { hasNextPage endCursor } nodes { ` + checkNodes + ` } } } } } }
  reviewThreads(first: ` + "50" + `) { pageInfo { hasNextPage endCursor } nodes { ` + threadNodes + ` } }
  comments(first: ` + "50" + `) { pageInfo { hasNextPage endCursor } nodes { ` + commentNodes + ` } }
  reviews(first: ` + "50" + `) { pageInfo { hasNextPage endCursor } nodes { ` + reviewNodes + ` } }
}`

type pageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

type actorNode struct {
	Typename string `json:"__typename"`
	Login    string `json:"login"`
}

type commentNode struct {
	ID          string     `json:"id"`
	DatabaseID  int64      `json:"databaseId"`
	Author      *actorNode `json:"author"`
	Body        string     `json:"body"`
	URL         string     `json:"url"`
	CreatedAt   time.Time  `json:"createdAt"`
	SubmittedAt *time.Time `json:"submittedAt"`
	State       string     `json:"state"`
}

type commentConn struct {
	PageInfo pageInfo      `json:"pageInfo"`
	Nodes    []commentNode `json:"nodes"`
}

type threadNode struct {
	ID         string      `json:"id"`
	IsResolved bool        `json:"isResolved"`
	IsOutdated bool        `json:"isOutdated"`
	Path       string      `json:"path"`
	Line       *int        `json:"line"`
	Comments   commentConn `json:"comments"`
}

type checkNode struct {
	Typename   string `json:"__typename"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	DetailsURL string `json:"detailsUrl"`
	CheckSuite *struct {
		WorkflowRun *struct {
			DatabaseID int64 `json:"databaseId"`
		} `json:"workflowRun"`
	} `json:"checkSuite"`
	Context   string `json:"context"`
	State     string `json:"state"`
	TargetURL string `json:"targetUrl"`
}

type checkConn struct {
	PageInfo pageInfo    `json:"pageInfo"`
	Nodes    []checkNode `json:"nodes"`
}

type pullRequestNode struct {
	ID          string     `json:"id"`
	Number      int        `json:"number"`
	URL         string     `json:"url"`
	State       string     `json:"state"`
	Merged      bool       `json:"merged"`
	MergedAt    *time.Time `json:"mergedAt"`
	IsDraft     bool       `json:"isDraft"`
	Author      *actorNode `json:"author"`
	MergedBy    *actorNode `json:"mergedBy"`
	MergeCommit *struct {
		OID string `json:"oid"`
	} `json:"mergeCommit"`
	HeadRefName       string `json:"headRefName"`
	HeadRefOid        string `json:"headRefOid"`
	BaseRefName       string `json:"baseRefName"`
	IsCrossRepository bool   `json:"isCrossRepository"`
	Mergeable         string `json:"mergeable"`
	MergeStateStatus  string `json:"mergeStateStatus"`
	ReviewDecision    string `json:"reviewDecision"`
	ReviewRequests    struct {
		Nodes []struct {
			RequestedReviewer *struct {
				Typename string `json:"__typename"`
				Login    string `json:"login"`
				Slug     string `json:"slug"`
			} `json:"requestedReviewer"`
		} `json:"nodes"`
	} `json:"reviewRequests"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				OID               string `json:"oid"`
				StatusCheckRollup *struct {
					Contexts checkConn `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
	ReviewThreads struct {
		PageInfo pageInfo     `json:"pageInfo"`
		Nodes    []threadNode `json:"nodes"`
	} `json:"reviewThreads"`
	Comments commentConn `json:"comments"`
	Reviews  commentConn `json:"reviews"`
	BaseRef  *struct {
		Target *struct {
			OID string `json:"oid"`
		} `json:"target"`
		Compare *struct {
			Status     string `json:"status"`
			AheadBy    int    `json:"aheadBy"`
			BehindBy   int    `json:"behindBy"`
			HeadTarget *struct {
				OID string `json:"oid"`
			} `json:"headTarget"`
		} `json:"compare"`
	} `json:"baseRef"`
}

func login(a *actorNode) (string, string) {
	if a == nil {
		return "ghost", ""
	}
	return a.Login, a.Typename
}

func truncate(body string) string {
	if len(body) <= maxBodySize {
		return body
	}
	cut := maxBodySize
	for cut > 0 && body[cut]&0xC0 == 0x80 {
		cut--
	}
	return body[:cut] + "…"
}

func normalizeCheck(n checkNode) Check {
	switch n.Typename {
	case "StatusContext":
		c := Check{Name: n.Context, URL: n.TargetURL, Status: "in_progress"}
		switch n.State {
		case "SUCCESS":
			c.Status, c.Conclusion = "completed", "success"
		case "FAILURE", "ERROR":
			c.Status, c.Conclusion = "completed", "failure"
		}
		return c
	default:
		c := Check{Name: n.Name, URL: n.DetailsURL, Conclusion: strings.ToLower(n.Conclusion)}
		switch n.Status {
		case "COMPLETED":
			c.Status = "completed"
		case "IN_PROGRESS":
			c.Status = "in_progress"
		default:
			c.Status = "queued"
		}
		if c.Status != "completed" {
			c.Conclusion = ""
		}
		if n.CheckSuite != nil && n.CheckSuite.WorkflowRun != nil && n.CheckSuite.WorkflowRun.DatabaseID != 0 {
			c.RunID = strconv.FormatInt(n.CheckSuite.WorkflowRun.DatabaseID, 10)
		}
		return c
	}
}

func threadComment(n commentNode) ThreadComment {
	author, kind := login(n.Author)
	return ThreadComment{ID: n.ID, DatabaseID: n.DatabaseID, Author: author, AuthorType: kind, Body: truncate(n.Body), URL: n.URL, CreatedAt: n.CreatedAt}
}

// toObservation converts a complete node. Pagination has already been done.
func toObservation(n pullRequestNode, threads []threadNode, checks []checkNode, comments, reviews []commentNode, now time.Time) *Observation {
	author, authorType := login(n.Author)
	o := &Observation{ID: n.ID, Number: n.Number, URL: n.URL, State: n.State, Merged: n.Merged || n.State == "MERGED", MergedAt: n.MergedAt,
		IsDraft: n.IsDraft, Author: author, AuthorType: authorType, HeadBranch: n.HeadRefName, HeadOID: n.HeadRefOid, BaseBranch: n.BaseRefName,
		CrossRepository: n.IsCrossRepository, Mergeable: n.Mergeable, MergeStateStatus: n.MergeStateStatus, ReviewDecision: n.ReviewDecision,
		Checks: []Check{}, Threads: []Thread{}, Comments: []Comment{}, ObservedAt: now}
	if n.MergedBy != nil {
		o.MergedBy = n.MergedBy.Login
	}
	if n.MergeCommit != nil {
		o.MergeCommit = n.MergeCommit.OID
	}
	for _, r := range n.ReviewRequests.Nodes {
		if r.RequestedReviewer == nil {
			continue
		}
		name := r.RequestedReviewer.Login
		if name == "" {
			name = r.RequestedReviewer.Slug
		}
		if name != "" {
			o.ReviewRequests = append(o.ReviewRequests, name)
		}
	}
	if len(n.Commits.Nodes) > 0 {
		o.ChecksHead = n.Commits.Nodes[0].Commit.OID
	}
	if o.ChecksHead == o.HeadOID {
		for _, c := range checks {
			o.Checks = append(o.Checks, normalizeCheck(c))
		}
	}
	for _, t := range threads {
		thread := Thread{ID: t.ID, IsResolved: t.IsResolved, IsOutdated: t.IsOutdated, Path: t.Path, Comments: []ThreadComment{}}
		if t.Line != nil {
			thread.Line = *t.Line
		}
		for _, c := range t.Comments.Nodes {
			thread.Comments = append(thread.Comments, threadComment(c))
		}
		o.Threads = append(o.Threads, thread)
	}
	for _, c := range comments {
		author, kind := login(c.Author)
		o.Comments = append(o.Comments, Comment{ID: c.ID, Kind: "comment", Author: author, AuthorType: kind, Body: truncate(c.Body), URL: c.URL, CreatedAt: c.CreatedAt})
	}
	for _, r := range reviews {
		// Pending reviews are invisible to everyone but their author.
		if r.State == "PENDING" || strings.TrimSpace(r.Body) == "" {
			continue
		}
		author, kind := login(r.Author)
		at := r.CreatedAt
		if r.SubmittedAt != nil {
			at = *r.SubmittedAt
		}
		o.Comments = append(o.Comments, Comment{ID: r.ID, Kind: "review", Author: author, AuthorType: kind, Body: truncate(r.Body), URL: r.URL, CreatedAt: at})
	}
	if b := n.BaseRef; b != nil && b.Target != nil && b.Compare != nil && b.Compare.HeadTarget != nil && b.Compare.HeadTarget.OID == n.HeadRefOid {
		o.Comparison = &Comparison{BaseOID: b.Target.OID, HeadOID: b.Compare.HeadTarget.OID, Status: b.Compare.Status, AheadBy: b.Compare.AheadBy, BehindBy: b.Compare.BehindBy}
	}
	return o
}

// Observe reads the pull requests in batches of BatchSize.
func (g *GH) Observe(ctx context.Context, refs []Ref) []Result {
	results := make([]Result, len(refs))
	for start := 0; start < len(refs); start += BatchSize {
		end := min(start+BatchSize, len(refs))
		g.observeBatch(ctx, refs[start:end], results[start:end])
	}
	return results
}

func (g *GH) observeBatch(ctx context.Context, refs []Ref, results []Result) {
	var b strings.Builder
	b.WriteString("query {\n")
	for i, ref := range refs {
		compare := ""
		if ref.CompareHead != "" {
			compare = " baseRef { target { oid } compare(headRef: " + quote("refs/heads/"+ref.CompareHead) + ") { status aheadBy behindBy headTarget { oid } } }"
		}
		fmt.Fprintf(&b, "  pr%d: repository(owner: %s, name: %s) { pullRequest(number: %d) { ...Watch%s } }\n", i, quote(ref.Owner), quote(ref.Name), ref.Number, compare)
	}
	b.WriteString("  rateLimit { limit cost remaining resetAt }\n}\n" + watchFragment)
	requestsBefore := g.requests.Load()
	response, err := g.query(ctx, b.String())
	defer func() {
		requests := int(g.requests.Load() - requestsBefore)
		var limit *RateLimit
		var raw struct {
			Limit, Cost, Remaining int
			ResetAt                time.Time
		}
		if data := response.Data["rateLimit"]; len(data) > 0 && json.Unmarshal(data, &raw) == nil && raw.Limit > 0 {
			limit = &RateLimit{Limit: raw.Limit, Cost: raw.Cost, Remaining: raw.Remaining, ResetAt: raw.ResetAt}
		}
		for i := range results {
			results[i].Requests, results[i].RateLimit = requests, limit
		}
	}()
	if err != nil {
		for i := range results {
			results[i].Err = err
		}
		return
	}
	now := time.Now().UTC()
	for i, ref := range refs {
		alias := fmt.Sprintf("pr%d", i)
		var wrapper struct {
			PullRequest *pullRequestNode `json:"pullRequest"`
		}
		raw := response.Data[alias]
		if len(raw) == 0 || string(raw) == "null" || json.Unmarshal(raw, &wrapper) != nil || wrapper.PullRequest == nil {
			results[i].Err = aliasError(ref, alias, response.Errors)
			continue
		}
		o, err := g.complete(ctx, *wrapper.PullRequest, now)
		results[i].Observation, results[i].Err = o, err
	}
}

func aliasError(ref Ref, alias string, errs []graphQLError) error {
	for _, e := range errs {
		if len(e.Path) > 0 && fmt.Sprint(e.Path[0]) == alias {
			if isRateLimit(e.Message) || e.Type == "RATE_LIMITED" {
				return &RateLimitError{Message: "gh: " + e.Message}
			}
			return fmt.Errorf("gh: %s: %s", ref, e.Message)
		}
	}
	return fmt.Errorf("gh: %s: pull request not found or not readable with AGENCY_SERVER_GITHUB_TOKEN", ref)
}

// complete follows every connection that did not fit in the first page.
func (g *GH) complete(ctx context.Context, n pullRequestNode, now time.Time) (*Observation, error) {
	var checks []checkNode
	var checkPage pageInfo
	if len(n.Commits.Nodes) > 0 && n.Commits.Nodes[0].Commit.StatusCheckRollup != nil {
		conn := n.Commits.Nodes[0].Commit.StatusCheckRollup.Contexts
		checks, checkPage = conn.Nodes, conn.PageInfo
	}
	more, err := paginate(checkPage, func(after string) ([]checkNode, pageInfo, error) {
		q := fmt.Sprintf(`query { node(id: %s) { ... on PullRequest { commits(last: 1) { nodes { commit { statusCheckRollup { contexts(first: 100, after: %s) { pageInfo { hasNextPage endCursor } nodes { %s } } } } } } } } }`, quote(n.ID), quote(after), checkNodes)
		var data struct {
			Node struct {
				Commits struct {
					Nodes []struct {
						Commit struct {
							StatusCheckRollup *struct {
								Contexts checkConn `json:"contexts"`
							} `json:"statusCheckRollup"`
						} `json:"commit"`
					} `json:"nodes"`
				} `json:"commits"`
			} `json:"node"`
		}
		if err := g.page(ctx, q, &data); err != nil {
			return nil, pageInfo{}, err
		}
		if len(data.Node.Commits.Nodes) == 0 || data.Node.Commits.Nodes[0].Commit.StatusCheckRollup == nil {
			return nil, pageInfo{}, nil
		}
		conn := data.Node.Commits.Nodes[0].Commit.StatusCheckRollup.Contexts
		return conn.Nodes, conn.PageInfo, nil
	})
	if err != nil {
		return nil, err
	}
	checks = append(checks, more...)

	moreThreads, err := paginate(n.ReviewThreads.PageInfo, func(after string) ([]threadNode, pageInfo, error) {
		q := fmt.Sprintf(`query { node(id: %s) { ... on PullRequest { reviewThreads(first: %d, after: %s) { pageInfo { hasNextPage endCursor } nodes { %s } } } } }`, quote(n.ID), pageSize, quote(after), threadNodes)
		var data struct {
			Node struct {
				ReviewThreads struct {
					PageInfo pageInfo     `json:"pageInfo"`
					Nodes    []threadNode `json:"nodes"`
				} `json:"reviewThreads"`
			} `json:"node"`
		}
		if err := g.page(ctx, q, &data); err != nil {
			return nil, pageInfo{}, err
		}
		return data.Node.ReviewThreads.Nodes, data.Node.ReviewThreads.PageInfo, nil
	})
	if err != nil {
		return nil, err
	}
	threads := append(append([]threadNode(nil), n.ReviewThreads.Nodes...), moreThreads...)
	for i := range threads {
		thread := &threads[i]
		rest, err := paginate(thread.Comments.PageInfo, func(after string) ([]commentNode, pageInfo, error) {
			q := fmt.Sprintf(`query { node(id: %s) { ... on PullRequestReviewThread { comments(first: %d, after: %s) { %s } } } }`, quote(thread.ID), pageSize, quote(after), threadComments)
			var data struct {
				Node struct {
					Comments commentConn `json:"comments"`
				} `json:"node"`
			}
			if err := g.page(ctx, q, &data); err != nil {
				return nil, pageInfo{}, err
			}
			return data.Node.Comments.Nodes, data.Node.Comments.PageInfo, nil
		})
		if err != nil {
			return nil, err
		}
		thread.Comments.Nodes = append(thread.Comments.Nodes, rest...)
	}

	connection := func(field, nodes string, first commentConn) ([]commentNode, error) {
		rest, err := paginate(first.PageInfo, func(after string) ([]commentNode, pageInfo, error) {
			q := fmt.Sprintf(`query { node(id: %s) { ... on PullRequest { %s(first: %d, after: %s) { pageInfo { hasNextPage endCursor } nodes { %s } } } } }`, quote(n.ID), field, pageSize, quote(after), nodes)
			var data struct {
				Node map[string]commentConn `json:"node"`
			}
			if err := g.page(ctx, q, &data); err != nil {
				return nil, pageInfo{}, err
			}
			conn := data.Node[field]
			return conn.Nodes, conn.PageInfo, nil
		})
		return append(append([]commentNode(nil), first.Nodes...), rest...), err
	}
	comments, err := connection("comments", commentNodes, n.Comments)
	if err != nil {
		return nil, err
	}
	reviews, err := connection("reviews", reviewNodes, n.Reviews)
	if err != nil {
		return nil, err
	}
	return toObservation(n, threads, checks, comments, reviews, now), nil
}

func (g *GH) page(ctx context.Context, query string, out any) error {
	response, err := g.query(ctx, query)
	if err != nil {
		return err
	}
	// A follow-up page asks for one connection: with an error its nodes are
	// missing, and an observation built without them would look complete.
	if len(response.Errors) > 0 {
		return g.failure(ctx, nil, nil, nil, response)
	}
	data, err := json.Marshal(response.Data)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// paginate fetches the pages after the first, up to maxPages.
func paginate[T any](first pageInfo, fetch func(after string) ([]T, pageInfo, error)) ([]T, error) {
	var all []T
	info := first
	for page := 0; info.HasNextPage && page < maxPages; page++ {
		nodes, next, err := fetch(info.EndCursor)
		if err != nil {
			return nil, err
		}
		all = append(all, nodes...)
		if next.EndCursor == info.EndCursor {
			break
		}
		info = next
	}
	return all, nil
}

// FindPullRequests lists the open and merged pull requests of a head branch.
func (g *GH) FindPullRequests(ctx context.Context, repo Repo, branch string) ([]Found, error) {
	q := fmt.Sprintf(`query { repository(owner: %s, name: %s) { pullRequests(states: [OPEN, MERGED], headRefName: %s, first: 20, orderBy: {field: CREATED_AT, direction: DESC}) { nodes { number url state isDraft `+actor+` headRefName headRefOid baseRefName isCrossRepository } } } }`,
		quote(repo.Owner), quote(repo.Name), quote(branch))
	response, err := g.query(ctx, q)
	if err != nil {
		return nil, err
	}
	var data struct {
		Repository *struct {
			PullRequests struct {
				Nodes []pullRequestNode `json:"nodes"`
			} `json:"pullRequests"`
		} `json:"repository"`
	}
	raw, _ := json.Marshal(response.Data)
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("gh: unreadable response: %w", err)
	}
	if data.Repository == nil {
		message := "repository not found or not readable with AGENCY_SERVER_GITHUB_TOKEN"
		if len(response.Errors) > 0 {
			message = response.Errors[0].Message
		}
		return nil, fmt.Errorf("gh: %s: %s", repo, message)
	}
	var found []Found
	for _, n := range data.Repository.PullRequests.Nodes {
		author, kind := login(n.Author)
		found = append(found, Found{Number: n.Number, URL: n.URL, State: n.State, IsDraft: n.IsDraft, Author: author, AuthorType: kind,
			HeadBranch: n.HeadRefName, HeadOID: n.HeadRefOid, BaseBranch: n.BaseRefName, CrossRepository: n.IsCrossRepository})
	}
	return found, nil
}
