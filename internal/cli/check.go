package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/check"
	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/location"
	"github.com/synmux/ur/internal/text"
)

// longestRedirect is how much of an address fits into the table. That of a page for
// signing in can go on for ever.
const longestRedirect = 80

// errNotReached is what is in the way of a place whose turn never came.
var errNotReached = errors.New("ur stopped before it got to this place")

// checkChoices are the options of `ur check`.
type checkChoices struct {
	// locations are the names that the user typed. None means the best available.
	locations []string
	asJSON    bool
}

// placeCheck is how a target did from one place.
type placeCheck struct {
	place *api.Location // nil for the best available
	// countries are where the people are who tried, as far as it is known.
	countries []string
	check.Report
}

type checkOutput struct {
	Target    string             `json:"target"`
	Kind      check.Kind         `json:"kind"`
	Succeeded bool               `json:"succeeded"`
	Locations []placeCheckOutput `json:"locations"`
}

type placeCheckOutput struct {
	Location     string        `json:"location"`
	Countries    []string      `json:"countries,omitempty"`
	Result       check.Outcome `json:"result"`
	StatusCode   int           `json:"status_code,omitempty"`
	RedirectedTo string        `json:"redirected_to,omitempty"`
	ConnectMS    *int64        `json:"connect_ms,omitempty"`
	AnswerMS     *int64        `json:"answer_ms,omitempty"`
	Problem      string        `json:"problem,omitempty"`
	Tries        []tryOutput   `json:"tries"`
}

type tryOutput struct {
	StatusCode int    `json:"status_code,omitempty"`
	ConnectMS  *int64 `json:"connect_ms,omitempty"`
	AnswerMS   *int64 `json:"answer_ms,omitempty"`
	Problem    string `json:"problem,omitempty"`
}

func (app *App) checkCommand() *cobra.Command {
	var choices checkChoices
	var lists []string
	var useTCP, usePing bool
	command := &cobra.Command{
		Use:   "check <address>",
		Short: "See whether a website works from other places",
		Long: "Ask for a web page through URnetwork, from one place or from several, " +
			"and show whether it works and how long it takes.\n\n" +
			"A website works if it answers with a status from 200 to 299, after any redirects. " +
			"With --tcp, ur only connects to a port, and that is enough. " +
			"With --ping, it sends pings, which only some of the people who share their connection can pass on. " +
			"If nobody at a place can, ur says so.\n\n" +
			fmt.Sprintf("From each place, ur tries %d times. With a page or a port, it stops after two tries without an answer. ", check.Tries) +
			"CONNECT is how long it usually took to connect, and ANSWER how long it took from the start until an answer began. " +
			"They leave out the time to connect to URnetwork itself, and the first try of a page or a port, which is slower. " +
			"They include the way through URnetwork, which can be several times as long the next time, " +
			"so only big differences mean something.\n\n" +
			"More than one location at once needs a Pro plan. On the Free plan, ur checks one after the other. " +
			"While it runs, `ur check` is one of the devices on your account.\n\n" +
			"If the target doesn't work from every place, ur exits with 1. " +
			"A single try without an answer doesn't count, because it can be the fault of the connection, but two do.",
		Example: "ur check example.com\nur check example.com --locations germany,japan,brazil\n" +
			"ur check --tcp example.com:5432 --locations 'berlin,\"atlanta, georgia\"'\nur check --ping example.com",
		Args: func(command *cobra.Command, arguments []string) error {
			if err := excludingFlags(command, "tcp", "ping"); err != nil {
				return err
			}
			switch len(arguments) {
			case 0:
				return errors.New("say what to check, such as `ur check example.com`")
			case 1:
				return nil
			}
			return fmt.Errorf(
				"ur can only check one address at a time, and doesn't know what to do with %q. "+
					"Give the places as one list, such as `ur check example.com --locations \"germany, new york\"`", arguments[1],
			)
		},
		RunE: func(command *cobra.Command, arguments []string) error {
			parse := check.ParsePage
			switch {
			case useTCP:
				parse = check.ParseTCP
			case usePing:
				parse = check.ParsePing
			}
			target, err := parse(arguments[0])
			if err != nil {
				return err
			}
			if choices.locations, err = splitLocationLists(lists); err != nil {
				return err
			}
			return app.runCheck(command.Context(), target, choices)
		},
	}
	addLocationsFlag(command, &lists, "Where to check from")
	command.Flags().BoolVar(&useTCP, "tcp", false, "Only connect to a host and port, such as example.com:5432")
	command.Flags().BoolVar(&usePing, "ping", false, "Only send pings (ICMP) to a name or an IPv4 address")
	addJSONFlag(command, &choices.asJSON)
	command.MarkFlagsMutuallyExclusive("tcp", "ping")
	return command
}

