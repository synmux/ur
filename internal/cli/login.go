package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/credentials"
)

const (
	authCodePage = "https://ur.io/app/account/settings"
	// Auth codes are under a kilobyte. The limit stops a file sent by mistake.
	maximumCodeBytes = 16 << 10
	// saysAgentKey is in the refusal of a call that a key with limits may not make.
	saysAgentKey = "agent key"
)

func (app *App) loginCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "login",
		Short: "Sign in to your URnetwork account",
		Long: "Sign in with an auth code from " + authCodePage + ".\n\n" +
			"A code works once and lasts 5 minutes. An API key works here too. " +
			"In a script, send the code or key on standard input.",
		Args: func(_ *cobra.Command, arguments []string) error {
			if len(arguments) == 0 {
				return nil
			}
			// Without repeating it, because it can be a code or a key.
			return errors.New("ur asks for your auth code after you run `ur login` by itself. In a script, send it on standard input")
		},
		RunE: func(command *cobra.Command, _ []string) error {
			return app.login(command.Context())
		},
	}
}

func (app *App) login(ctx context.Context) error {
	if err := app.Store.Prepare(ctx); err != nil {
		return err
	}
	secret, err := app.readSignInSecret(ctx)
	if err != nil {
		return err
	}
	var token credentials.Token
	if credentials.IsAPIKey(secret) {
		token, err = app.checkAPIKey(ctx, secret)
	} else {
		token, err = app.redeemAuthCode(ctx, secret)
	}
	if err != nil {
		return err
	}
	// Ctrl-C doesn't stop this, because the code is used up by now.
	if err := app.Store.Save(context.WithoutCancel(ctx), token); err != nil {
		return err
	}
	if token.NetworkName == "" {
		app.note("Signed in.")
	} else {
		app.note("Signed in to %s.", token.NetworkName)
	}
	if app.EnvironmentToken != "" {
		app.note("%s is set, so ur uses that instead of this sign-in until you unset it.", tokenVariable)
	}
	return nil
}

func (app *App) readSignInSecret(ctx context.Context) (string, error) {
	var secret string
	switch {
	case app.Interactive:
		answer, err := app.Prompter.Secret(ctx, "Paste your auth code",
			"Get one at "+authCodePage+". It works once, for 5 minutes.")
		if err != nil {
			return "", err
		}
		secret = answer
	case app.StdinIsTerminal:
		// Reading on would show the secret as it is typed, with no word of what
		// ur is waiting for.
		return "", errors.New("there's no way to ask for your auth code or API key while messages go to a file or another program. " +
			"Run `ur login` without redirecting them")
	default:
		contents, err := readUntilCancelled(ctx, io.LimitReader(app.Stdin, maximumCodeBytes+1))
		if err != nil {
			return "", fmt.Errorf("couldn't read the auth code: %w", err)
		}
		if len(contents) > maximumCodeBytes {
			return "", errors.New("that's too long to be an auth code")
		}
		secret = string(contents)
	}
	// Copying a long code out of a page can break it over several lines.
	secret = credentials.Clean(secret)
	if secret == "" {
		return "", fmt.Errorf("there's no auth code to sign in with. Get one at %s", authCodePage)
	}
	return secret, nil
}

// readUntilCancelled reads everything, unless the context ends first. Whatever sends it,
// such as another program, may never finish. Then the read goes on until ur ends.
func readUntilCancelled(ctx context.Context, input io.Reader) ([]byte, error) {
	type outcome struct {
		contents []byte
		err      error
	}
	finished := make(chan outcome, 1)
	go func() {
		contents, err := io.ReadAll(input)
		finished <- outcome{contents, err}
	}()
	select {
	case read := <-finished:
		return read.contents, read.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (app *App) redeemAuthCode(ctx context.Context, authCode string) (credentials.Token, error) {
	client, err := app.anonymousClient()
	if err != nil {
		return credentials.Token{}, err
	}
	secret, err := client.RedeemAuthCode(ctx, authCode)
	if errors.Is(err, api.ErrSignInRejected) {
		return credentials.Token{}, fmt.Errorf("URnetwork didn't accept that auth code. Get a new one at %s", authCodePage)
	}
	if err != nil {
		err = fmt.Errorf("couldn't sign in: %w", err)
		var unknownOutcome *api.UnknownOutcomeError
		if errors.As(err, &unknownOutcome) {
			err = errors.Join(err, &looseEndError{
				fmt.Errorf("your auth code is probably used up. Get a new one at %s", authCodePage),
			})
		}
		return credentials.Token{}, err
	}
	token, err := credentials.ParseToken(secret)
	if err != nil {
		return credentials.Token{}, fmt.Errorf("couldn't read the sign-in that URnetwork sent: %w", err)
	}
	return token, nil
}

// checkAPIKey makes sure that URnetwork knows a key before ur keeps it. Every kind of key
// may ask for its own usage, but only this call shows which kind it is.
func (app *App) checkAPIKey(ctx context.Context, key string) (credentials.Token, error) {
	client, err := api.New(app.APIURL, key, app.APIOptions...)
	if err != nil {
		return credentials.Token{}, err
	}
	_, err = client.ListProxies(ctx)
	switch {
	case errors.Is(err, api.ErrSignInRejected):
		return credentials.Token{}, errors.New("URnetwork didn't accept that API key")
	case refusesAgentKey(err):
		app.note("This is an agent key. It works for `ur fetch`, `ur check` and `ur mux`, but not for your account and hosted proxies.")
	case err != nil:
		return credentials.Token{}, fmt.Errorf("couldn't check that API key: %w", err)
	}
	return credentials.ParseToken(key)
}

// refusesAgentKey reports whether a call failed because it isn't for agent keys. Those
// have limits, and URnetwork only lets them add and remove devices and proxies.
func refusesAgentKey(err error) bool {
	var failure *api.StatusError
	return errors.As(err, &failure) && failure.StatusCode == http.StatusForbidden && strings.Contains(failure.Message, saysAgentKey)
}

func (app *App) logoutCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Forget your sign-in on this computer",
		Long:  "Forget your sign-in on this computer. Your proxies keep working.",
		Args:  noArguments,
		RunE: func(command *cobra.Command, _ []string) error {
			wasSignedIn, err := app.Store.Delete(command.Context())
			if err != nil {
				return err
			}
			if wasSignedIn {
				app.note("Signed out. Your proxies keep working.")
			} else {
				app.note("You weren't signed in.")
			}
			if app.EnvironmentToken != "" {
				app.note("%s is still set, so ur keeps using that until you unset it.", tokenVariable)
			}
			return nil
		},
	}
}
