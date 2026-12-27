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
			"Sign in once with `ur login`, then make a proxy with `ur proxy create`.",
		Example: "# Sign in\nur login\n\n# Make a proxy in Germany and print its URLs\nur proxy create germany",
	}
	root.SetFlagErrorFunc(func(command *cobra.Command, err error) error {
		return fmt.Errorf("%w. Run `%s --help` to see the options", err, command.CommandPath())
	})
	// No command takes a file, so shells shouldn't offer any.
	root.CompletionOptions.SetDefaultShellCompDirective(cobra.ShellCompDirectiveNoFileComp)
	root.AddCommand(
		app.loginCommand(), app.logoutCommand(), app.accountCommand(), app.locationsCommand(), app.proxyCommand(),
	)
	return root
}

// addJSONFlag gives a command the flag that switches its output to JSON.
func addJSONFlag(command *cobra.Command, asJSON *bool) {
	command.Flags().BoolVar(asJSON, "json", false, "Print the result as JSON")
}
