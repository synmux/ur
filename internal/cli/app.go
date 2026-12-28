// Package cli is ur's command line: its commands, prompts and output.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/fang/v2"
	"golang.org/x/term"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/credentials"
	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/fetch"
	"github.com/synmux/ur/internal/proxy"
	"github.com/synmux/ur/internal/settings"
	"github.com/synmux/ur/internal/text"
	"github.com/synmux/ur/internal/tunnel"
)

const (
	tokenVariable  = "UR_TOKEN"
	apiURLVariable = "UR_API_URL"

	exitFailure   = 1
	exitCancelled = 130 // what shells report for a program that Ctrl-C ended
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
	TunnelOptions    []tunnel.Option
	// OpenNetwork connects to URnetwork without a hosted proxy.
	OpenNetwork   func(ctx context.Context, apiURL, version string) (exit.Network, error)
	FetchOptions  []fetch.Option
	ScreenOptions []tea.ProgramOption
	Version       string
	Now           func() time.Time
}

// NewApp connects an App to the terminal, the environment and the user's saved
// sign-in.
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
		Prompter:         &terminalPrompter{input: os.Stdin, output: os.Stderr},
		Settings:         directory,
		Store:            credentials.NewStore(directory),
		EnvironmentToken: strings.TrimSpace(os.Getenv(tokenVariable)),
		APIURL:           apiURL,
		OpenNetwork:      exit.OpenNetwork,
		Version:          version,
		Now:              time.Now,
	}
}

// Run runs one command line and returns the exit code.
func (app *App) Run(ctx context.Context, arguments []string) int {
	root := app.rootCommand()
	root.SetArgs(arguments)
	root.SetIn(app.Stdin)
	root.SetOut(app.Stdout)
	root.SetErr(app.Stderr)
	options := []fang.Option{
		fang.WithErrorHandler(app.printError),
		fang.WithNotifySignal(endingSignals()...),
	}
	if app.Version != "" {
		options = append(options, fang.WithVersion(app.Version))
	}
	err := fang.Execute(ctx, root, options...)
	switch {
	case err == nil:
		return 0
	case isCancelled(err):
		return exitCancelled
	default:
		return exitFailure
	}
}

// endingSignals are the signals that end a command. It gets to clean up first, also
// when somebody closes the terminal, unless nohup keeps it running then.
func endingSignals() []os.Signal {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}
	return signals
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
		// ur leaves this one as it is, so it has no use for the expiry.
		return credentials.Token{Secret: app.EnvironmentToken}, nil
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
	renewed, err := app.renew(ctx, client, token)
	switch {
	case err == nil:
		client, err = api.New(app.APIURL, renewed.Secret, app.APIOptions...)
		return client, renewed, err
	case errors.Is(err, api.ErrSignInRejected), isCancelled(err):
		return nil, token, err
	case token.Expired(app.Now()):
		return nil, token, fmt.Errorf("your sign-in has expired and couldn't be renewed: %w", err)
	default:
		// The old token still works, so the command can go ahead.
		app.note("Warning: couldn't renew your sign-in, which works until %s: %v", formatDate(token.Expires), err)
		return client, token, nil
	}
}

// renew exchanges the saved token for a newer one. The command carries on with
// the account that it started with, even if the user has just switched.
func (app *App) renew(ctx context.Context, client *api.Client, old credentials.Token) (credentials.Token, error) {
	secret, err := client.RenewToken(ctx)
	if err != nil {
		return credentials.Token{}, err
	}
	renewed, err := credentials.ParseToken(secret)
	if err != nil {
		return credentials.Token{}, fmt.Errorf("couldn't read the renewed sign-in: %w", err)
	}
	_, err = app.Store.Replace(old, renewed)
	return renewed, err
}

// listProxies returns the user's proxies with a client that can change them.
func (app *App) listProxies(ctx context.Context) (*api.Client, []proxy.Proxy, error) {
	client, err := app.signedInClient(ctx)
	if err != nil {
		return nil, nil, err
	}
	records, err := client.ListProxies(ctx)
	if err != nil {
		return nil, nil, err
	}
	proxies, err := proxy.FromRecords(records)
	return client, proxies, err
}

// note writes a line about what is happening to stderr. The line can include
// text from the API, such as the name of the account.
func (app *App) note(format string, arguments ...any) {
	_, _ = fmt.Fprintln(app.Stderr, text.Printable(fmt.Sprintf(format, arguments...)))
}
