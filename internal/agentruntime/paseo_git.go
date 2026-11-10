package agentruntime

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"awf/internal/workflow"
)

// GitSnapshotRequest names the revisions a review needs. Base is the dispatch
// base ref and Previous is the head of the previously reviewed round.
type GitSnapshotRequest struct{ Base, Previous string }

// GitSnapshot is AWF's own observation of the worker workspace.
type GitSnapshot struct {
	Status                string
	Clean                 bool
	Head                  string
	MergeBase             string
	Ancestor              bool
	ChangedFiles          []string
	ChangedFilesTruncated bool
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
