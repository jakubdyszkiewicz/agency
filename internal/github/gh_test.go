package github

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

type fakeRunner struct {
	mu      sync.Mutex
	queries []string
	envs    [][]string
	handle  func(query string) (stdout, stderr string, err error)
}

func (f *fakeRunner) run(_ context.Context, args []string, env []string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	query := ""
	for _, a := range args {
		if strings.HasPrefix(a, "query=") {
			query = strings.TrimPrefix(a, "query=")
		}
	}
	f.queries = append(f.queries, query)
	f.envs = append(f.envs, env)
	stdout, stderr, err := f.handle(query)
	return []byte(stdout), []byte(stderr), err
}

func prJSON(number int, extra string) string {
	return fmt.Sprintf(`{"id":"PR_%d","number":%d,"url":"https://github.com/o/r/pull/%d","state":"OPEN","merged":false,"isDraft":false,
"author":{"__typename":"User","login":"bot"},"headRefName":"feature","headRefOid":"abc","baseRefName":"main","isCrossRepository":false,
"mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","reviewDecision":null,
"reviewRequests":{"nodes":[{"requestedReviewer":{"__typename":"User","login":"alice"}},{"requestedReviewer":{"__typename":"Team","slug":"core"}}]},
"commits":{"nodes":[{"commit":{"oid":"abc","statusCheckRollup":{"contexts":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[
 {"__typename":"CheckRun","name":"unit","status":"COMPLETED","conclusion":"FAILURE","detailsUrl":"https://x/1","checkSuite":{"workflowRun":{"databaseId":99}}},
 {"__typename":"CheckRun","name":"lint","status":"IN_PROGRESS","conclusion":null,"detailsUrl":"https://x/2","checkSuite":{"workflowRun":null}},
 {"__typename":"StatusContext","context":"ci/legacy","state":"ERROR","targetUrl":"https://x/3"}]}}}}]},
"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]},
"comments":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]},
"reviews":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[
 {"id":"R1","author":{"__typename":"User","login":"alice"},"body":"Please look at X","url":"u","submittedAt":"2026-01-02T03:04:05Z","state":"COMMENTED"},
 {"id":"R2","author":{"__typename":"User","login":"carol"},"body":"","url":"u","submittedAt":"2026-01-02T03:04:05Z","state":"APPROVED"}]}%s}`, number, number, number, extra)
}

func TestObserveBatchesAndNormalizes(t *testing.T) {
	f := &fakeRunner{handle: func(q string) (string, string, error) {
		var parts []string
		for i := 0; i < 20; i++ {
			alias := fmt.Sprintf("pr%d:", i)
			if strings.Contains(q, alias) {
				parts = append(parts, fmt.Sprintf(`"pr%d":{"pullRequest":%s}`, i, prJSON(100+i, "")))
			}
		}
		return `{"data":{` + strings.Join(parts, ",") + `}}`, "", nil
	}}
	g := &GH{Token: "secret", Run: f.run}
	var refs []Ref
	for i := 0; i < 45; i++ {
		refs = append(refs, Ref{Repo: Repo{Owner: "o", Name: "r"}, Number: i + 1})
	}
	results := g.Observe(context.Background(), refs)
	if len(f.queries) != 3 {
		t.Fatalf("expected 3 batched requests, got %d", len(f.queries))
	}
	if strings.Count(f.queries[0], "repository(owner:") != 20 || strings.Count(f.queries[2], "repository(owner:") != 5 {
		t.Fatalf("unexpected batch sizes: %d %d", strings.Count(f.queries[0], "repository(owner:"), strings.Count(f.queries[2], "repository(owner:"))
	}
	o := results[0].Observation
	if results[0].Err != nil || o == nil {
		t.Fatalf("result: %+v", results[0])
	}
	if o.Number != 100 || o.Author != "bot" || o.HeadOID != "abc" || o.ReviewDecision != "" || len(o.ReviewRequests) != 2 || o.ReviewRequests[1] != "core" {
		t.Fatalf("observation: %+v", o)
	}
	if len(o.Checks) != 3 || !o.Checks[0].Failed() || o.Checks[0].RunID != "99" || !o.Checks[1].Pending() || !o.Checks[2].Failed() || o.Checks[2].Name != "ci/legacy" {
		t.Fatalf("checks: %+v", o.Checks)
	}
	if len(o.Comments) != 1 || o.Comments[0].Kind != "review" || o.Comments[0].Author != "alice" {
		t.Fatalf("empty review bodies must be dropped: %+v", o.Comments)
	}
	for _, env := range f.envs {
		joined := strings.Join(env, "\n")
		if !strings.Contains(joined, "GH_TOKEN=secret") || strings.Contains(joined, "AGENCY_") {
			t.Fatalf("environment: %v", env)
		}
	}
}

