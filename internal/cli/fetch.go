package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/fetch"
)

// fetchChoices are the options of `ur fetch`.
type fetchChoices struct {
	location        string
	residentialOnly bool
	outputPath      string
}

func (app *App) fetchCommand() *cobra.Command {
	var choices fetchChoices
	command := &cobra.Command{
		Use:   "fetch <address>",
		Short: "Fetch a web page through URnetwork",
		Long: "Fetch a web page or a file through URnetwork, and print it.\n\n" +
			"It comes out of the best available place, which is " + usualBestAvailable + ", unless you choose one with --location. " +
			"With --residential, it only comes out through home broadband and mobile connections. " +
			"That needs a Pro plan, and fails if the place has no such connection.\n\n" +
			"Each fetch connects to URnetwork anew, which takes a few seconds. " +
			"Until it is done, `ur fetch` is one of the devices on your account.\n\n" +
			"With --out, a file that is already there is only replaced once the whole page has arrived. " +
			"Only the page goes to standard output. Everything else goes to standard error.\n\n" +
			"If the website answers with an error, such as 404, ur exits with 1. It still prints the page that came with the error, but --out doesn't save it.",
		Example: "ur fetch example.com\nur fetch https://example.com/photo.jpg --out photo.jpg\n" +
			"ur fetch example.com --location \"new york\"\nur fetch example.com --location japan --residential",
		Args: func(_ *cobra.Command, arguments []string) error {
			switch len(arguments) {
			case 0:
				return errors.New("say what to fetch, such as `ur fetch example.com`")
			case 1:
				return nil
			}
			return fmt.Errorf(
				"ur can only fetch one address at a time, and doesn't know what to do with %q. "+
					"Put quotes around a place that has a space in its name", arguments[1],
			)
		},
		RunE: func(command *cobra.Command, arguments []string) error {
			for flag, value := range map[string]string{locationFlag: choices.location, "out": choices.outputPath} {
				if command.Flags().Changed(flag) && strings.TrimSpace(value) == "" {
					return fmt.Errorf("--%s is empty", flag)
				}
			}
			return app.fetchPage(command.Context(), arguments[0], choices)
		},
	}
	acceptBothSpellings(command, locationFlag)
	command.Flags().StringVarP(&choices.location, locationFlag, "l", "", "Where to fetch from (default: the best available)")
	command.Flags().BoolVar(&choices.residentialOnly, "residential", false, "Only use home and mobile connections (needs a Pro plan)")
	command.Flags().StringVarP(&choices.outputPath, "out", "o", "", "Save the page to a file instead of printing it")
	completeFiles := func(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return nil, cobra.ShellCompDirectiveDefault
	}
	if err := command.RegisterFlagCompletionFunc("out", completeFiles); err != nil {
		panic(err) // the flag is defined above
	}
	return command
}

func (app *App) fetchPage(ctx context.Context, typedAddress string, choices fetchChoices) error {
	address, err := fetch.ParseAddress(typedAddress)
	if err != nil {
		return err
	}
	// A file that can't be written should be known before anything is fetched.
	output, err := app.openPageOutput(ctx, choices.outputPath)
	if err != nil {
		return err
	}
	defer output.discard()

	signIn, err := app.currentSignIn()
	if err != nil {
		return err
	}
	client, signIn, err := app.clientFor(ctx, signIn)
	if err != nil {
		return err
	}
	var place *api.Location
	if choices.location != "" {
		if place, err = app.chooseLocation(ctx, client, choices.location); err != nil {
			return err
		}
	}
	claim := app.claimDevice("fetch")
	defer claim.release()
	keeper := &deviceKeeper{app: app, claim: claim, signIn: signIn}
	app.note("Connecting to URnetwork. Location: %s.", describeExits(describePlace(place), choices.residentialOnly))
	link, err := keeper.connect(ctx, client, []exit.Destination{{Place: place, ResidentialOnly: choices.residentialOnly}})
	if err != nil {
		return err
	}
	fetchError := app.fetchThrough(ctx, link.exits[0], place, address, output)
	// The page is what counts, so this doesn't make the command fail.
	if err := keeper.disconnect(ctx, link); err != nil {
		app.warn(err)
	}
	return fetchError
}

// adviseOnWait adds what to do about a place where nobody can carry connections.
func adviseOnWait(problem error) error {
	switch {
	case errors.Is(problem, exit.ErrNobody), errors.Is(problem, exit.ErrNoHomes), errors.Is(problem, exit.ErrNoAnswer):
		return fmt.Errorf("%w. Try again in a minute, or choose another place", problem)
	case errors.Is(problem, exit.ErrTooOften):
		return fmt.Errorf("%w. Try again in a minute", problem)
	}
	return problem
}

// fetchThrough fetches a page as soon as somebody is there to carry it.
func (app *App) fetchThrough(
	ctx context.Context, through *exit.Exit, place *api.Location, address *url.URL, output *pageOutput,
) error {
	status, err := through.Wait(ctx)
	if err != nil {
		return adviseOnWait(err)
	}
	origin := ""
	if place == nil && len(status.Countries) > 0 {
		origin = " from " + strings.Join(status.Countries, ", ")
	}
	app.note("Fetching %s%s.", address.Hostname(), origin)
	return app.savePage(ctx, fetch.New(through, app.FetchOptions...), address, output)
}

func (app *App) savePage(ctx context.Context, fetcher *fetch.Client, address *url.URL, output *pageOutput) error {
	page, err := fetcher.Get(ctx, address)
	if err != nil {
		return err
	}
	defer func() { _ = page.Body.Close() }()
	if page.LostEncryption {
		app.warn(errors.New("the website led to an address that starts with http://, so others could read the page on its way"))
	}
	if !page.Succeeded() && output.isFile() {
		return fmt.Errorf("%s, so nothing was saved to %s", describeAnswer(page), output.path)
	}
	size, err := output.write(page.Body)
	if !page.Succeeded() {
		return errors.Join(errors.New(describeAnswer(page)), err)
	}
	if err != nil {
		return err
	}
	if output.isFile() {
		app.note("Saved %s to %s.", formatBytes(size), output.path)
	}
	return nil
}

// describeAnswer says which HTTP status a website answered with.
func describeAnswer(page *fetch.Page) string {
	answer := fmt.Sprintf("the website at %s answered with HTTP %d", page.Host, page.StatusCode)
	if meaning := http.StatusText(page.StatusCode); meaning != "" {
		answer += " (" + meaning + ")"
	}
	return answer
}
