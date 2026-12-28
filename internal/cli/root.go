package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func (app *App) rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "ur",
		Short: "Make and manage your URnetwork proxies",
		Long: "ur makes proxies that come out anywhere URnetwork has people sharing a connection.\n\n" +
			"Sign in once with `ur login`, then make a proxy with `ur proxy create`, fetch a page with `ur fetch`, " +
			"see where a website works with `ur check`, or let a program take turns between places with `ur mux`.",
		Example: "# Sign in\nur login\n\n# Make a proxy in Germany and print its URLs\nur proxy create germany\n\n" +
			"# Fetch a page from Germany\nur fetch example.com --location germany\n\n" +
			"# See whether a website works from Germany and Japan\nur check example.com --locations germany,japan\n\n" +
			"# Run a proxy on this computer that takes turns between Germany and Japan\nur mux --locations germany,japan",
	}
	root.SetFlagErrorFunc(func(command *cobra.Command, err error) error {
		return fmt.Errorf("%w. Run `%s --help` to see the options", err, command.CommandPath())
	})
	// Shells shouldn't offer files, except for the few flags that take one.
	root.CompletionOptions.SetDefaultShellCompDirective(cobra.ShellCompDirectiveNoFileComp)
	root.AddCommand(
		app.loginCommand(), app.logoutCommand(), app.accountCommand(), app.earningsCommand(), app.devicesCommand(),
		app.locationsCommand(), app.proxyCommand(), app.fetchCommand(), app.checkCommand(), app.muxCommand(), app.mumCommand(),
	)
	return root
}

// addJSONFlag gives a command the flag that switches its output to JSON.
func addJSONFlag(command *cobra.Command, asJSON *bool) {
	command.Flags().BoolVar(asJSON, "json", false, "Print the result as JSON")
}
