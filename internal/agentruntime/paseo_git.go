package agentruntime

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"agency/internal/workflow"
)

// GitSnapshotRequest names the revisions a review needs. Base is the dispatch
// base ref and Previous is the head of the previously reviewed round.
type GitSnapshotRequest struct {
	Base, Previous string
	// Branch asks for the branch HEAD is on.
	Branch bool
	// Ancestors are commits whose ancestry of HEAD is reported.
	Ancestors []string
}

// GitSnapshot is Agency's own observation of the worker workspace.
type GitSnapshot struct {
	Status                string
	Clean                 bool
	Head                  string
	MergeBase             string
	Ancestor              bool
	ChangedFiles          []string
	ChangedFilesTruncated bool
	// Branch is the branch HEAD is on; empty when HEAD is detached or Branch
	// was not requested.
	Branch string
	// AncestorOf reports, for each requested commit, whether it is an
	// ancestor of HEAD (or HEAD itself).
	AncestorOf map[string]bool
}

const maxSnapshotFiles = 250

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// snapshotScript prints each value as base64 split into short lines keyed by
// name, so terminal wrapping and shell differences cannot corrupt it.
func snapshotScript(req GitSnapshotRequest) string {
	var b strings.Builder
	b.WriteString(`e() { printf '%s' "$2" | base64 | tr -d '\n' | fold -w 48 | sed "s/^/$1:/"; printf '\n'; }; `)
	b.WriteString(`e s "$(git status --porcelain 2>&1 | head -n 20)"; e h "$(git rev-parse HEAD 2>&1)"; `)
	if req.Base != "" {
		b.WriteString("e m \"$(git merge-base HEAD " + shellQuote(req.Base) + " 2>&1)\"; ")
	}
	if req.Branch {
		b.WriteString(`e b "$(git symbolic-ref --short -q HEAD 2>/dev/null)"; `)
	}
	if len(req.Ancestors) > 0 {
		b.WriteString(`r=""; for c in`)
		for _, commit := range req.Ancestors {
			b.WriteString(" " + shellQuote(commit))
		}
		b.WriteString(`; do if git merge-base --is-ancestor "$c" HEAD >/dev/null 2>&1; then r="${r}y"; else r="${r}n"; fi; done; e q "$r"; `)
	}
	if req.Previous != "" {
		prev := shellQuote(req.Previous)
		b.WriteString("if git merge-base --is-ancestor " + prev + " HEAD >/dev/null 2>&1; then e a y; else e a n; fi; ")
		b.WriteString("files=$(git -c core.quotepath=off diff --name-only " + prev + " HEAD 2>&1); ")
		b.WriteString(`e n "$(printf '%s\n' "$files" | grep -c .)"; e f "$(printf '%s\n' "$files" | head -n ` + strconv.Itoa(maxSnapshotFiles) + `)"; `)
	}
	return b.String()
}

func parseSnapshot(stdout string, req GitSnapshotRequest) (GitSnapshot, error) {
	chunks := map[string]string{}
	for _, line := range strings.Split(stdout, "\n") {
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
	var s GitSnapshot
	var err error
	if s.Status, err = decode("s"); err != nil {
		return s, err
	}
	s.Clean = s.Status == ""
	if s.Head, err = decode("h"); err != nil {
		return s, err
	}
	if !commitPattern.MatchString(s.Head) {
		return s, fmt.Errorf("git rev-parse HEAD failed: %s", s.Head)
	}
	if req.Base != "" {
		if s.MergeBase, err = decode("m"); err != nil {
			return s, err
		}
		if !commitPattern.MatchString(s.MergeBase) {
			return s, fmt.Errorf("no merge base between HEAD and %s: %s", req.Base, s.MergeBase)
		}
	}
	if req.Branch {
		if s.Branch, err = decode("b"); err != nil {
			return s, err
		}
	}
	if len(req.Ancestors) > 0 {
		answers, err := decode("q")
		if err != nil {
			return s, err
		}
		if len(answers) != len(req.Ancestors) {
			return s, errors.New("unreadable Git ancestry output")
		}
		s.AncestorOf = make(map[string]bool, len(answers))
		for i, commit := range req.Ancestors {
			s.AncestorOf[commit] = answers[i] == 'y'
		}
	}
	if req.Previous != "" {
		answer, err := decode("a")
		if err != nil {
			return s, err
		}
		s.Ancestor = answer == "y"
		list, err := decode("f")
		if err != nil {
			return s, err
		}
		for _, name := range strings.Split(list, "\n") {
			if name = strings.TrimSpace(name); name != "" {
				s.ChangedFiles = append(s.ChangedFiles, name)
			}
		}
		if count, err := decode("n"); err == nil {
			if n, e := strconv.Atoi(count); e == nil && n > maxSnapshotFiles {
				s.ChangedFilesTruncated = true
			}
		}
	}
	return s, nil
}

// GitSnapshot inspects the registered worker workspace through a Paseo terminal.
func (p Paseo) GitSnapshot(ctx context.Context, hostID, workspaceID, agentID string, req GitSnapshotRequest) (GitSnapshot, error) {
	check := workflow.Check{Name: "git-snapshot", Kind: "command", Command: &workflow.Command{Run: snapshotScript(req), Timeout: "60s"}}
	_, results, err := p.RunChecks(ctx, hostID, workspaceID, agentID, []workflow.Check{check})
	if err != nil {
		return GitSnapshot{}, err
	}
	if len(results) != 1 {
		return GitSnapshot{}, errors.New("Paseo returned no Git snapshot")
	}
	if results[0].StdoutTruncated {
		return GitSnapshot{}, errors.New("Git snapshot output was truncated")
	}
	return parseSnapshot(results[0].Stdout, req)
}
