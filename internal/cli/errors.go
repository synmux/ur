package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/fang/v2"
	"charm.land/lipgloss/v2"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/credentials"
	"github.com/synmux/ur/internal/text"
	"github.com/synmux/ur/internal/tunnel"
)

// errCancelled means that the user backed out of a prompt.
var errCancelled = errors.New("cancelled")

func isCancelled(err error) bool {
	return errors.Is(err, errCancelled) || errors.Is(err, context.Canceled)
}

// printError shows an error as one plain sentence, with what to do about it
// where ur knows.
func (app *App) printError(output io.Writer, _ fang.Styles, err error) {
	message := app.explain(err)
	if isCancelled(err) {
		_, _ = lipgloss.Fprintln(output, message)
		return
	}
	label := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Red).Render("Error:")
	_, _ = lipgloss.Fprintln(output, label, message)
}

func (app *App) explain(err error) string {
	var unknownOutcome *unconfirmedChangeError
	switch {
	case errors.As(err, &unknownOutcome):
		return sentences(err.Error())
	case isCancelled(err):
		return "Cancelled."
	case errors.Is(err, credentials.ErrNotSignedIn):
		return "You're not signed in. Run `ur login` first."
	case errors.Is(err, api.ErrSignInRejected) && app.EnvironmentToken != "":
		return "URnetwork didn't accept the token in " + tokenVariable + ". Replace it, or unset it to use your saved sign-in."
	case errors.Is(err, api.ErrSignInRejected):
		return "Your sign-in no longer works. Run `ur login` to sign in again."
	case needsPro(err):
		return needsProExplanation
	}
	return sentences(err.Error())
}

// needsProExplanation is for an account whose plan has no hosted proxies.
const needsProExplanation = "Hosted proxies are part of URnetwork's Pro plan, which your account doesn't have. " +
	"Use `ur mux` instead, which runs a proxy on this computer and works with every plan."

// needsPro reports whether something failed only because hosted proxies aren't
// part of the account's plan.
func needsPro(err error) bool {
	var refusal *api.RefusalError
	var failed *tunnel.Error
	return errors.As(err, &refusal) && refusal.HostedProxiesNeedPro() ||
		errors.As(err, &failed) && failed.Failure == tunnel.NeedsPro
}

// sentences treats every line of a message as a sentence. An error that joins
// several others has one on each line.
func sentences(message string) string {
	lines := strings.Split(strings.TrimSpace(message), "\n")
	for index, line := range lines {
		lines[index] = sentence(line)
	}
	return strings.Join(lines, "\n")
}

// sentence gives an error message a capital letter and a full stop. Messages
// can include text from the API.
func sentence(message string) string {
	message = text.Printable(message)
	first, size := utf8.DecodeRuneInString(message)
	if size == 0 {
		return ""
	}
	message = string(unicode.ToUpper(first)) + message[size:]
	if strings.ContainsRune(".!?", rune(message[len(message)-1])) {
		return message
	}
	return message + "."
}

// The commands that show whether URnetwork made a change.
const (
	listOfProxies = "ur proxy list"
	listOfDevices = "ur devices"
)

// unconfirmedChangeError is a change that URnetwork may or may not have made.
type unconfirmedChangeError struct {
	change string
	// list is the command that shows whether it did.
	list  string
	cause error
}

func (unconfirmed *unconfirmedChangeError) Error() string {
	cause := strings.TrimRight(unconfirmed.cause.Error(), ".")
	if isCancelled(unconfirmed.cause) {
		cause = "you cancelled before URnetwork answered"
	}
	return "it isn't clear whether " + unconfirmed.change + ": " + cause + ". Check with `" + unconfirmed.list + "`"
}

func (unconfirmed *unconfirmedChangeError) Unwrap() error { return unconfirmed.cause }

// failedChange says which change failed. The attempt reads like "remove X" and
// the change like "X was removed", for when URnetwork may have made it anyway. Then
// list is the command that shows whether it did.
func failedChange(err error, attempt, change, list string) error {
	var unknownOutcome *api.UnknownOutcomeError
	if errors.As(err, &unknownOutcome) {
		return &unconfirmedChangeError{change: change, list: list, cause: err}
	}
	return fmt.Errorf("couldn't %s: %w", attempt, err)
}
