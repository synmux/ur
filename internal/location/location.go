// Package location turns what a person types into one of the places that URnetwork can
// connect through. Hosted proxies and ur's own connections use the same places.
package location

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/text"
)

// BestAvailable is the label for letting URnetwork choose the place.
const BestAvailable = "Best available"

const maximumSuggestions = 5

// Finder looks places up. *api.Client is one.
type Finder interface {
	Countries(ctx context.Context) ([]api.Location, error)
	SearchLocations(ctx context.Context, query string) ([]api.Location, error)
}

// NotFoundError is a name that matches no place exactly.
type NotFoundError struct {
	Query string
	// Suggestions are the closest places, best first.
	Suggestions []api.Location
}

func (notFound *NotFoundError) Error() string {
	message := fmt.Sprintf("URnetwork has nowhere called %q right now", notFound.Query)
	if len(notFound.Suggestions) == 0 {
		return message + ". Run `ur locations` to see the countries"
	}
	return message + ". Did you mean " + quotedList(notFound.Suggestions) + "?"
}

// AmbiguousError is a name that several unrelated places share.
type AmbiguousError struct {
	Query   string
	Matches []api.Location
}

func (ambiguous *AmbiguousError) Error() string {
	message := fmt.Sprintf("%q is more than one place", ambiguous.Query)
	if len(ambiguous.Matches) == 0 {
		return message
	}
	return message + ". Choose one of " + quotedList(ambiguous.Matches)
}

// quotedList joins the names of the first few places. There must be at least
// one.
func quotedList(places []api.Location) string {
	labels := Labels(places)
	labels = labels[:min(len(labels), maximumSuggestions)]
	for index, label := range labels {
		labels[index] = fmt.Sprintf("%q", label)
	}
	if len(labels) == 1 {
		return labels[0]
	}
	return strings.Join(labels[:len(labels)-1], ", ") + " or " + labels[len(labels)-1]
}

// Label names a place in full, such as "Munich, Bavaria, Germany".
func Label(place api.Location) string { return WithoutNumber(OriginalLabel(place)) }

// OriginalLabel names a place in full, with the numbers that URnetwork adds to some
// names.
func OriginalLabel(place api.Location) string { return strings.Join(labelParts(place), ", ") }

// Labels names places that are shown together, so that each name means only one of them
// when somebody types it. Of two that would look the same, those with a number show it.
// A country gets its code when a place elsewhere has the same name, as in "Georgia, GE".
func Labels(places []api.Location) []string {
	timesUsed := map[string]int{}
	for _, place := range places {
		timesUsed[foldedName(Label(place))]++
	}
	labels := make([]string, 0, len(places))
	for _, place := range places {
		label := Label(place)
		if timesUsed[foldedName(label)] > 1 {
			label = OriginalLabel(place)
		}
		if place.Type == api.LocationTypeCountry && slices.ContainsFunc(places, func(other api.Location) bool {
			return isNamed(other.Name, place.Name) && !strings.EqualFold(other.CountryCode, place.CountryCode)
		}) {
			label += ", " + text.Printable(strings.ToUpper(place.CountryCode))
		}
		labels = append(labels, label)
	}
	return labels
}

func labelParts(place api.Location) []string {
	parts := []string{text.Printable(place.Name)}
	if place.Type == api.LocationTypeCity && place.Region != "" {
		parts = append(parts, text.Printable(place.Region))
	}
	if place.Type != api.LocationTypeCountry && place.Country != "" {
		parts = append(parts, text.Printable(place.Country))
	}
	return parts
}

// IsBestAvailable reports whether a person asked for no place in particular.
func IsBestAvailable(query string) bool {
	names := splitQuery(query)
	if len(names) != 1 {
		return false
	}
	switch foldedName(names[0]) {
	case "best", "best available", "any", "anywhere":
		return true
	}
	return false
}

