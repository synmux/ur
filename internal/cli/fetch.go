package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/fetch"
	"github.com/synmux/ur/internal/location"
	"github.com/synmux/ur/internal/proxy"
	"github.com/synmux/ur/internal/settings"
	"github.com/synmux/ur/internal/tunnel"
)

const (
	fetchLockName = "fetch.lock"
	// Listing the proxies and creating one can each take a minute when
	// URnetwork is slow.
	longestFetchLockWait = 2 * time.Minute
	// Hosted proxies get the United States when no place is asked for. That is
	// URnetwork's choice, so it could change.
	usualBestAvailable = "usually the United States"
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
			"The first fetch from a place makes a proxy for it, and later ones use that again. " +
			"With --residential, it only comes out through home broadband and mobile connections. " +
			"That needs a Pro plan, and fails if the place has no such connection.\n\n" +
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
			for flag, value := range map[string]string{"location": choices.location, "out": choices.outputPath} {
				if command.Flags().Changed(flag) && strings.TrimSpace(value) == "" {
					return fmt.Errorf("--%s is empty", flag)
				}
			}
			return app.fetchPage(command.Context(), arguments[0], choices)
		},
	}
	command.Flags().StringVarP(&choices.location, "location", "l", "", "Where to fetch from (default: the best available)")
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
	output, err := app.openPageOutput(choices.outputPath)
	if err != nil {
		return err
	}
	defer output.discard()

	client, err := app.signedInClient(ctx)
	if err != nil {
		return err
	}
	var place *api.Location
	if choices.location != "" {
		if place, err = app.chooseLocation(ctx, client, choices.location); err != nil {
			return err
		}
	}
	used, err := app.fetchProxy(ctx, client, place, choices.residentialOnly)
	if err != nil {
		return err
	}
	if used.HTTPURL == "" {
		return missingURLError(used, "HTTP")
	}
	through, err := tunnel.NewHTTPS(used.HTTPURL, app.TunnelOptions...)
	if err != nil {
		return err
	}
	fetcher := fetch.New(through, app.FetchOptions...)

	label := location.BestAvailable + ", " + usualBestAvailable
	if place != nil {
		label = location.Label(*place)
	}
	app.note("Fetching %s. Location: %s.", address.Hostname(), describeExits(label, choices.residentialOnly))
	return app.savePage(ctx, fetcher, address, output)
}

func (app *App) savePage(ctx context.Context, fetcher *fetch.Client, address *url.URL, output *pageOutput) error {
	page, err := fetcher.Get(ctx, address)
	if err != nil {
		return err
	}
	defer func() { _ = page.Body.Close() }()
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

// fetchProxy returns the proxy that `ur fetch` keeps for a place, and makes it
// the first time. The setting for residential connections can't be changed
// later, so there is another proxy for those.
func (app *App) fetchProxy(
	ctx context.Context, client *api.Client, place *api.Location, residentialOnly bool,
) (proxy.Proxy, error) {
	records, err := client.ListProxies(ctx)
	if err != nil {
		return proxy.Proxy{}, err
	}
	if kept := proxy.FindKept(records, proxy.ForFetch, place, residentialOnly); len(kept) > 0 {
		return proxy.FromRecord(kept[0])
	}

	var made proxy.Proxy
	create := func() error {
		// Another ur may have made it while this one waited.
		records, err := client.ListProxies(ctx)
		if err != nil {
			return err
		}
		if kept := proxy.FindKept(records, proxy.ForFetch, place, residentialOnly); len(kept) > 0 {
			made, err = proxy.FromRecord(kept[0])
			return err
		}
		made, err = app.createFetchProxy(ctx, client, records, place, residentialOnly)
		return err
	}
	// Several urs that start together would otherwise make a proxy each.
	err = app.Settings.WhileLocked(ctx, fetchLockName, longestFetchLockWait, create)
	var lockError *settings.LockError
	switch {
	case errors.Is(err, settings.ErrBusy):
		return proxy.Proxy{}, errors.New("another ur is still making a proxy to fetch with. Try again in a moment")
	case errors.As(err, &lockError):
		// A spare proxy is better than no page, such as in a container without a
		// home folder.
		err = create()
	}
	return made, err
}

func (app *App) createFetchProxy(
	ctx context.Context, client *api.Client, records []api.ProxyRecord, place *api.Location, residentialOnly bool,
) (proxy.Proxy, error) {
	existing, err := proxy.FromRecords(records)
	if err != nil {
		return proxy.Proxy{}, err
	}
	wanted := proxy.NewKept(proxy.ForFetch, place, residentialOnly, existing)
	record, err := client.CreateProxy(ctx, wanted)
	if err != nil {
		return proxy.Proxy{}, failedChange(err,
			fmt.Sprintf("create %q, the proxy to fetch with", wanted.Name), fmt.Sprintf("the proxy %q was created", wanted.Name))
	}
	app.note("Created the proxy %q, which later fetches from there will use too.", wanted.Name)
	return proxy.FromRecord(record)
}
