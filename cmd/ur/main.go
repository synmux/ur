// Command ur is a URnetwork command line for everyday people.
package main

import (
	"context"
	"os"

	"github.com/synmux/ur/internal/cli"
)

// version is set when GoReleaser builds ur, for a release or in CI. For any other build,
// ur shows what Go recorded, if anything.
var version string

func main() {
	os.Exit(cli.NewApp(version).Run(context.Background(), os.Args[1:]))
}
