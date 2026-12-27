package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/location"
	"github.com/synmux/ur/internal/mux"
	"github.com/synmux/ur/internal/proxy"
	"github.com/synmux/ur/internal/settings"
)

const (
	defaultMuxSOCKSPort = 6800
	defaultMuxHTTPPort  = 6880
	highestPort         = 65535

	// failureRepeatInterval is how soon the same failure is printed again.
	failureRepeatInterval = time.Minute
)

// muxChoices are the options of `ur mux`.
type muxChoices struct {
	// locations are the names that the user typed. None means the best
	// available.
	locations []string
	useHTTP   bool
	port      int
	fresh     bool
}

func (app *App) muxCommand() *cobra.Command {
	var choices muxChoices
	var lists []string
	command := &cobra.Command{
		Use:   "mux",
		Short: "Run a proxy on this computer that takes turns between places",
		Long: "Run a proxy on this computer that sends each new connection through another place, in a random order.\n\n" +
			"Point a program at the URL that ur shows. Every program on this computer can use it, and no other computer can. " +
			"ur makes a proxy on your account for each place, and uses it again the next time. " +
			"You can run `ur mux` several times at once. Each one has proxies of its own.\n\n" +
			"It is a SOCKS proxy unless you add --http. " +
			"With SOCKS, the connection to URnetwork isn't encrypted, so your own network can see which websites you visit. It needs a Pro plan. " +
			"With --http that connection is encrypted, and every plan has it.\n\n" +
			"While it runs, press n to replace its proxies with new ones. That briefly interrupts every connection. " +
			"Press q or Ctrl-C to stop.",
		Example: "ur mux\nur mux --locations germany,japan,iceland\nur mux --locations 'berlin,\"atlanta, georgia\"' --http\n" +
			"ur mux --port 1080 --fresh",
		Args: func(_ *cobra.Command, arguments []string) error {
			if len(arguments) == 0 {
				return nil
			}
			return fmt.Errorf(
				"ur doesn't know what to do with %q. Give the places as one list, such as `ur mux --locations \"germany, new york\"`",
				arguments[0],
			)
		},
		RunE: func(command *cobra.Command, _ []string) error {
			for _, list := range lists {
				names, err := splitLocations(list)
				if err != nil {
					return err
				}
				choices.locations = append(choices.locations, names...)
			}
			switch {
			case !command.Flags().Changed("port") && choices.useHTTP:
				choices.port = defaultMuxHTTPPort
			case !command.Flags().Changed("port"):
				choices.port = defaultMuxSOCKSPort
			case choices.port < 1 || choices.port > highestPort:
				return fmt.Errorf("--port must be a number from 1 to %d", highestPort)
			}
			return app.runMux(command.Context(), choices)
		},
	}
	command.Flags().StringArrayVarP(&lists, "locations", "l", nil, "Where to come out, separated by commas (default: the best available)")
	command.Flags().BoolVar(&choices.useHTTP, "http", false, "Be an HTTP proxy instead of a SOCKS one")
	command.Flags().IntVarP(&choices.port, "port", "p", 0, fmt.Sprintf(
		"Listen on this port, or on the next free one (default: %d, or %d with --http)", defaultMuxSOCKSPort, defaultMuxHTTPPort,
	))
	command.Flags().BoolVar(&choices.fresh, "fresh", false, "Replace the proxies from the last time with new ones")
	return command
}

// splitLocations reads a list of places. Commas separate them, except between
// double quotes, because a place can be called "Atlanta, Georgia".
func splitLocations(list string) ([]string, error) {
	var names []string
	var name strings.Builder
	isQuoted := false
	for _, character := range list + "," {
		switch {
		case character == '"':
			isQuoted = !isQuoted
		case character == ',' && !isQuoted:
			if trimmed := strings.TrimSpace(name.String()); trimmed != "" {
				names = append(names, trimmed)
			}
			name.Reset()
		default:
			name.WriteRune(character)
		}
	}
	switch {
	case isQuoted:
		return nil, errors.New("a quote in --locations has no end")
	case len(names) == 0:
		return nil, errors.New("--locations is empty")
	}
	return names, nil
}

func (app *App) runMux(ctx context.Context, choices muxChoices) error {
	signIn, err := app.currentSignIn()
	if err != nil {
		return err
	}
	client, signIn, err := app.clientFor(ctx, signIn)
	if err != nil {
		return err
	}
	places, err := app.chooseMuxPlaces(ctx, client, choices.locations)
	if err != nil {
		return err
	}
	number, release := app.claimMuxNumber()
	defer release()
	// Programs that connect while the proxies are being made have to wait.
	listeners, port, err := mux.Listen(ctx, choices.port)
	if err != nil {
		return err
	}
	running, stop := context.WithCancel(ctx)
	defer stop()
	session := newMuxSession(running, app, proxy.ForMux(number), places, choices)
	session.port, session.signIn = port, signIn
	if err := session.prepare(running, client, choices.fresh); err != nil {
		for _, listener := range listeners {
			_ = listener.Close()
		}
		return err
	}

	served := make(chan error, 1)
	go func() {
		defer stop() // there is nothing left to show
		served <- session.server.Serve(running, listeners)
	}()
	session.background.Go(func() { session.watchProxies(running) })
	err = app.showMux(running, session)
	stop()
	session.background.Wait()
	err = errors.Join(err, <-served)
	traffic := session.monitor.Status()
	app.note("Stopped after %s, with %s received and %s sent. The proxies stay on your account for the next time.",
		countOf(traffic.Total, "connection"), formatBytes(traffic.Received), formatBytes(traffic.Sent))
	return err
}