// Resolve finds the one place that a person means by a country code, a name, or
// a name with the places around it, such as "Atlanta, Georgia". It returns a
// *NotFoundError or an *AmbiguousError when there isn't exactly one.
func Resolve(ctx context.Context, finder Finder, query string) (api.Location, error) {
	names := splitQuery(query)
	if len(names) == 0 {
		return api.Location{}, &NotFoundError{Query: query}
	}
	if countryCode := countryCodeFor(names[0]); countryCode != "" && len(names) == 1 {
		return countryWithCode(ctx, finder, countryCode, query)
	}
	candidates, err := ask(ctx, finder, names)
	if err != nil {
		return api.Location{}, err
	}
	matches := within(candidates, onlyTheName)
	if len(matches) == 0 {
		return api.Location{}, &NotFoundError{Query: query, Suggestions: closest(candidates)}
	}
	slices.SortStableFunc(matches, func(first, second candidate) int {
		return cmp.Or(
			cmp.Compare(first.distance, second.distance),
			cmp.Compare(sizeRank(first.place), sizeRank(second.place)),
			cmp.Compare(second.place.ProviderCount, first.place.ProviderCount),
		)
	})
	best := matches[0]
	// A full name, as ur shows it, means the place that has it and no other. Without
	// that, "Washington, United States" would be the city too.
	if best.distance < onlyTheName && (len(matches) == 1 || matches[1].distance > best.distance) {
		return best.place, nil
	}
	// The city of New York is inside the state of New York, so the state covers
	// both. The country and the state called Georgia have nothing in common.
	for _, match := range matches[1:] {
		if !contains(best.place, match.place) {
			return api.Location{}, &AmbiguousError{Query: query, Matches: placesOf(matches)}
		}
	}
	return best.place, nil
}

// Search finds the places that match a query, the closest first. The first name in the
// query can be misspelt, but the places after it are understood as Resolve does. It
// returns a *NotFoundError when there is no such place.
func Search(ctx context.Context, finder Finder, query string) ([]api.Location, error) {
	names := splitQuery(query)
	if len(names) == 0 {
		return nil, &NotFoundError{Query: query}
	}
	if countryCode := countryCodeFor(names[0]); countryCode != "" && len(names) == 1 {
		country, err := countryWithCode(ctx, finder, countryCode, query)
		if err != nil {
			return nil, err
		}
		names[0] = country.Name
	}
	candidates, err := ask(ctx, finder, names)
	if err != nil {
		return nil, err
	}
	matches := within(candidates, anotherName)
	if len(matches) == 0 {
		return nil, &NotFoundError{Query: query, Suggestions: closest(candidates)}
	}
	slices.SortStableFunc(matches, func(first, second candidate) int {
		return cmp.Or(
			cmp.Compare(first.distance, second.distance),
			cmp.Compare(first.place.MatchDistance, second.place.MatchDistance),
			cmp.Compare(sizeRank(first.place), sizeRank(second.place)),
			cmp.Compare(second.place.ProviderCount, first.place.ProviderCount),
			cmp.Compare(first.place.Name, second.place.Name),
		)
	})
	return placesOf(matches), nil
}

// countryWithCode returns the country with a code. The query is for the *NotFoundError
// when URnetwork has nobody there.
func countryWithCode(ctx context.Context, finder Finder, countryCode, query string) (api.Location, error) {
	countries, err := finder.Countries(ctx)
	if err != nil {
		return api.Location{}, err
	}
	for _, country := range countries {
		if strings.EqualFold(country.CountryCode, countryCode) {
			return country, nil
		}
	}
	return api.Location{}, &NotFoundError{Query: query}
}

// candidate is a place that URnetwork found for a query.
type candidate struct {
	place    api.Location
	distance int
}

// These are how far a candidate can be from what a person typed, the nearest first.
const (
	fullName              = iota // all that OriginalLabel shows was typed
	fullNameWithoutNumber        // all that Label shows was typed
	onlyTheName                  // the name fits, and so do any places around it
	anotherName                  // only the places around it fit
	anotherArea                  // it isn't where the query says
)

