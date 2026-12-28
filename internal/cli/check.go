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
	var useTCP bool
	command := &cobra.Command{
		Use:   "check <address>",
		Short: "See whether a website works from other places",
		Long: "Ask for a web page through URnetwork, and show whether it works and how long it takes. " +
			"With --locations, it asks from several places at once.\n\n" +
			"A website works if it answers with a status from 200 to 299, after any redirects. " +
			"With --tcp, ur only connects to a port, and that is enough.\n\n" +
			fmt.Sprintf("From each place, ur tries %d times. ", check.Tries) +
			"The times are the usual ones of those, without the first, which can take longer. " +
			"They include the way through URnetwork, which can be twice as long the next time, so only big differences mean something.\n\n" +
			"More than one location at once needs a Pro plan. On the Free plan, ur checks one after the other. " +
			"While it runs, `ur check` is one of the devices on your account.\n\n" +
			"If the target doesn't work from every place, ur exits with 1.",
		Example: "ur check example.com\nur check example.com --locations germany,japan,brazil\n" +
			"ur check --tcp example.com:5432 --locations 'berlin,\"atlanta, georgia\"'",
		Args: func(_ *cobra.Command, arguments []string) error {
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
			if useTCP {
				parse = check.ParseTCP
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
	addJSONFlag(command, &choices.asJSON)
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
	for group := range slices.Chunk(places, atOnce) {
		results, err := app.checkFrom(ctx, client, keeper, target, group)
		if err != nil {
			return err
		}
		checked = append(checked, results...)
	}
	if err := app.showChecks(target, checked, choices.asJSON); err != nil {
		return err
	}
	return summariseChecks(target, checked)
}

// checkFrom checks a target from some places at once.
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
	app.note("Checking %s. %s: %s.", target.Host(), label, strings.Join(names, "; "))
	link, err := keeper.connect(ctx, client, destinations)
	if err != nil {
		return nil, err
	}
	results := make([]placeCheck, len(places))
	var checking sync.WaitGroup
	for index, place := range places {
		checking.Go(func() { results[index] = app.checkThrough(ctx, target, link.exits[index], place) })
	}
	checking.Wait()
	// The result is what counts, so this doesn't make the command fail.
	if err := keeper.disconnect(ctx, link); err != nil {
		app.note("Warning: %v", err)
	}
	return results, ctx.Err()
}

// checkThrough checks a target from one place, as soon as somebody is there.
func (app *App) checkThrough(ctx context.Context, target check.Target, through *exit.Exit, place *api.Location) placeCheck {
	status, err := through.Wait(ctx)
	if err != nil {
		return placeCheck{place: place, Report: check.Report{Obstacle: err}}
	}
	result := placeCheck{place: place, countries: status.Countries}
	result.Report, err = check.Run(ctx, target, through, app.FetchOptions...)
	if err == nil && result.Outcome() == check.Unreachable {
		// It isn't the target's fault if nobody is there any more.
		if status = through.Status(); !status.IsReady && status.Problem == nil {
			err = exit.ErrNobody
		} else {
			err = status.Problem
		}
	}
	result.Obstacle = err
	return result
}

func (app *App) showChecks(target check.Target, checked []placeCheck, asJSON bool) error {
	if asJSON {
		return writeJSON(app.Stdout, newCheckOutput(target, checked))
	}
	headings := []string{"LOCATION", "CONNECT", "ANSWER", "RESULT"}
	rows := make([][]string, 0, len(checked))
	for _, result := range checked {
		typical := result.Typical()
		rows = append(rows, []string{
			result.name(), formatTook(typical.Connect), formatTook(typical.Answer), describeCheck(target, result),
		})
	}
	if target.Kind() == check.TCP { // which has nothing to wait for after the connection
		headings = slices.Delete(headings, 2, 3)
		for index, row := range rows {
			rows[index] = slices.Delete(row, 2, 3)
		}
	}
	return writeTable(app.Stdout, headings, rows)
}

func newCheckOutput(target check.Target, checked []placeCheck) checkOutput {
	output := checkOutput{Target: target.String(), Kind: target.Kind(), Succeeded: true}
	for _, result := range checked {
		typical := result.Typical()
		converted := placeCheckOutput{
			Location: placeLabel(result.place), Countries: result.countries, Result: result.Outcome(),
			StatusCode: typical.StatusCode, RedirectedTo: redirectOf(target, typical),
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
		return "not checked: " + describeProblem(result.Problem())
	case check.Unreachable:
		return describeProblem(result.Problem())
	}
	typical := result.Typical()
	words := "connected"
	if typical.StatusCode != 0 {
		words = strings.TrimSpace(strconv.Itoa(typical.StatusCode) + " " + http.StatusText(typical.StatusCode))
	}
	tries := len(result.Tries)
	if wrong := result.WrongAnswers(); wrong > 0 && wrong < tries-result.Failures() {
		words += fmt.Sprintf(" in %d of %d tries", wrong, tries)
	}
	if redirectedTo := redirectOf(target, typical); redirectedTo != "" {
		words += ", after a redirect to " + redirectedTo
	}
	if failures := result.Failures(); failures > 0 {
		words += fmt.Sprintf(", but no answer in %d of %d tries", failures, tries)
	}
	return words
}

// describeProblem says what went wrong on one line, without a capital letter, because it
// stands next to other things. Nothing went wrong if there is no problem.
func describeProblem(problem error) string {
	if problem == nil {
		return ""
	}
	return text.Printable(strings.ReplaceAll(problem.Error(), "\n", " "))
}

// redirectOf returns the website that answered in the end, if it isn't the target.
func redirectOf(target check.Target, try check.Try) string {
	if try.Host == "" || strings.EqualFold(try.Host, target.Host()) {
		return ""
	}
	return text.Printable(try.Host)
}

// summariseChecks is the error that makes the command fail when a target doesn't work
// from everywhere.
func summariseChecks(target check.Target, checked []placeCheck) error {
	failed, unchecked := 0, 0
	for _, result := range checked {
		switch result.Outcome() {
		case check.Unchecked:
			unchecked++
		case check.WrongAnswer, check.Unreachable:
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
		problems = append(problems, fmt.Errorf("the check of %s failed%s", target.Host(), from(failed)))
	}
	if unchecked > 0 {
		problems = append(problems, fmt.Errorf("ur couldn't check %s%s", target.Host(), from(unchecked)))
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
