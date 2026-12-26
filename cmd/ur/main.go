// Command ur makes and manages URnetwork proxies.
package main

import (
	"context"
	"os"

	"github.com/synmux/ur/internal/cli"
)

// version is set when a release is built. Other builds show what Go recorded.
var version string

func main() {
	os.Exit(cli.NewApp(version).Run(context.Background(), os.Args[1:]))
}