// ask searches for what the names in a query can mean, and returns each place that
// URnetwork finds once.
func ask(ctx context.Context, finder Finder, names []string) ([]candidate, error) {
	var candidates []candidate
	search := func(query string, reading []string) error {
		places, err := finder.SearchLocations(ctx, searchName(query))
		for _, place := range places {
			found := candidate{place: place, distance: distanceFrom(reading, place)}
			index := slices.IndexFunc(candidates, func(known candidate) bool { return known.place.ID == place.ID })
			if index < 0 {
				candidates = append(candidates, found)
				continue
			}
			candidates[index].distance = min(candidates[index].distance, found.distance)
		}
		return err
	}
	for _, reading := range readingsOf(names) {
		if err := search(reading[0], reading); err != nil {
			return nil, err
		}
	}
	// URnetwork allows for more mistakes in a longer query. It finds Berlin with "berln,
	// germany", but not with "berln".
	if len(names) > 1 && len(within(candidates, anotherName)) == 0 {
		if err := search(strings.Join(names, ", "), names); err != nil {
			return nil, err
		}
	}
	return candidates, nil
}

func distanceFrom(reading []string, place api.Location) int {
	parts := labelParts(place)
	switch {
	case !liesIn(place, reading[1:]):
		return anotherArea
	case !isNamed(place.Name, reading[0]):
		return anotherName
	case isFullName(parts, reading, foldedName):
		return fullName
	case isFullName(parts, reading, func(part string) string { return foldedName(WithoutNumber(part)) }):
		return fullNameWithoutNumber
	}
	return onlyTheName
}

// within returns the candidates up to a distance.
func within(candidates []candidate, farthest int) []candidate {
	var near []candidate
	for _, known := range candidates {
		if known.distance <= farthest {
			near = append(near, known)
		}
	}
	return near
}

func placesOf(candidates []candidate) []api.Location {
	places := make([]api.Location, 0, len(candidates))
	for _, known := range candidates {
		places = append(places, known.place)
	}
	return places
}

// isFullName reports whether the reading has every part of a label. A single name isn't
// enough, because other places can have the name of a country.
func isFullName(parts, reading []string, fold func(string) string) bool {
	return len(reading) > 1 && slices.EqualFunc(parts, reading, func(part, typed string) bool {
		return fold(part) == foldedName(typed)
	})
}

// liesIn reports whether the place is inside every one of the named places.
func liesIn(place api.Location, surroundings []string) bool {
	for _, name := range surroundings {
		isAround := func(part string) bool { return isNamed(part, name) }
		if countryCode := countryCodeFor(name); countryCode != "" && strings.EqualFold(countryCode, place.CountryCode) {
			continue
		}
		if !slices.ContainsFunc(labelParts(place)[1:], isAround) && !isInState(place, name) {
			return false
		}
	}
	return true
}

// isInState reports whether the place is a city in the state of the United States that
// has the code.
func isInState(place api.Location, code string) bool {
	state, isState := stateNames[foldedName(code)]
	return isState && place.Type == api.LocationTypeCity && strings.EqualFold(place.CountryCode, "us") && isNamed(place.Region, state)
}

// contains reports whether the inner place lies in the outer one.
func contains(outer, inner api.Location) bool {
	if outer.ID == "" {
		return false
	}
	return outer.ID == inner.ID || outer.ID == inner.RegionLocationID || outer.ID == inner.CountryLocationID
}

func sizeRank(place api.Location) int {
	switch place.Type {
	case api.LocationTypeCountry:
		return 0
	case api.LocationTypeRegion:
		return 1
	default:
		return 2
	}
}

// closest orders the places that URnetwork found by how near they are to what was typed:
// first those that are where the query says, and then by what URnetwork says.
func closest(candidates []candidate) []api.Location {
	ordered := slices.Clone(candidates)
	slices.SortStableFunc(ordered, func(first, second candidate) int {
		return cmp.Or(
			cmp.Compare(first.distance, second.distance),
			cmp.Compare(first.place.MatchDistance, second.place.MatchDistance),
			cmp.Compare(sizeRank(first.place), sizeRank(second.place)),
			cmp.Compare(second.place.ProviderCount, first.place.ProviderCount),
		)
	})
	return placesOf(ordered)
}
