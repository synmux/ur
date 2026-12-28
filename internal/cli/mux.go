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
	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/location"
	"github.com/synmux/ur/internal/mux"
)

const (
	defaultMuxSOCKSPort = 6800
	defaultMuxHTTPPort  = 6880
	highestPort         = 65535

	// failureRepeatInterval is how soon the same failure is printed again.
	failureRepeatInterval = time.Minute

	// freePlan is what api.Balance calls the plan that costs nothing.
	freePlan = "Free"
)

// muxChoices are the options of `ur mux`.
type muxChoices struct {
	// locations are the names that the user typed. None means the best
	// available.
	locations []string
	useHTTP   bool
	port      int
}

func (app *App) muxCommand() *cobra.Command {
	var choices muxChoices
	var lists []string
	command := &cobra.Command{
		Use:   "mux",
		Short: "Run a proxy on this computer that takes turns between places",
		Long: "Run a proxy on this computer that sends each new connection through another place, in a random order.\n\n" +
			"Point a program at the URL that ur shows. Every program on this computer can use it, and no other computer can. " +
			"It works with every plan, but more than one location needs Pro. " +
			"You can run `ur mux` several times at once.\n\n" +
			"It is a SOCKS proxy, which carries UDP too, unless you add --http. " +
			"Either way, the connection to URnetwork is encrypted. " +
			"While `ur mux` runs, it is one of the devices on your account.\n\n" +
			"Press n to get other addresses in the same places. That briefly interrupts every connection. " +
			"Press q or Ctrl-C to stop.",
		Example: "ur mux\nur mux --locations germany,japan,iceland\nur mux --locations 'berlin,\"atlanta, georgia\"' --http\n" +
			"ur mux --port 1080",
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
	if err := checkPlanForPlaces(ctx, client, len(places)); err != nil {
		return err
	}
	claim := app.claimDevice("mux")
	defer claim.release()
	// Programs that connect before a place is ready have to wait.
	listeners, port, err := mux.Listen(ctx, choices.port)
	if err != nil {
		return err
	}
	running, stop := context.WithCancel(ctx)
	defer stop()
	session := newMuxSession(running, app, &deviceKeeper{app: app, claim: claim, signIn: signIn}, places, choices)
	session.port = port
	if err := session.start(running, client); err != nil {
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
	session.background.Go(func() { session.watchPlaces(running) })
	session.background.Go(func() { session.watchDevice(running) })
	err = app.showMux(running, session)
	stop()
	session.background.Wait()
	err = errors.Join(err, <-served)
	traffic := session.monitor.Status()
	app.note("Stopped after %s, with %s received and %s sent.",
		countOf(traffic.Total, "connection"), formatBytes(traffic.Received), formatBytes(traffic.Sent))
	return errors.Join(err, session.end(ctx))
}

// checkPlanForPlaces refuses several places on the Free plan. That is ur's own rule,
// to stay within what the plan is meant for. URnetwork wouldn't notice. So a plan
// whose name ur doesn't get isn't refused, because that could hit somebody who pays.
func checkPlanForPlaces(ctx context.Context, client *api.Client, count int) error {
	if count == 1 {
		return nil
	}
	balance, err := client.Balance(ctx)
	if err != nil {
		return fmt.Errorf("couldn't check your plan: %w", err)
	}
	if balance.Plan != freePlan {
		return nil
	}
	return errors.New("more than one location needs URnetwork's Pro plan. ur connects once for each location, " +
		"and the Free plan is for 2 devices at a time. Choose one location, or see https://ur.io/products")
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
	app.note("Press Ctrl-C to stop.")
	app.printMuxEvents(ctx, session)
	return nil
}

// printMuxEvents prints when a place becomes ready or stops working. It prints each
// failure when it is new, and now and then while it goes on. At the end, it looks
// once more, for what has just happened.
func (app *App) printMuxEvents(ctx context.Context, session *muxSession) {
	type printedFailure struct {
		count int
		at    time.Time
	}
	started := app.Now() // times without a date are from this day
	printed := map[string]printedFailure{}
	described := make([]string, len(session.places))
	ticker := time.NewTicker(failureCheckInterval)
	defer ticker.Stop()
	for isRunning := true; isRunning; {
		select {
		case <-ticker.C:
		case <-ctx.Done():
			isRunning = false
		}
		shown := session.snapshot()
		for index, place := range shown.places {
			kind, line := app.describeMuxPlace(place)
			if kind != "" && kind != described[index] {
				app.note("%s", line)
				described[index] = kind
			}
		}
		remembered := map[string]printedFailure{}
		for _, failure := range shown.traffic.Failures {
			key := failure.Place + "\n" + failure.Message
			last, isKnown := printed[key]
			if !isKnown || failure.Count > last.count && app.Now().Sub(last.at) >= failureRepeatInterval {
				app.note("%s%s%s", formatTime(failure.Last, started), columnGap, describeMuxFailure(failure))
				last = printedFailure{count: failure.Count, at: app.Now()}
			}
			remembered[key] = last
		}
		printed = remembered
	}
}

// describeMuxPlace says in a line how a place is doing. The kind is the same for
// lines that aren't worth another one, and empty for a place that is connecting.
func (app *App) describeMuxPlace(place muxPlace) (kind, line string) {
	switch {
	case place.State == mux.Changing:
		return "", ""
	case errors.Is(place.Problem, errDeviceRemoved):
		return "removed", place.Name + " is out of use. " + app.explain(place.Problem) + " Start `ur mux` again to connect again."
	case place.State == mux.Failed:
		return "failed", place.Name + " is out of use. " + app.explainPlace(place.Problem)
	case place.Problem != nil:
		return "doubtful", place.Name + " is ready, but connections may fail. " + app.explain(place.Problem)
	case place.where != "":
		return "ready", place.Name + " is ready, in " + place.where + "."
	}
	return "ready", place.Name + " is ready."
}

// explainPlace says why a place is out of use. Some reasons sound more final than
// they are.
func (app *App) explainPlace(problem error) string {
	explanation := app.explain(problem)
	for _, passing := range []error{exit.ErrNobody, exit.ErrNoAnswer, exit.ErrTooOften} {
		if errors.Is(problem, passing) {
			return strings.TrimSuffix(explanation, ".") + ", but ur keeps trying."
		}
	}
	return explanation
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
