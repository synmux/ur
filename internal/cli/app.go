// Package cli is ur's command line: its commands, prompts and output.
package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/fang/v2"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/credentials"
	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/fetch"
	"github.com/synmux/ur/internal/proxy"
	"github.com/synmux/ur/internal/settings"
	"github.com/synmux/ur/internal/text"
)

const (
	tokenVariable  = "UR_TOKEN"
	apiURLVariable = "UR_API_URL"

	exitFailure = 1
	// What shells report for a program that Ctrl-C or a closed pipe ended.
	exitCancelled  = 130
	exitClosedPipe = 141
)

// App holds what the commands need from the outside world.
type App struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Interactive says that a person is there to answer prompts.
	Interactive bool
	// StdinIsTerminal can be true when Interactive isn't, because prompts also
	// need a terminal to be drawn on.
	StdinIsTerminal bool
	// StdoutIsTerminal says that results are for a person to look at, not for
	// another program or a file.
	StdoutIsTerminal bool
	Prompter         Prompter
	Settings         settings.Directory
	Store            *credentials.Store
	// EnvironmentToken is used instead of the saved sign-in when it is set.
	EnvironmentToken string
	APIURL           string
	APIOptions       []api.Option
	// OpenNetwork connects this computer to URnetwork.
	OpenNetwork   func(ctx context.Context, apiURL, version string) (exit.Network, error)
	FetchOptions  []fetch.Option
	PingPace      exit.PingPace
	ScreenOptions []tea.ProgramOption
	// Version is empty when nobody knows it. It has no "v" in front.
	Version string
	Now     func() time.Time
	// lateAnswerWait takes the place of longestLateAnswer in tests.
	lateAnswerWait time.Duration
}

// NewApp connects an App to the terminal, the environment and the user's saved
// sign-in. The version is that of a release, and empty for any other build.
func NewApp(version string) *App {
	apiURL := os.Getenv(apiURLVariable)
	if apiURL == "" {
		apiURL = api.DefaultBaseURL
	}
	stdinIsTerminal := term.IsTerminal(int(os.Stdin.Fd()))
	directory := settings.DefaultDirectory()
	return &App{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		// Prompts are drawn on stderr, which leaves stdout for results.
		Interactive:      stdinIsTerminal && term.IsTerminal(int(os.Stderr.Fd())),
		StdinIsTerminal:  stdinIsTerminal,
		StdoutIsTerminal: term.IsTerminal(int(os.Stdout.Fd())),
		Prompter:         &terminalPrompter{input: os.Stdin, output: os.Stderr, isPlain: !canDrawScreens()},
		Settings:         directory,
		Store:            credentials.NewStore(directory),
		EnvironmentToken: credentials.Clean(os.Getenv(tokenVariable)),
		APIURL:           apiURL,
		OpenNetwork:      exit.OpenNetwork,
		PingPace:         exit.UsualPingPace,
		Version:          readVersion(version, debug.ReadBuildInfo),
		Now:              time.Now,
	}
}

// Run runs one command line and returns the exit code.
func (app *App) Run(ctx context.Context, arguments []string) int {
	surviveClosedPipes()
	ctx, stopCatching := catchSignals(ctx)
	defer stopCatching()
	root := app.rootCommand()
	root.SetArgs(arguments)
	root.SetIn(app.Stdin)
	root.SetOut(app.Stdout)
	root.SetErr(app.Stderr)
	var failure error
	catchErrors(root, &failure)
	err := fang.Execute(ctx, root,
		fang.WithErrorHandler(func(io.Writer, fang.Styles, error) {}), // because it comes too late
		fang.WithVersion(cmp.Or(app.Version, unknownVersion)),
	)
	if err = cmp.Or(failure, err); err == nil {
		return 0
	}
	switch {
	case isClosedPipe(err):
		return exitClosedPipe // there is nobody to tell
	case isCancelled(err):
		app.printError(err)
		return exitCancelled
	default:
		app.printError(err)
		return exitFailure
	}
}

// catchErrors keeps the error of any command to itself, so that fang believes that all is
// well. Before fang shows an error, it asks the terminal which background it has. That
// swallows what the user has typed ahead, and takes 4 seconds in a terminal that doesn't
// answer, although ur's errors look the same on every background.
func catchErrors(command *cobra.Command, caught *error) {
	for _, child := range command.Commands() {
		catchErrors(child, caught)
	}
	explainFlag := command.FlagErrorFunc()
	command.SetFlagErrorFunc(func(command *cobra.Command, err error) error {
		// One that uses the explanation of its parent gets nothing from it, because
		// that one is caught already.
		if err := explainFlag(command, err); err != nil {
			*caught = err
		}
		return nil
	})
	if check := command.Args; check != nil {
		command.Args = func(command *cobra.Command, arguments []string) error {
			*caught = check(command, arguments)
			if *caught != nil {
				// Or cobra would go on to its own checks, such as the one for flags that
				// don't go together, and give fang an error from those.
				command.DisableFlagParsing = true
			}
			return nil
		}
	}
	if run := command.RunE; run != nil {
		command.RunE = func(command *cobra.Command, arguments []string) error {
			if *caught == nil {
				*caught = run(command, arguments)
			}
			return nil
		}
	}
}

