package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/location"
	"github.com/synmux/ur/internal/text"
)

const (
	// longestShortlist is how many near misses to offer in a picker.
	longestShortlist = 10
	// A device comes out in the user's own country when no place is asked for, and
	// in the United States when nobody is there. That is URnetwork's choice, so it
	// could change. Hosted proxies always get the United States.
	usualBestAvailable = "usually your own country"

	// freePlan is what api.Balance calls the plan that costs nothing.
	freePlan = "Free"
)

type locationOutput struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Type        api.LocationType `json:"type"`
	Label       string           `json:"label"`
	CountryCode string           `json:"country_code"`
	Providers   int              `json:"providers"`
	Stable      bool             `json:"stable"`
}

func (app *App) locationsCommand() *cobra.Command {
	var asJSON bool
	command := &cobra.Command{
		Use:   "locations [search]",
		Short: "See where your proxies can be",
		Long: "List the countries that a proxy can be in, or search for a country, region or city.\n\n" +
			"More providers means more connections to choose from. " +
			"A place that isn't stable has few of them, so a proxy there can be slow or drop out.",
		Example: "ur locations\nur locations berlin",
		RunE: func(command *cobra.Command, arguments []string) error {
			return app.showLocations(command.Context(), strings.Join(arguments, " "), asJSON)
		},
	}
	addJSONFlag(command, &asJSON)
	return command
}

func (app *App) showLocations(ctx context.Context, query string, asJSON bool) error {
	client, err := app.anonymousClient()
	if err != nil {
		return err
	}
	var places []api.Location
	if strings.TrimSpace(query) == "" {
		places, err = countriesByName(ctx, client)
	} else {
		places, err = location.Search(ctx, client, query)
	}
	if err != nil {
		return err
	}
	if asJSON {
		converted := make([]locationOutput, 0, len(places))
		for _, place := range places {
			converted = append(converted, locationOutput{
				ID: place.ID, Name: place.Name, Type: place.Type, Label: location.Label(place),
				CountryCode: place.CountryCode, Providers: place.ProviderCount, Stable: place.Stable,
			})
		}
		return writeJSON(app.Stdout, converted)
	}
	if len(places) == 0 && strings.TrimSpace(query) == "" {
		return errors.New("URnetwork lists no countries right now. Try again in a few minutes")
	}
	if len(places) == 0 {
		return &location.NotFoundError{Query: query}
	}
	rows := make([][]string, 0, len(places))
	for _, place := range places {
		rows = append(rows, []string{
			location.Label(place), text.Printable(string(place.Type)), text.Printable(strings.ToUpper(place.CountryCode)),
			strconv.Itoa(place.ProviderCount), yesOrNo(place.Stable),
		})
	}
	return writeTable(app.Stdout, []string{"LOCATION", "TYPE", "CODE", "PROVIDERS", "STABLE"}, rows)
}

func yesOrNo(condition bool) string {
	if condition {
		return "yes"
	}
	return "no"
}

func countriesByName(ctx context.Context, finder location.Finder) ([]api.Location, error) {
	countries, err := finder.Countries(ctx)
	slices.SortFunc(countries, func(first, second api.Location) int {
		return cmp.Compare(text.Fold(first.Name), text.Fold(second.Name))
	})
	return countries, err
}

// chooseLocation finds the place that the user means, asking when that isn't
// clear. A nil place means the best available.
func (app *App) chooseLocation(ctx context.Context, finder location.Finder, query string) (*api.Location, error) {
	if strings.TrimSpace(query) == "" {
		return app.pickCountry(ctx, finder)
	}
	if location.IsBestAvailable(query) {
		return nil, nil
	}
	place, err := location.Resolve(ctx, finder, query)
	if err == nil {
		return &place, nil
	}
	if !app.Interactive {
		return nil, err
	}
	var notFound *location.NotFoundError
	var ambiguous *location.AmbiguousError
	switch {
	case errors.As(err, &ambiguous):
		return app.pickPlace(ctx, fmt.Sprintf("Which %s?", text.Printable(query)), "", ambiguous.Matches)
	case errors.As(err, &notFound) && len(notFound.Suggestions) > 0:
		shortlist := notFound.Suggestions[:min(len(notFound.Suggestions), longestShortlist)]
		return app.pickPlace(ctx, "Did you mean one of these?",
			fmt.Sprintf("URnetwork has nowhere called %q right now.", text.Printable(query)), shortlist)
	}
	return nil, err
}

// addLocationsFlag gives a command the option that takes lists of places. The usage
// says what happens there.
func addLocationsFlag(command *cobra.Command, lists *[]string, usage string) {
	command.Flags().StringArrayVarP(lists, "locations", "l", nil, usage+", separated by commas (default: the best available)")
}

// splitLocationLists reads every --locations that the user gave, as one list.
func splitLocationLists(lists []string) ([]string, error) {
	var names []string
	for _, list := range lists {
		listed, err := splitLocations(list)
		if err != nil {
			return nil, err
		}
		names = append(names, listed...)
	}
	return names, nil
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

// choosePlaces finds the places that the user named, each of them once. Without any
// names, it is the best available, which is a nil place.
func (app *App) choosePlaces(ctx context.Context, client *api.Client, names []string) ([]*api.Location, error) {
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

// allowsSeveralPlaces reports whether an account can be connected to several places at
// once, which the Free plan isn't meant for. That is ur's own rule. URnetwork wouldn't
// notice. So a plan whose name ur doesn't get allows it, because a refusal could hit
// somebody who pays.
func allowsSeveralPlaces(ctx context.Context, client *api.Client) (bool, error) {
	balance, err := client.Balance(ctx)
	if err != nil {
		return false, fmt.Errorf("couldn't check your plan: %w", err)
	}
	return balance.Plan != freePlan, nil
}

// placeLabel names a place that chooseLocation found.
func placeLabel(place *api.Location) string {
	if place == nil {
		return location.BestAvailable
	}
	return location.Label(*place)
}

// describePlace names a place for ur's own connections, and says where the best
// available usually is.
func describePlace(place *api.Location) string {
	if place == nil {
		return location.BestAvailable + ", " + usualBestAvailable
	}
	return location.Label(*place)
}

func (app *App) pickCountry(ctx context.Context, finder location.Finder) (*api.Location, error) {
	if !app.Interactive {
		return nil, errors.New(
			"say where the proxy should be, such as `ur proxy create germany`, or `ur proxy create best` for the best available",
		)
	}
	countries, err := countriesByName(ctx, finder)
	if err != nil {
		return nil, err
	}
	choices := []string{location.BestAvailable}
	for _, country := range countries {
		choices = append(choices, location.Label(country))
	}
	chosen, err := app.Prompter.ChooseOne(ctx, "Where should the proxy be?",
		"Type to search. For a city, run: ur proxy create berlin", choices)
	if err != nil || chosen == 0 {
		return nil, err
	}
	return &countries[chosen-1], nil
}

func (app *App) pickPlace(ctx context.Context, title, description string, places []api.Location) (*api.Location, error) {
	choices := make([]string, 0, len(places))
	for _, place := range places {
		choices = append(choices, location.Label(place))
	}
	chosen, err := app.Prompter.ChooseOne(ctx, title, description, choices)
	if err != nil {
		return nil, err
	}
	return &places[chosen], nil
}
