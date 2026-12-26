// Command ur makes and manages URnetwork proxies.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/synmux/ur/internal/cli"
)

// version is set when a release is built. Other builds show what Go recorded.
var version string

func main() {
	app, err := cli.NewApp(version)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	os.Exit(app.Run(context.Background(), os.Args[1:]))
}