func TestObserveFollowsPagination(t *testing.T) {
	var pages []string
	f := &fakeRunner{handle: func(q string) (string, string, error) {
		switch {
		case strings.Contains(q, "pr0:"):
			extra := `,"reviewThreads":{"pageInfo":{"hasNextPage":true,"endCursor":"T1"},"nodes":[{"id":"TH1","isResolved":false,"isOutdated":false,"path":"a.go","line":7,"comments":{"pageInfo":{"hasNextPage":true,"endCursor":"C1"},"nodes":[{"id":"c1","databaseId":1,"author":{"__typename":"User","login":"alice"},"body":"one","url":"u1","createdAt":"2026-01-01T00:00:00Z"}]}}]}`
			pr := strings.Replace(prJSON(1, ""), `"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]},`, "", 1)
			pr = strings.TrimSuffix(pr, "}") + extra + "}"
			return `{"data":{"pr0":{"pullRequest":` + pr + `}}}`, "", nil
		case strings.Contains(q, "reviewThreads(first: 50, after: \"T1\")"):
			pages = append(pages, "threads")
			return `{"data":{"node":{"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":"T2"},"nodes":[{"id":"TH2","isResolved":true,"isOutdated":true,"path":"b.go","line":null,"comments":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]}}]}}}}`, "", nil
		case strings.Contains(q, `node(id: "TH1")`):
			pages = append(pages, "comments")
			return `{"data":{"node":{"comments":{"pageInfo":{"hasNextPage":false,"endCursor":"C2"},"nodes":[{"id":"c2","databaseId":2,"author":{"__typename":"Bot","login":"app"},"body":"two","url":"u2","createdAt":"2026-01-01T00:01:00Z"}]}}}}`, "", nil
		}
		return "", "unexpected query", errors.New("exit 1")
	}}
	g := &GH{Token: "t", Run: f.run}
	results := g.Observe(context.Background(), []Ref{{Repo: Repo{Owner: "o", Name: "r"}, Number: 1}})
	if results[0].Err != nil {
		t.Fatal(results[0].Err)
	}
	o := results[0].Observation
	if len(o.Threads) != 2 || o.Threads[0].ID != "TH1" || len(o.Threads[0].Comments) != 2 || o.Threads[0].Comments[1].AuthorType != "Bot" || !o.Threads[1].IsResolved || o.Threads[0].Line != 7 {
		t.Fatalf("threads: %+v", o.Threads)
	}
	if strings.Join(pages, ",") != "threads,comments" {
		t.Fatalf("pages: %v", pages)
	}
}

func TestObserveFailsWhenAFollowUpPageHasErrors(t *testing.T) {
	f := &fakeRunner{handle: func(q string) (string, string, error) {
		if strings.Contains(q, "pr0:") {
			extra := `,"reviewThreads":{"pageInfo":{"hasNextPage":true,"endCursor":"T1"},"nodes":[]}`
			pr := strings.Replace(prJSON(1, ""), `"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]},`, "", 1)
			pr = strings.TrimSuffix(pr, "}") + extra + "}"
			return `{"data":{"pr0":{"pullRequest":` + pr + `}}}`, "", nil
		}
		return `{"data":{"node":null},"errors":[{"type":"INTERNAL","path":["node"],"message":"Something went wrong while executing your query."}]}`, "gh: Something went wrong", errors.New("exit status 1")
	}}
	g := &GH{Token: "t", Run: f.run}
	results := g.Observe(context.Background(), []Ref{{Repo: Repo{Owner: "o", Name: "r"}, Number: 1}})
	if results[0].Err == nil || !strings.Contains(results[0].Err.Error(), "Something went wrong") {
		t.Fatalf("an incomplete observation was reported as complete: %+v %v", results[0].Observation, results[0].Err)
	}
}