func (app *App) runCheck(ctx context.Context, target check.Target, choices checkChoices) error {
	signIn, err := app.currentSignIn()
	if err != nil {
		return err
	}
	client, signIn, err := app.clientFor(ctx, signIn)
	if err != nil {
		return err
	}
	places, err := app.choosePlaces(ctx, client, choices.locations)
	if err != nil {
		return err
	}
	atOnce := len(places)
	if atOnce > 1 {
		canConnectOften, err := allowsSeveralPlaces(ctx, client)
		if err != nil {
			return err
		}
		if !canConnectOften {
			atOnce = 1
			app.note("The Free plan is for 2 devices at a time, so ur checks one place after the other.")
		}
	}
	claim := app.claimDevice("check")
	defer claim.release()
	keeper := &deviceKeeper{app: app, claim: claim, signIn: signIn}
	var checked []placeCheck
	var stopped error // why ur didn't get to every place, if it didn't
	for group := range slices.Chunk(places, atOnce) {
		if stopped != nil {
			checked = append(checked, uncheckedPlaces(group, errNotReached)...)
			continue
		}
		var results []placeCheck
		results, stopped = app.checkFrom(ctx, client, keeper, target, group)
		checked = append(checked, results...)
	}
	isDone := func(result placeCheck) bool { return result.Outcome() != check.Unchecked }
	// What is known about some places is worth showing, although the rest is missing.
	if stopped == nil || slices.ContainsFunc(checked, isDone) {
		if err := app.showChecks(target, checked, choices.asJSON); err != nil {
			return errors.Join(stopped, err)
		}
	}
	if stopped != nil {
		return stopped
	}
	return summariseChecks(target, checked)
}

// uncheckedPlaces are the results of places that ur couldn't check.
func uncheckedPlaces(places []*api.Location, obstacle error) []placeCheck {
	results := make([]placeCheck, 0, len(places))
	for _, place := range places {
		results = append(results, placeCheck{place: place, Report: check.Report{Obstacle: obstacle}})
	}
	return results
}

// checkFrom checks a target from some places at once. It has a result for each of them,
// even if an error stopped it.
func (app *App) checkFrom(
	ctx context.Context, client *api.Client, keeper *deviceKeeper, target check.Target, places []*api.Location,
) ([]placeCheck, error) {
	names := make([]string, len(places))
	destinations := make([]exit.Destination, len(places))
	for index, place := range places {
		names[index], destinations[index] = describePlace(place), exit.Destination{Place: place}
	}
	label := "Location"
	if len(places) > 1 {
		label += "s"
	}
	patience := "usually takes 10 to 30 seconds"
	if target.Kind() == check.Ping { // because it may have to look for people who carry them
		patience = "can take up to a minute"
	}
	app.note("Checking %s, which %s. %s: %s.", target, patience, label, strings.Join(names, "; "))
	link, err := keeper.connect(ctx, client, destinations)
	if err != nil {
		return uncheckedPlaces(places, err), err
	}
	if target.Kind() == check.Ping {
		if err := keeper.addPingers(ctx, client, link, places); err != nil {
			return uncheckedPlaces(places, err), errors.Join(err, keeper.disconnect(ctx, link))
		}
	}
	results := make([]placeCheck, len(places))
	var checking sync.WaitGroup
	for index, place := range places {
		checking.Go(func() { results[index] = app.checkThrough(ctx, target, link, index, place) })
	}
	checking.Wait()
	// The result is what counts, so this doesn't make the command fail.
	if err := keeper.disconnect(ctx, link); err != nil {
		app.warn(err)
	}
	return results, ctx.Err()
}

// checkThrough checks a target from one place, as soon as somebody is there. The index is
// that of the place in the link.
func (app *App) checkThrough(ctx context.Context, target check.Target, link *deviceLink, index int, place *api.Location) placeCheck {
	through := link.exits[index]
	status, err := through.Wait(ctx)
	if err != nil {
		return placeCheck{place: place, Report: check.Report{Obstacle: err}}
	}
	result := placeCheck{place: place, countries: status.Countries}
	if target.Kind() == check.Ping {
		result.Report, err = check.RunPings(ctx, target, through, link.pingers[index])
	} else {
		result.Report, err = check.Run(ctx, target, through, app.FetchOptions...)
	}
	switch {
	case err != nil:
		result.Obstacle = err
	case result.Outcome() == check.Unreachable, result.Outcome() == check.Unsteady:
		result.Obstacle = whyNobodyCarries(through.Status())
	}
	return result
}

// whyNobodyCarries returns what is in the way of a place that worked before, or nil if
// it still works. Then, it is the target that doesn't.
func whyNobodyCarries(status exit.Status) error {
	if !status.IsReady && status.Problem == nil {
		return exit.ErrNobody
	}
	return status.Problem
}

func (app *App) showChecks(target check.Target, checked []placeCheck, asJSON bool) error {
	if asJSON {
		return writeJSON(app.Stdout, newCheckOutput(target, checked))
	}
	hasConnect, hasAnswer := target.Kind() != check.Ping, target.Kind() != check.TCP
	headings := []string{"LOCATION"}
	if hasConnect {
		headings = append(headings, "CONNECT")
	}
	if hasAnswer {
		headings = append(headings, "ANSWER")
	}
	rows := make([][]string, 0, len(checked))
	for _, result := range checked {
		typical := result.Typical()
		row := []string{result.name()}
		if hasConnect {
			row = append(row, formatTook(typical.Connect))
		}
		if hasAnswer {
			row = append(row, formatTook(typical.Answer))
		}
		rows = append(rows, append(row, describeCheck(target, result)))
	}
	return writeTable(app.Stdout, append(headings, "RESULT"), rows)
}

