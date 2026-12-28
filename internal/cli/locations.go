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
