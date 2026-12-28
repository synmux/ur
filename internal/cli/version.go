package cli

import (
	"runtime/debug"
	"strings"
)

const (
	// notStamped is what Go says about a program that it doesn't know the version of,
	// such as after `go run`.
	notStamped = "(devel)"
	// unknownVersion is what `ur --version` shows then.
	unknownVersion = "unknown (built from source)"
)

// readVersion returns the version of this ur without a "v", or nothing when nobody
// knows. A release has one that was set when it was built. Go itself records one for
// `go install` and `go build`.
func readVersion(set string, readBuildInfo func() (*debug.BuildInfo, bool)) string {
	if set == "" {
		if information, isThere := readBuildInfo(); isThere && information.Main.Version != notStamped {
			set = information.Main.Version
		}
	}
	return strings.TrimPrefix(set, "v")
}