// anonymousClient returns a client for calls that need no sign-in.
func (app *App) anonymousClient() (*api.Client, error) {
	return api.New(app.APIURL, "", app.APIOptions...)
}

// signedInClient returns a client that acts for the user. It renews a saved
// sign-in that is getting old.
func (app *App) signedInClient(ctx context.Context) (*api.Client, error) {
	signIn, err := app.currentSignIn()
	if err != nil {
		return nil, err
	}
	client, _, err := app.clientFor(ctx, signIn)
	return client, err
}

// currentSignIn returns the token that the user is signed in with now.
func (app *App) currentSignIn() (credentials.Token, error) {
	if app.EnvironmentToken != "" {
		token := credentials.Token{Secret: app.EnvironmentToken}
		// ur leaves this one as it is, so it has no use for the expiry. URnetwork says
		// what is wrong with one that can't be read.
		if parsed, err := credentials.ParseToken(app.EnvironmentToken); err == nil {
			token.NetworkID = parsed.NetworkID
		}
		return token, nil
	}
	return app.Store.Load()
}

// clientFor returns a client that acts for the owner of a token. The token that
// it returns takes the place of the old one, which it renews in time.
func (app *App) clientFor(ctx context.Context, token credentials.Token) (*api.Client, credentials.Token, error) {
	client, err := api.New(app.APIURL, token.Secret, app.APIOptions...)
	if err != nil || !token.NeedsRenewal(app.Now()) {
		return client, token, err
	}
	renewed, err := renew(ctx, client)
	switch {
	case err == nil:
		if err := app.saveRenewed(ctx, token, renewed); err != nil {
			return nil, token, err
		}
		client, err = api.New(app.APIURL, renewed.Secret, app.APIOptions...)
		return client, renewed, err
	case errors.Is(err, api.ErrSignInRejected), isCancelled(err):
		return nil, token, err
	case token.Expired(app.Now()):
		return nil, token, fmt.Errorf("your sign-in has expired and couldn't be renewed: %w", err)
	default:
		// The old token still works, so the command can go ahead.
		app.warn(fmt.Errorf("couldn't renew your sign-in, which works until %s: %w", formatDate(token.Expires), err))
		return client, token, nil
	}
}

// renew exchanges the token of a client for a newer one.
func renew(ctx context.Context, client *api.Client) (credentials.Token, error) {
	secret, err := client.RenewToken(ctx)
	if err != nil {
		return credentials.Token{}, err
	}
	renewed, err := credentials.ParseToken(secret)
	if err != nil {
		return credentials.Token{}, fmt.Errorf("couldn't read the renewed sign-in: %w", err)
	}
	return renewed, nil
}

// saveRenewed replaces the saved token. The command carries on with the account that it
// started with, even if the user has just switched. It also carries on without having
// saved the new token, because that one works all the same.
func (app *App) saveRenewed(ctx context.Context, old, renewed credentials.Token) error {
	_, err := app.Store.Replace(ctx, old, renewed)
	if isCancelled(err) {
		return err
	}
	if err != nil {
		app.warn(fmt.Errorf("couldn't save your renewed sign-in: %w", err))
	}
	return nil
}

// listProxies returns the user's proxies with a client that can change them. It also
// reports whether the account's plan has no hosted proxies, so that these don't work.
func (app *App) listProxies(ctx context.Context) (client *api.Client, proxies []proxy.Proxy, needsPro bool, err error) {
	client, err = app.signedInClient(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	list, err := client.ListProxies(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	proxies, err = proxy.FromRecords(list.Proxies)
	return client, proxies, list.NeedsPro, err
}

// note writes a line about what is happening to stderr. The line can include
// text from the API, such as the name of the account.
func (app *App) note(format string, arguments ...any) {
	_, _ = fmt.Fprintln(app.Stderr, text.Printable(fmt.Sprintf(format, arguments...)))
}

// warn tells the user about a problem that doesn't stop the command.
func (app *App) warn(problem error) {
	app.note("Warning: %s", withFullStop(problem.Error()))
}
