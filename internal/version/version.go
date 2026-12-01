// Package version holds build-time version info, set via -ldflags.
package version

var (
	// Version is the resberryd release version.
	Version = "0.1.0-dev"
	// Commit is the git short SHA.
	Commit = "unknown"
	// SingboxVersion / XrayVersion are the pinned engine versions bundled
	// with a release (informational; recorded at install).
	SingboxVersion = "unset"
	XrayVersion    = "unset"
)
