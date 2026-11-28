// Package version holds the build information printed by agency version.
package version

import (
	"fmt"
	"runtime/debug"
)

// Release builds set these with -ldflags "-X agency/internal/version.Version=...".
// Without them (go build, mise run build) Get falls back to what the Go
// toolchain recorded in the binary.
var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

// Info is the build information of the running binary.
type Info struct {
	Version string
	Commit  string
	Date    string
}

// Get returns the release information, filling gaps from the VCS data of
// runtime/debug.ReadBuildInfo.
func Get() Info {
	info := Info{Version: Version, Commit: Commit, Date: Date}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			switch {
			case s.Key == "vcs.revision" && info.Commit == "":
				info.Commit = s.Value
			case s.Key == "vcs.time" && info.Date == "":
				info.Date = s.Value
			}
		}
	}
	if info.Commit == "" {
		info.Commit = "unknown"
	}
	if info.Date == "" {
		info.Date = "unknown"
	}
	return info
}

// String formats the information as printed by agency version.
func (i Info) String() string {
	return fmt.Sprintf("agency %s (commit %s, built %s)", i.Version, i.Commit, i.Date)
}