func newCheckOutput(target check.Target, checked []placeCheck) checkOutput {
	output := checkOutput{Target: target.String(), Kind: target.Kind(), Succeeded: true}
	for _, result := range checked {
		typical := result.Typical()
		converted := placeCheckOutput{
			Location: placeLabel(result.place), Countries: result.countries, Result: result.Outcome(),
			StatusCode: typical.StatusCode, RedirectedTo: typical.RedirectedTo,
			ConnectMS: milliseconds(typical.Connect), AnswerMS: milliseconds(typical.Answer),
			Problem: describeProblem(result.Problem()),
			Tries:   make([]tryOutput, 0, len(result.Tries)),
		}
		for _, try := range result.Tries {
			converted.Tries = append(converted.Tries, tryOutput{
				StatusCode: try.StatusCode, ConnectMS: milliseconds(try.Connect), AnswerMS: milliseconds(try.Answer),
				Problem: describeProblem(try.Problem),
			})
		}
		output.Succeeded = output.Succeeded && converted.Result == check.Works
		output.Locations = append(output.Locations, converted)
	}
	return output
}

// name is what the table calls the place. The best available has the country that
// URnetwork chose.
func (result placeCheck) name() string {
	if result.place == nil && len(result.countries) > 0 {
		return location.BestAvailable + " (" + strings.Join(result.countries, ", ") + ")"
	}
	return placeLabel(result.place)
}

// describeCheck says in a few words how a target did from a place.
func describeCheck(target check.Target, result placeCheck) string {
	switch result.Outcome() {
	case check.Unchecked:
		if len(result.Tries) > result.Failures() {
			return "not checked to the end: " + describeProblem(result.Problem())
		}
		return "not checked: " + describeProblem(result.Problem())
	case check.Unreachable:
		return describeProblem(result.Problem())
	}
	typical, tries, failures := result.Typical(), len(result.Tries), result.Failures()
	switch {
	case target.Kind() == check.TCP && failures > 0:
		return fmt.Sprintf("connected in only %d of %d tries", tries-failures, tries)
	case target.Kind() == check.TCP:
		return "connected"
	case target.Kind() == check.Ping && failures > 0:
		return fmt.Sprintf("answered only %d of %d pings", tries-failures, tries)
	case target.Kind() == check.Ping:
		return "answered"
	}
	words := strings.TrimSpace(strconv.Itoa(typical.StatusCode) + " " + http.StatusText(typical.StatusCode))
	if wrong := result.WrongAnswers(); wrong > 0 && wrong < tries-failures {
		words += fmt.Sprintf(" in %d of %d tries", wrong, tries)
	}
	if typical.RedirectedTo != "" {
		words += ", after a redirect to " + text.Truncate(text.Printable(typical.RedirectedTo), longestRedirect)
	}
	if failures > 0 {
		words += fmt.Sprintf(", but no answer in %d of %d tries", failures, tries)
	}
	return words
}

// describeProblem says what went wrong on one line, without a capital letter, because it
// stands next to other things. Nothing went wrong if there is no problem.
func describeProblem(problem error) string {
	switch {
	case problem == nil:
		return ""
	case isCancelled(problem):
		return "you cancelled"
	}
	return text.Printable(strings.ReplaceAll(problem.Error(), "\n", " "))
}

// summariseChecks is the error that makes the command fail when a target doesn't work
// from everywhere.
func summariseChecks(target check.Target, checked []placeCheck) error {
	failed, unchecked := 0, 0
	for _, result := range checked {
		switch result.Outcome() {
		case check.Unchecked:
			unchecked++
		case check.WrongAnswer, check.Unsteady, check.Unreachable:
			failed++
		case check.Works:
		}
	}
	from := func(count int) string {
		if len(checked) == 1 {
			return ""
		}
		return fmt.Sprintf(" from %d of %d places", count, len(checked))
	}
	var problems []error
	if failed > 0 {
		problems = append(problems, fmt.Errorf("the check of %s failed%s", target, from(failed)))
	}
	if unchecked > 0 {
		problems = append(problems, fmt.Errorf("ur couldn't check %s%s", target, from(unchecked)))
	}
	return errors.Join(problems...)
}

// formatTook shows how long something took, if that was measured.
func formatTook(duration time.Duration) string {
	if duration == 0 {
		return "-"
	}
	return fmt.Sprintf("%d ms", *milliseconds(duration))
}

// milliseconds returns nil for a time that wasn't measured. Anything else takes at least
// one, so that it can't look as if it wasn't.
func milliseconds(duration time.Duration) *int64 {
	if duration == 0 {
		return nil
	}
	rounded := max(duration.Round(time.Millisecond).Milliseconds(), 1)
	return &rounded
}