// countOf says how many there are of something.
func countOf(count int, thing string) string {
	if count == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", count, thing)
}

// chooseMuxPlaces finds the places to take turns between. A nil place is the
// best available.
func (app *App) chooseMuxPlaces(ctx context.Context, client *api.Client, names []string) ([]*api.Location, error) {
	if len(names) == 0 {
		return []*api.Location{nil}, nil
	}
	var places []*api.Location
	for _, name := range names {
		place, err := app.chooseLocation(ctx, client, name)
		var ambiguous *location.AmbiguousError
		if errors.As(err, &ambiguous) {
			return nil, fmt.Errorf(
				"%w. Put double quotes around a name that has a comma in it, such as --locations 'japan,\"atlanta, georgia\"'", err,
			)
		}
		if err != nil {
			return nil, err
		}
		isListed := slices.ContainsFunc(places, func(listed *api.Location) bool {
			return listed == place || listed != nil && place != nil && listed.ID == place.ID
		})
		if !isListed {
			places = append(places, place)
		}
	}
	return places, nil
}

// claimMuxNumber returns the lowest number that no other `ur mux` on this
// computer has, until it is released. It keeps them from replacing each other's
// proxies.
func (app *App) claimMuxNumber() (number int, release func()) {
	for number = 1; ; number++ {
		release, err := app.Settings.Claim(fmt.Sprintf("mux-%d.lock", number))
		switch {
		case err == nil:
			return number, release
		case !errors.Is(err, settings.ErrBusy):
			// Sharing proxies is better than none, such as in a container without
			// a home folder.
			return 1, func() {}
		}
	}
}

// showMux shows what goes on until the user has had enough.
func (app *App) showMux(ctx context.Context, session *muxSession) error {
	if !app.Interactive || !app.StdoutIsTerminal {
		if _, err := fmt.Fprintln(app.Stdout, session.localURL()); err != nil {
			return fmt.Errorf("couldn't print the URL: %w", err)
		}
	}
	if app.Interactive {
		return app.showMuxScreen(ctx, session)
	}
	app.note("%s", session.describePort())
	app.note("Locations: %s.", strings.Join(session.descriptions(), "; "))
	if !session.useHTTP {
		app.note("%s", unencryptedNote)
	}
	app.note("Press Ctrl-C to stop.")
	app.printMuxFailures(ctx, session)
	return nil
}

// printMuxFailures prints each failure when it is new, and now and then while it
// goes on. At the end, it looks once more, for what has just happened.
func (app *App) printMuxFailures(ctx context.Context, session *muxSession) {
	type printedFailure struct {
		count int
		at    time.Time
	}
	started := app.Now() // times without a date are from this day
	printed := map[string]printedFailure{}
	hasPlaceFailed := make([]bool, len(session.places))
	ticker := time.NewTicker(failureCheckInterval)
	defer ticker.Stop()
	for isRunning := true; isRunning; {
		select {
		case <-ticker.C:
		case <-ctx.Done():
			isRunning = false
		}
		remembered := map[string]printedFailure{}
		for _, failure := range session.monitor.Status().Failures {
			key := failure.Place + "\n" + failure.Message
			last, isKnown := printed[key]
			if !isKnown || failure.Count > last.count && app.Now().Sub(last.at) >= failureRepeatInterval {
				app.note("%s%s%s", formatTime(failure.Last, started), columnGap, describeMuxFailure(failure))
				last = printedFailure{count: failure.Count, at: app.Now()}
			}
			remembered[key] = last
		}
		printed = remembered
		for index, place := range session.rotation.Status() {
			hasFailed := place.State == mux.Failed
			if hasFailed && !hasPlaceFailed[index] {
				app.note("%s is out of use. %s Start `ur mux` again to make a new one.", place.Name, app.explain(place.Problem))
			}
			hasPlaceFailed[index] = hasFailed
		}
	}
}

// describeMuxFailure says what went wrong, where, and how often.
func describeMuxFailure(failure mux.Failure) string {
	line := failure.Message
	if failure.Place != "" {
		line = failure.Place + ": " + line
	}
	if failure.Count > 1 {
		line += fmt.Sprintf(" (%d times)", failure.Count)
	}
	return line
}
