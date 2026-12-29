package cli

import (
	"cmp"
	"fmt"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"
)

const (
	// notStamped is what Go says about a program that it doesn't know the version of,
	// such as after `go run`.
	notStamped = "(devel)"
	// unknownVersion is what people see then.
	unknownVersion = "unknown (built from source)"
)

type versionOutput struct {
	// Version is missing when nobody knows it.
	Version string `json:"version,omitempty"`
}

// versionCommand prints the same as `ur --version`, which cobra does by itself.
func (app *App) versionCommand() *cobra.Command {
	var asJSON bool
	command := &cobra.Command{
		Use:   "version",
		Short: "See which version of ur you have",
		Long: "See which version of ur you have. `ur --version` prints the same.\n\n" +
			"A release has a version such as 1.2.3. Any other build shows the commit that it was made from, " +
			"or that its version is unknown.",
		Args: noArguments,
		RunE: func(*cobra.Command, []string) error { return app.showVersion(asJSON) },
	}
	addJSONFlag(command, &asJSON)
	return command
}

func (app *App) showVersion(asJSON bool) error {
	if asJSON {
		return writeJSON(app.Stdout, versionOutput{Version: app.Version})
	}
	if _, err := fmt.Fprintf(app.Stdout, "ur version %s\n", app.shownVersion()); err != nil {
		return fmt.Errorf("couldn't print the version: %w", err)
	}
	return nil
}

func (app *App) shownVersion() string { return cmp.Or(app.Version, unknownVersion) }

// readVersion returns the version of this ur without a "v", or nothing when nobody
// knows. GoReleaser sets one for the files of a release, and for those that CI only tries
// out. The source archive of a release sets one too. Go itself records one for `go install`
// and `go build`.
func readVersion(set string, readBuildInfo func() (*debug.BuildInfo, bool)) string {
	if set == "" {
		if information, isThere := readBuildInfo(); isThere && information.Main.Version != notStamped {
			set = information.Main.Version
		}
	}
	return strings.TrimPrefix(set, "v")
}
