package agentruntime

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"agency/internal/tracing"
	"agency/internal/workflow"

	paseo "github.com/jakubdyszkiewicz/paseo-go-sdk"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// ResolvedBase is where a dispatched worktree starts. Ref is what Paseo
// branches off; Commit is that revision's commit, which every later comparison
// with the base uses.
type ResolvedBase struct {
	Ref, Commit string
	// FullRef is Ref spelled in full (refs/heads/main, refs/remotes/origin/main,
	// refs/tags/v1), or empty for a commit. Paseo 0.21 resolves a short branch
	// name to the remote branch the local one tracks, so Agency hands it the
	// full name to branch from the revision it resolved.
	FullRef string
	// Warning is set when the remote could not be fetched and the local ref
	// was used instead.
	Warning string
}

// fetchTimeout bounds the fetch; a fetch that hangs (an SSH prompt, a slow
// network) falls back to the local ref. It is a variable so tests can shorten it.
var fetchTimeout = 90 * time.Second

// prepareTimeout bounds a whole dispatch preparation: the Paseo calls around
// the fetch keep their own budget, so a fetch that runs to its timeout still
// leaves time to resolve the base and create the worktree.
func prepareTimeout() time.Duration { return 2*paseoTimeout + fetchTimeout }

// fetchScript updates the remote-tracking refs of origin and nothing else: it
// never touches the checkout, the index or a local branch. A repository
// without an origin has nothing to fetch.
const fetchScript = `if ! git remote get-url origin >/dev/null 2>&1; then echo 'no origin remote'; exit 3; fi; ` +
	`GIT_TERMINAL_PROMPT=0 git -c gc.auto=0 fetch --quiet --no-recurse-submodules origin 2>&1`

// resolveScript prints the ref to branch from and its commit. A branch that
// exists on origin wins over the same-named local branch when the remote was
// fetched; a tag, a commit, an explicit remote ref and a local-only branch
// resolve as git resolves them.
func resolveScript(base string, fetched bool) string {
	var b strings.Builder
	b.WriteString(`e() { printf '%s' "$2" | base64 | tr -d '\n' | fold -w 48 | sed "s/^/$1:/"; printf '\n'; }; `)
	b.WriteString("ref=" + shellQuote(base) + "; ")
	if fetched {
		b.WriteString(`if ! git rev-parse -q --verify "refs/tags/$ref" >/dev/null 2>&1 && git rev-parse -q --verify "refs/remotes/origin/$ref^{commit}" >/dev/null 2>&1; then ref="origin/$ref"; fi; `)
	}
	b.WriteString(`e r "$ref"; e c "$(git rev-parse --verify "$ref^{commit}" 2>&1)"; e q "$(git rev-parse --symbolic-full-name "$ref" 2>/dev/null)"; `)
	return b.String()
}

// resolveBase fetches origin in the project's repository on the Paseo host and
// names the commit a worktree branched from base starts at. A failed fetch is
// not an error: the local ref is used and the result carries a warning.
func resolveBase(ctx context.Context, c *paseo.Client, workspaceID, projectPath, base string) (ResolvedBase, error) {
	if strings.HasPrefix(base, "-") {
		return ResolvedBase{}, fmt.Errorf("base %q is not a Git revision", base)
	}
	ctx, span := tracing.Start(ctx, "paseo.git.resolve_base", trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String(tracing.KeyServerAddress, paseoHost()), attribute.String(tracing.KeyBaseRequested, base)))
	out, err := fetchAndResolve(ctx, c, workspaceID, projectPath, base)
	if err == nil {
		span.SetAttributes(attribute.String(tracing.KeyBaseRef, out.Ref), attribute.String(tracing.KeyBaseCommit, out.Commit))
		if out.Warning != "" {
			span.AddEvent("fetch failed; using the local ref", trace.WithAttributes(attribute.String("message", out.Warning)))
		}
	}
	tracing.End(span, err)
	return out, err
}

func fetchAndResolve(ctx context.Context, c *paseo.Client, workspaceID, dir, base string) (ResolvedBase, error) {
	fetch := workflow.Check{Name: "git-fetch", Kind: "command", Command: &workflow.Command{Run: fetchScript, Timeout: fetchTimeout.String()}}
	fctx, fspan := tracing.Start(ctx, "paseo.git.fetch", trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String(tracing.KeyServerAddress, paseoHost()), attribute.String(tracing.KeyWorkingDirectory, dir), attribute.String(tracing.KeyCommandLine, "git fetch origin")))
	r := runTerminalCheck(fctx, c, workspaceID, dir, fetch)
	fetched := r.Status == "passed"
	var out ResolvedBase
	switch {
	case fetched:
	case r.ExitCode != nil && *r.ExitCode == 3:
		// No origin: a local-only repository, nothing to warn about.
		fspan.AddEvent("no origin remote")
	default:
		detail := strings.TrimSpace(r.Stdout)
		if detail == "" {
			detail = r.Error
		}
		if len(detail) > 500 {
			detail = detail[len(detail)-500:]
		}
		out.Warning = fmt.Sprintf("could not fetch origin (%s); branching from the local %s, which may be behind the remote", detail, base)
		fspan.AddEvent("fetch failed", trace.WithAttributes(attribute.String("message", detail)))
	}
	fspan.SetAttributes(attribute.Bool("agency.git.fetched", fetched))
	fspan.End()

	check := workflow.Check{Name: "git-resolve-base", Kind: "command", Command: &workflow.Command{Run: resolveScript(base, fetched), Timeout: "60s"}}
	res := runTerminalCheck(ctx, c, workspaceID, dir, check)
	if res.Status != "passed" {
		return out, fmt.Errorf("resolve base %q: %s", base, firstNonEmpty(res.Error, res.Stdout))
	}
	chunks := map[string]string{}
	for _, line := range strings.Split(res.Stdout, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok && len(key) == 1 {
			chunks[key] += value
		}
	}
	decode := func(key string) (string, error) {
		data, err := base64.StdEncoding.DecodeString(chunks[key])
		if err != nil {
			return "", fmt.Errorf("unreadable Git output for %q", key)
		}
		return strings.TrimSpace(string(data)), nil
	}
	var err error
	if out.Ref, err = decode("r"); err != nil {
		return out, err
	}
	if out.Commit, err = decode("c"); err != nil {
		return out, err
	}
	if out.FullRef, err = decode("q"); err != nil {
		return out, err
	}
	if !commitPattern.MatchString(out.Commit) {
		return out, fmt.Errorf("base %q does not name a commit in the project's repository: %s", base, out.Commit)
	}
	return out, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return "unknown error"
}
