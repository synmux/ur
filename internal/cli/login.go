package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/credentials"
)

const (
	authCodePage = "https://ur.io/app/account/settings"
	// Auth codes are under a kilobyte. The limit stops a file sent by mistake.
	maximumCodeBytes = 16 << 10
)

func (app *App) loginCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "login",
		Short: "Sign in to your URnetwork account",
		Long: "Sign in with an auth code from " + authCodePage + ".\n\n" +
			"A code works once and lasts 5 minutes. An API key works here too. " +
			"In a script, send the code or key on standard input.",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return app.login(command.Context())
		},
	}
}

func (app *App) login(ctx context.Context) error {
	if err := app.Store.Prepare(); err != nil {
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
	if err := app.Store.Save(token); err != nil {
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
		contents, err := io.ReadAll(io.LimitReader(app.Stdin, maximumCodeBytes+1))
		if err != nil {
			return "", fmt.Errorf("couldn't read the auth code: %w", err)
		}
		if len(contents) > maximumCodeBytes {
			return "", errors.New("that's too long to be an auth code")
		}
		secret = string(contents)
	}
	// Copying a long code out of a page can break it over several lines.
	secret = strings.Join(strings.Fields(secret), "")
	if secret == "" {
		return "", fmt.Errorf("there's no auth code to sign in with. Get one at %s", authCodePage)
	}
	return secret, nil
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
		return credentials.Token{}, fmt.Errorf("couldn't sign in: %w", err)
	}
	token, err := credentials.ParseToken(secret)
	if err != nil {
		return credentials.Token{}, fmt.Errorf("couldn't read the sign-in that URnetwork sent: %w", err)
	}
	return token, nil
}

// checkAPIKey makes sure that a key can manage proxies before ur keeps it.
func (app *App) checkAPIKey(ctx context.Context, key string) (credentials.Token, error) {
	client, err := api.New(app.APIURL, key, app.APIOptions...)
	if err != nil {
		return credentials.Token{}, err
	}
	_, err = client.ListProxies(ctx)
	if errors.Is(err, api.ErrSignInRejected) {
		return credentials.Token{}, errors.New("URnetwork didn't accept that API key")
	}
	if err != nil {
		return credentials.Token{}, fmt.Errorf("couldn't check that API key: %w", err)
	}
	return credentials.ParseToken(key)
}

func (app *App) logoutCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Forget your sign-in on this computer",
		Long:  "Forget your sign-in on this computer. Your proxies keep working.",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			wasSignedIn, err := app.Store.Delete()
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