func TestObserveReportsFailuresPerPullRequestAndPerBatch(t *testing.T) {
	f := &fakeRunner{handle: func(q string) (string, string, error) {
		return `{"data":{"pr0":{"pullRequest":` + prJSON(1, "") + `},"pr1":null},"errors":[{"type":"NOT_FOUND","path":["pr1","pullRequest"],"message":"Could not resolve to a PullRequest with the number of 2."}]}`, "gh: Could not resolve", errors.New("exit status 1")
	}}
	g := &GH{Token: "t", Run: f.run}
	results := g.Observe(context.Background(), []Ref{{Repo: Repo{"o", "r"}, Number: 1}, {Repo: Repo{"o", "r"}, Number: 2}})
	if results[0].Err != nil || results[0].Observation == nil {
		t.Fatalf("first: %+v", results[0])
	}
	if results[1].Err == nil || !strings.Contains(results[1].Err.Error(), "o/r#2") || !strings.Contains(results[1].Err.Error(), "Could not resolve") {
		t.Fatalf("second: %+v", results[1])
	}

	f.handle = func(string) (string, string, error) {
		return `{"message":"Bad credentials"}`, "gh: HTTP 401: Bad credentials\nextra", errors.New("exit status 1")
	}
	results = g.Observe(context.Background(), []Ref{{Repo: Repo{"o", "r"}, Number: 1}, {Repo: Repo{"o", "r"}, Number: 2}})
	for _, r := range results {
		if r.Err == nil || r.Err.Error() != "gh: HTTP 401: Bad credentials" {
			t.Fatalf("batch failure: %+v", r)
		}
	}
}

func TestRateLimitCarriesReset(t *testing.T) {
	f := &fakeRunner{handle: func(q string) (string, string, error) {
		if strings.Contains(q, "graphql") || strings.HasPrefix(q, "query") {
			return "", "gh: API rate limit exceeded for user", errors.New("exit status 1")
		}
		return "", "", errors.New("unexpected")
	}}
	// gh api rate_limit has no query argument; answer it by arguments.
	g := &GH{Token: "t"}
	g.Run = func(ctx context.Context, args []string, env []string) ([]byte, []byte, error) {
		if len(args) >= 2 && args[1] == "rate_limit" {
			return []byte(`{"resources":{"graphql":{"reset":1800000000}}}`), nil, nil
		}
		return f.run(ctx, args, env)
	}
	results := g.Observe(context.Background(), []Ref{{Repo: Repo{"o", "r"}, Number: 1}})
	var limit *RateLimitError
	if !errors.As(results[0].Err, &limit) || limit.Reset.Unix() != 1800000000 {
		t.Fatalf("expected rate limit error with reset: %v", results[0].Err)
	}
}

func TestMissingTokenIsExplained(t *testing.T) {
	g := &GH{}
	results := g.Observe(context.Background(), []Ref{{Repo: Repo{"o", "r"}, Number: 1}})
	if results[0].Err == nil || !strings.Contains(results[0].Err.Error(), "AGENCY_SERVER_GITHUB_TOKEN") {
		t.Fatalf("got %v", results[0].Err)
	}
}

func TestFindPullRequests(t *testing.T) {
	f := &fakeRunner{handle: func(q string) (string, string, error) {
		if !strings.Contains(q, `headRefName: "agency/p-1-ab"`) || !strings.Contains(q, `owner: "o"`) {
			t.Errorf("query: %s", q)
		}
		return `{"data":{"repository":{"pullRequests":{"nodes":[{"number":5,"url":"https://github.com/o/r/pull/5","state":"OPEN","isDraft":true,"author":{"__typename":"User","login":"bot"},"headRefName":"agency/p-1-ab","headRefOid":"abc","baseRefName":"main","isCrossRepository":false}]}}}}`, "", nil
	}}
	g := &GH{Token: "t", Run: f.run}
	found, err := g.FindPullRequests(context.Background(), Repo{Owner: "o", Name: "r"}, "agency/p-1-ab")
	if err != nil || len(found) != 1 || found[0].Number != 5 || found[0].Author != "bot" || !found[0].IsDraft || found[0].BaseBranch != "main" {
		t.Fatalf("found: %+v %v", found, err)
	}
	f.handle = func(string) (string, string, error) {
		return `{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve to a Repository"}]}`, "", errors.New("exit 1")
	}
	if _, err := g.FindPullRequests(context.Background(), Repo{Owner: "o", Name: "r"}, "x"); err == nil || !strings.Contains(err.Error(), "o/r") {
		t.Fatalf("expected repository error, got %v", err)
	}
}

