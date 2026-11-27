package cli

import (
	"testing"
	"time"

	"agency/internal/tickets"
)

func TestDurationSettings(t *testing.T) {
	for _, setting := range []struct {
		name     string
		def, max time.Duration
	}{
		{"AGENCY_SERVER_GITHUB_POLL_INTERVAL", time.Minute, maxGitHubPollInterval},
		{"AGENCY_SERVER_AGENT_STATE_INTERVAL", defaultAgentStateInterval, maxAgentTiming},
		{"AGENCY_SERVER_AGENT_IDLE_GRACE", tickets.IdleGrace, maxAgentTiming},
		{"AGENCY_SERVER_RETRO_NOTIFY_DELAY", tickets.RetroNoticeDelay, maxRetroNoticeDelay},
		{"AGENCY_SERVER_RETRO_ARCHIVE_TIMEOUT", tickets.RetroArchiveTimeout, maxRetroArchiveTimeout},
	} {
		for _, tc := range []struct {
			value string
			want  time.Duration
			err   bool
		}{
			{value: "", want: setting.def},
			{value: "250ms", want: 250 * time.Millisecond},
			{value: setting.max.String(), want: setting.max},
			{value: "0s", err: true},
			{value: "-1s", err: true},
			{value: (setting.max + time.Second).String(), err: true},
			{value: "soon", err: true},
		} {
			t.Run(setting.name+"="+tc.value, func(t *testing.T) {
				t.Setenv(setting.name, tc.value)
				got, err := durationSetting(setting.name, setting.def, setting.max)
				if tc.err {
					if err == nil {
						t.Fatalf("got %s, want an error", got)
					}
					return
				}
				if err != nil || got != tc.want {
					t.Fatalf("got %s, %v; want %s", got, err, tc.want)
				}
			})
		}
	}
}
