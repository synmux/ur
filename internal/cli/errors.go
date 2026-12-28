package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/credentials"
	"github.com/synmux/ur/internal/text"
)

// errCancelled means that the user backed out of a prompt.
var errCancelled = errors.New("cancelled")

func isCancelled(err error) bool {
	return errors.Is(err, errCancelled) || errors.Is(err, context.Canceled)
}

// printError shows an error as one plain sentence, with what to do about it
// where ur knows.
func (app *App) printError(err error) {
	message := app.explain(err)
	if !isCancelled(err) {
		message = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Red).Render("Error:") + " " + message
	}
	_, _ = lipgloss.Fprintln(app.Stderr, message)
}

func (app *App) explain(err error) string {
	var unknownOutcome *unconfirmedChangeError
	var looseEnd *looseEndError
	switch {
	case errors.As(err, &unknownOutcome):
		return sentences(err.Error())
	case isCancelled(err) && errors.As(err, &looseEnd):
		return "Cancelled.\n" + sentences(looseEnd.Error())
	case isCancelled(err):
		return "Cancelled."
	case errors.Is(err, credentials.ErrNotSignedIn):
		return "You're not signed in. Run `ur login` first."
	case errors.Is(err, api.ErrSignInRejected) && app.EnvironmentToken != "":
		return "URnetwork didn't accept the token in " + tokenVariable + ". Replace it, or unset it to use your saved sign-in."
	case errors.Is(err, api.ErrSignInRejected):
		return "Your sign-in no longer works. Run `ur login` to sign in again."
	case needsPro(err):
		return sentence(errNeedsPro.Error())
	}
	return sentences(err.Error()) + adviseOnRetry(err)
}

// adviseOnRetry says when to try again, if URnetwork said so and its message doesn't.
func adviseOnRetry(err error) string {
	var refusal *api.RefusalError
	var failure *api.StatusError
	var wait time.Duration
	switch {
	case errors.As(err, &refusal):
		wait = refusal.RetryAfter
	case errors.As(err, &failure):
		wait = failure.RetryAfter
	}
	if wait <= 0 || strings.Contains(strings.ToLower(err.Error()), "try again") {
		return ""
	}
	return " Try again in " + describeWait(wait) + "."
}

// describeWait rounds up, because trying too early is worse than too late.
func describeWait(wait time.Duration) string {
	unit, name := time.Second, "second"
	switch {
	case wait > 90*time.Minute:
		unit, name = time.Hour, "hour"
	case wait > 90*time.Second:
		unit, name = time.Minute, "minute"
	}
	return countOf(int((wait+unit-1)/unit), name)
}

// errNeedsPro is for an account whose plan has no hosted proxies.
var errNeedsPro = errors.New("hosted proxies are part of URnetwork's Pro plan, which your account doesn't have. " +
	"Use `ur mux` instead, which runs a proxy on this computer and works with every plan")

// needsPro reports whether something failed only because hosted proxies aren't
// part of the account's plan.
func needsPro(err error) bool {
	var refusal *api.RefusalError
	return errors.As(err, &refusal) && refusal.HostedProxiesNeedPro()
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
	message = withFullStop(message)
	first, size := utf8.DecodeRuneInString(message)
	if size == 0 || startsWithName(message) {
		return message
	}
	return string(unicode.ToUpper(first)) + message[size:]
}

// startsWithName reports whether a message starts with something that is always written
// the same way: ur, or an address such as example.com.
func startsWithName(message string) bool {
	word, _, _ := strings.Cut(message, " ")
	return word == "ur" || strings.HasPrefix(word, "ur'") || strings.ContainsAny(strings.TrimRight(word, ".:,"), ".:/")
}

// withFullStop ends a message as a sentence.
func withFullStop(message string) string {
	message = text.Printable(message)
	last, size := utf8.DecodeLastRuneInString(message)
	if size == 0 || strings.ContainsRune(".!?…", last) {
		return message
	}
	return message + "."
}

// looseEndError is something that a command leaves behind and that the user should know
// about, even if they cancelled the command.
type looseEndError struct{ problem error }

func (looseEnd *looseEndError) Error() string { return looseEnd.problem.Error() }

func (looseEnd *looseEndError) Unwrap() error { return looseEnd.problem }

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
