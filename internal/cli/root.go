package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

func (app *App) rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "ur",
		Short: "Use URnetwork from your terminal",
		Long: "ur connects to websites from anywhere URnetwork has people sharing a connection.\n\n" +
			"Sign in once with `ur login`. Then fetch a page with `ur fetch`, see where a website works with `ur check`, " +
			"let a program take turns between places with `ur mux`, or make a hosted proxy with `ur proxy create`. " +
			"If you share your own connection, `ur earnings` and `ur devices` show how that goes.",
		Example: "# Sign in\nur login\n\n# Fetch a page from Germany\nur fetch example.com --location germany\n\n" +
			"# See whether a website works from Germany and Japan\nur check example.com --locations germany,japan\n\n" +
			"# Run a proxy on this computer that takes turns between Germany and Japan\nur mux --locations germany,japan\n\n" +
			"# Make a hosted proxy in Germany and print its URLs\nur proxy create germany",
		Args: onlyCommands,
		RunE: func(command *cobra.Command, _ []string) error { return command.Help() },
	}
	root.SetFlagErrorFunc(func(command *cobra.Command, err error) error {
		return fmt.Errorf("%w. Run `%s --help` to see the options", err, command.CommandPath())
	})
	root.SetHelpCommand(helpCommand())
	// Shells shouldn't offer files, except for the few flags that take one.
	root.CompletionOptions.SetDefaultShellCompDirective(cobra.ShellCompDirectiveNoFileComp)
	root.AddCommand(
		app.loginCommand(), app.logoutCommand(), app.accountCommand(), app.earningsCommand(), app.devicesCommand(),
		app.locationsCommand(), app.proxyCommand(), app.fetchCommand(), app.checkCommand(), app.muxCommand(), app.mumCommand(),
		app.versionCommand(),
	)
	root.InitDefaultHelpCmd() // which cobra would only do after catchErrors
	return root
}

// addJSONFlag gives a command the flag that switches its output to JSON.
func addJSONFlag(command *cobra.Command, asJSON *bool) {
	command.Flags().BoolVar(asJSON, "json", false, "Print the result as JSON")
}

// excludingFlags returns an error when somebody gave more than one of some options that
// don't go together. A command that calls this from its Args can also mark them with
// MarkFlagsMutuallyExclusive, so that shells stop offering the others. By itself, cobra
// would answer with a sentence about flag groups.
func excludingFlags(command *cobra.Command, names ...string) error {
	var given []string
	for _, name := range names {
		if command.Flags().Changed(name) {
			given = append(given, "--"+name)
		}
	}
	if len(given) < 2 {
		return nil
	}
	return fmt.Errorf("ur can't use %s at the same time", enumerate(given, "and"))
}

// enumerate lists some words, such as "a, b or c".
func enumerate(words []string, conjunction string) string {
	last := len(words) - 1
	if last < 1 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:last], ", ") + " " + conjunction + " " + words[last]
}

// noArguments is for the Args of a command that only takes options.
func noArguments(command *cobra.Command, arguments []string) error {
	if len(arguments) == 0 {
		return nil
	}
	return fmt.Errorf(
		"ur doesn't know what to do with %q, because `%[2]s` only takes options. Run `%[2]s --help` to see them",
		arguments[0], command.CommandPath(),
	)
}

// closeEnough is how many letters of a command can be wrong for ur to guess it.
const closeEnough = 2

// onlyCommands is for the Args of a command that does nothing but hold others. So what
// it gets here is something that it doesn't have.
func onlyCommands(command *cobra.Command, arguments []string) error {
	if len(arguments) == 0 {
		return nil
	}
	command.SuggestionsMinimumDistance = closeEnough
	suggestions := command.SuggestionsFor(arguments[0])
	if len(suggestions) == 0 {
		return fmt.Errorf("`%[1]s` has no command called %[2]q. Run `%[1]s --help` to see what it can do", command.CommandPath(), arguments[0])
	}
	slices.Sort(suggestions)
	for index, name := range suggestions {
		suggestions[index] = "`" + command.CommandPath() + " " + name + "`"
	}
	return fmt.Errorf("`%s` has no command called %q. Did you mean %s?", command.CommandPath(), arguments[0], enumerate(suggestions, "or"))
}

// helpCommand is like the one that cobra adds by itself, but it fails when there is no
// such command.
func helpCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "help [command]",
		Short: "Help about any command",
		Long:  "Show how to use a command, such as `ur help proxy create`. `ur proxy create --help` does the same.",
		ValidArgsFunction: func(command *cobra.Command, arguments []string, typed string) ([]cobra.Completion, cobra.ShellCompDirective) {
			var completions []cobra.Completion
			described, rest, err := command.Root().Find(arguments)
			if err != nil || len(rest) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			for _, offered := range described.Commands() {
				if offered.IsAvailableCommand() && strings.HasPrefix(offered.Name(), typed) {
					completions = append(completions, cobra.CompletionWithDesc(offered.Name(), offered.Short))
				}
			}
			return completions, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(command *cobra.Command, arguments []string) error {
			described, rest, err := command.Root().Find(arguments)
			if err != nil {
				return err
			}
			if err := onlyCommands(described, rest); err != nil {
				return err
			}
			// Or the help would leave these two options out.
			described.InitDefaultHelpFlag()
			described.InitDefaultVersionFlag()
			return described.Help()
		},
	}
}
