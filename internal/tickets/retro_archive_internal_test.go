package tickets

import (
	"testing"
	"time"
)

func TestOutstandingRetroRequests(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	timeout := 15 * time.Minute
	req := func(agent, status string, age time.Duration, retros ...string) RetroRequest {
		return RetroRequest{AgentName: agent, Status: status, CreatedAt: now.Add(-age), Retros: retros}
	}
	for name, tc := range map[string]struct {
		in   []RetroRequest
		want []string
	}{
		"queued":              {[]RetroRequest{req("a", "pending", time.Minute)}, []string{"a"}},
		"delivering":          {[]RetroRequest{req("a", "delivering", time.Minute)}, []string{"a"}},
		"sent without retro":  {[]RetroRequest{req("a", "sent", time.Minute)}, []string{"a"}},
		"sent and answered":   {[]RetroRequest{req("a", "sent", time.Minute, "R1")}, nil},
		"failed":              {[]RetroRequest{req("a", "failed", time.Minute)}, nil},
		"canceled":            {[]RetroRequest{req("a", "canceled", time.Minute)}, nil},
		"timed out":           {[]RetroRequest{req("a", "sent", timeout)}, nil},
		"just before timeout": {[]RetroRequest{req("a", "pending", timeout-time.Second)}, []string{"a"}},
		"mixed": {[]RetroRequest{req("a", "sent", time.Minute, "R1"), req("b", "sent", time.Minute), req("c", "failed", time.Minute), req("d", "pending", time.Hour)},
			[]string{"b"}},
		"none": {nil, nil},
	} {
		var got []string
		for _, r := range outstandingRetroRequests(tc.in, now, timeout) {
			got = append(got, r.AgentName)
		}
		if len(got) != len(tc.want) || (len(got) > 0 && got[0] != tc.want[0]) {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}
