package tickets

import (
	"strings"
	"testing"
	"time"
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