func TestParseRepository(t *testing.T) {
	r, err := ParseRepository("github.com/example/project")
	if err != nil || r.Owner != "example" || r.Name != "project" {
		t.Fatalf("%+v %v", r, err)
	}
	for _, bad := range []string{"gitlab.com/a/b", "github.com/a", "github.com//b", "a/b/c/d"} {
		if _, err := ParseRepository(bad); err == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
}

func TestTokenFileIsReadForEachCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	var tokens []string
	g := &GH{Token: "fallback", TokenFile: path, Run: func(_ context.Context, _ []string, env []string) ([]byte, []byte, error) {
		for _, value := range env {
			if strings.HasPrefix(value, "GH_TOKEN=") {
				tokens = append(tokens, value)
			}
		}
		return nil, nil, nil
	}}
	for _, value := range []string{"first\n", "second\n"} {
		replacement := path + ".new"
		if err := os.WriteFile(replacement, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(replacement, path); err != nil {
			t.Fatal(err)
		}
		if _, _, err := g.run(context.Background(), "api", "user"); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(tokens, []string{"GH_TOKEN=first", "GH_TOKEN=second"}) {
		t.Fatalf("tokens: %v", tokens)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := g.run(context.Background(), "api", "user"); err == nil || !strings.Contains(err.Error(), "AGENCY_SERVER_GITHUB_TOKEN_FILE") {
		t.Fatalf("missing file: %v", err)
	}
	if len(tokens) != 2 {
		t.Fatal("must not fall back to a stale token")
	}
	if err := os.WriteFile(path, []byte("  \n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := g.run(context.Background(), "api", "user"); err == nil {
		t.Fatal("empty token file must fail")
	}
}

func compareJSON(base, headTarget string, behind int) string {
	return fmt.Sprintf(`,"baseRef":{"target":{"oid":%q},"compare":{"status":"DIVERGED","aheadBy":2,"behindBy":%d,"headTarget":{"oid":%q}}}`, base, behind, headTarget)
}

func TestObserveComparesTheBaseOnlyWhenAsked(t *testing.T) {
	f := &fakeRunner{handle: func(q string) (string, string, error) {
		return `{"data":{"pr0":{"pullRequest":` + prJSON(1, compareJSON("base1", "abc", 3)) + `},"pr1":{"pullRequest":` + prJSON(2, "") + `}}}`, "", nil
	}}
	g := &GH{Token: "t", Run: f.run}
	results := g.Observe(context.Background(), []Ref{{Repo: Repo{Owner: "o", Name: "r"}, Number: 1, CompareHead: "agency/ticket-1"}, {Repo: Repo{Owner: "o", Name: "r"}, Number: 2}})
	q := f.queries[0]
	if strings.Count(q, "compare(headRef:") != 1 || !strings.Contains(q, `pullRequest(number: 1) { ...Watch baseRef { target { oid } compare(headRef: "refs/heads/agency/ticket-1") { status aheadBy behindBy headTarget { oid } } } }`) {
		t.Fatalf("query: %s", q)
	}
	if !strings.Contains(q, "pullRequest(number: 2) { ...Watch } }") {
		t.Fatalf("a PR without CompareHead keeps today's query: %s", q)
	}
	c := results[0].Observation.Comparison
	if c == nil || c.BaseOID != "base1" || c.HeadOID != "abc" || c.BehindBy != 3 || c.AheadBy != 2 || c.Status != "DIVERGED" {
		t.Fatalf("comparison: %+v", c)
	}
	if results[1].Err != nil || results[1].Observation.Comparison != nil {
		t.Fatalf("no comparison without CompareHead: %+v", results[1])
	}
}

func TestObserveWithoutCompareHeadSendsTodaysQuery(t *testing.T) {
	f := &fakeRunner{handle: func(q string) (string, string, error) {
		return `{"data":{"pr0":{"pullRequest":` + prJSON(1, "") + `}}}`, "", nil
	}}
	g := &GH{Token: "t", Run: f.run}
	g.Observe(context.Background(), []Ref{{Repo: Repo{Owner: "o", Name: "r"}, Number: 1}})
	want := "query {\n  pr0: repository(owner: \"o\", name: \"r\") { pullRequest(number: 1) { ...Watch } }\n  rateLimit { limit cost remaining resetAt }\n}\n" + watchFragment
	if f.queries[0] != want {
		t.Fatalf("query:\n%s", f.queries[0])
	}
}

func TestObserveReportsRequestsAndRateLimit(t *testing.T) {
	f := &fakeRunner{handle: func(q string) (string, string, error) {
		return `{"data":{"pr0":{"pullRequest":` + prJSON(1, "") + `},"rateLimit":{"limit":5000,"cost":1,"remaining":4990,"resetAt":"2026-11-13T21:00:00Z"}}}`, "", nil
	}}
	g := &GH{Token: "t", Run: f.run}
	results := g.Observe(context.Background(), []Ref{{Repo: Repo{Owner: "o", Name: "r"}, Number: 1}})
	r := results[0]
	if r.Requests < 1 || r.RateLimit == nil || r.RateLimit.Remaining != 4990 || r.RateLimit.Cost != 1 || r.RateLimit.ResetAt.Hour() != 21 {
		t.Fatalf("result: %+v %+v", r, r.RateLimit)
	}
}

func TestObserveIgnoresComparisonsGitHubCannotAnswer(t *testing.T) {
	cases := map[string]string{
		"no base ref":       `,"baseRef":null`,
		"unresolvable head": `,"baseRef":{"target":{"oid":"base1"},"compare":null}`,
		"another head":      compareJSON("base1", "older", 2),
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			response := `{"data":{"pr0":{"pullRequest":` + prJSON(1, extra) + `}}}`
			if name == "unresolvable head" {
				response = `{"data":{"pr0":{"pullRequest":` + prJSON(1, extra) + `}},"errors":[{"type":"NOT_FOUND","path":["pr0","pullRequest","baseRef","compare"],"message":"Could not resolve to a Ref"}]}`
			}
			f := &fakeRunner{handle: func(q string) (string, string, error) {
				if name == "unresolvable head" {
					return response, "gh: Could not resolve", errors.New("exit status 1")
				}
				return response, "", nil
			}}
			g := &GH{Token: "t", Run: f.run}
			results := g.Observe(context.Background(), []Ref{{Repo: Repo{Owner: "o", Name: "r"}, Number: 1, CompareHead: "gone"}})
			if results[0].Err != nil || results[0].Observation == nil || results[0].Observation.Comparison != nil {
				t.Fatalf("the PR is still read, without a comparison: %+v", results[0])
			}
		})
	}
}

// Every concluded check is either failed or passed, so that a PR never waits
// on a check that no round handles.
func TestEveryConclusionIsFailedOrPassed(t *testing.T) {
	for _, conclusion := range []string{"ACTION_REQUIRED", "TIMED_OUT", "CANCELLED", "FAILURE", "SUCCESS", "NEUTRAL", "SKIPPED", "STARTUP_FAILURE", "STALE"} {
		c := normalizeCheck(checkNode{Typename: "CheckRun", Name: "ci", Status: "COMPLETED", Conclusion: conclusion})
		if c.Failed() == c.Passed() {
			t.Errorf("%s: failed=%v passed=%v", conclusion, c.Failed(), c.Passed())
		}
	}
}

func TestObserveSaysHowAResponseWasUnreadable(t *testing.T) {
	// gh exited successfully but its output was cut short, as a pipe that
	// lost its buffered tail would leave it.
	whole := `{"data":{"pr0":{"pullRequest":` + prJSON(1, "") + `}}}`
	f := &fakeRunner{handle: func(string) (string, string, error) { return whole[:len(whole)/2], "", nil }}
	g := &GH{Token: "t", Run: f.run}
	results := g.Observe(context.Background(), []Ref{{Repo: Repo{Owner: "o", Name: "r"}, Number: 1}})
	want := fmt.Sprintf("unreadable response from GitHub (%d bytes: unexpected end of JSON input)", len(whole)/2)
	if results[0].Err == nil || !strings.Contains(results[0].Err.Error(), want) {
		t.Fatalf("error %v, want it to contain %q", results[0].Err, want)
	}
}
