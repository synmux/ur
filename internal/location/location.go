// Package location turns what a person types into a place that a proxy can be
// in.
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

// commonNames are names in everyday use that URnetwork's search doesn't know,
// with the country codes that they stand for.
var commonNames = map[string]string{
	"america":                  "us",
	"britain":                  "gb",
	"czech republic":           "cz",
	"great britain":            "gb",
	"holland":                  "nl",
	"korea":                    "kr",
	"macau":                    "mo",
	"turkey":                   "tr",
	"uae":                      "ae",
	"uk":                       "gb",
	"united states of america": "us",
	"usa":                      "us",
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
	labels := make([]string, 0, maximumSuggestions)
	for _, place := range places[:min(len(places), maximumSuggestions)] {
		labels = append(labels, fmt.Sprintf("%q", Label(place)))
	}
	if len(labels) == 1 {
		return labels[0]
	}
	return strings.Join(labels[:len(labels)-1], ", ") + " or " + labels[len(labels)-1]
}

// Label names a place in full, such as "Munich, Bavaria, Germany".
func Label(place api.Location) string {
	return strings.Join(labelParts(place), ", ")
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
	switch text.Fold(query) {
	case "best", "best available", "any", "anywhere":
		return true
	}
	return false
}

// countryCodeFor returns the country code that a query is or stands for, or
// nothing when it is another name.
func countryCodeFor(query string) string {
	name := foldedName(query)
	if countryCode, isCommonName := commonNames[name]; isCommonName {
		return countryCode
	}
	isLetter := func(character byte) bool { return character >= 'a' && character <= 'z' }
	// Folding also makes two letters of one character, such as ß.
	wasTyped := strings.HasSuffix(strings.ToLower(strings.TrimSpace(query)), name)
	if len(name) == 2 && isLetter(name[0]) && isLetter(name[1]) && wasTyped {
		return name
	}
	return ""
}

// Resolve finds the one place that a person means by a country code, a name, or
// a name with the places around it, such as "Atlanta, Georgia". It returns a
// *NotFoundError or an *AmbiguousError when there isn't exactly one.
func Resolve(ctx context.Context, finder Finder, query string) (api.Location, error) {
	if countryCode := countryCodeFor(query); countryCode != "" {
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

	queryParts := splitQuery(query)
	if len(queryParts) == 0 {
		return api.Location{}, &NotFoundError{Query: query}
	}
	candidates, err := finder.SearchLocations(ctx, queryParts[0])
	if err != nil {
		return api.Location{}, err
	}
	var matches []api.Location
	for _, candidate := range candidates {
		if matchesQuery(candidate, queryParts) {
			matches = append(matches, candidate)
		}
	}
	sortBySize(matches)
	if len(matches) == 0 {
		return api.Location{}, &NotFoundError{Query: query, Suggestions: closest(candidates)}
	}
	// The city of New York is inside the state of New York, so the state covers
	// both. The country and the state called Georgia have nothing in common.
	for _, match := range matches[1:] {
		if !contains(matches[0], match) {
			return api.Location{}, &AmbiguousError{Query: query, Matches: matches}
		}
	}
	return matches[0], nil
}

// Search finds the places that match a query, the closest first.
func Search(ctx context.Context, finder Finder, query string) ([]api.Location, error) {
	foldedQuery := foldedName(query)
	if countryCode := countryCodeFor(query); countryCode != "" {
		countries, err := finder.Countries(ctx)
		if err != nil {
			return nil, err
		}
		for _, country := range countries {
			if strings.EqualFold(country.CountryCode, countryCode) {
				foldedQuery = foldedName(country.Name)
			}
		}
	}
	places, err := finder.SearchLocations(ctx, foldedQuery)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(places, func(first, second api.Location) int {
		return cmp.Or(
			cmp.Compare(nameDistance(first, foldedQuery), nameDistance(second, foldedQuery)),
			cmp.Compare(first.MatchDistance, second.MatchDistance),
			cmp.Compare(sizeRank(first), sizeRank(second)),
			cmp.Compare(second.ProviderCount, first.ProviderCount),
			cmp.Compare(first.Name, second.Name),
		)
	})
	return places, nil
}

// nameDistance puts the places with exactly the wanted name first.
func nameDistance(place api.Location, foldedQuery string) int {
	if foldedName(place.Name) == foldedQuery {
		return 0
	}
	return 1
}

func splitQuery(query string) []string {
	var parts []string
	for part := range strings.SplitSeq(query, ",") {
		if part = foldedName(part); part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

// matchesQuery reports whether the place has the name in the first part of the
// query and lies in every place in the other parts.
func matchesQuery(place api.Location, queryParts []string) bool {
	placeParts := labelParts(place)
	if foldedName(placeParts[0]) != queryParts[0] {
		return false
	}
	surroundings := []string{strings.ToLower(place.CountryCode)}
	for _, part := range placeParts[1:] {
		surroundings = append(surroundings, foldedName(part))
	}
	for _, part := range queryParts[1:] {
		countryCode := countryCodeFor(part)
		if !slices.Contains(surroundings, part) &&
			(countryCode == "" || !slices.Contains(surroundings, countryCode)) {
			return false
		}
	}
	return true
}

// foldedName is the form in which names of places are compared and searched
// for. URnetwork's search knows "philippines" but not "the philippines", and
// finds "The Netherlands" and "The Hague" without their article.
func foldedName(name string) string { return strings.TrimPrefix(text.Fold(name), "the ") }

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

func sortBySize(places []api.Location) {
	slices.SortStableFunc(places, func(first, second api.Location) int {
		return cmp.Or(
			cmp.Compare(sizeRank(first), sizeRank(second)),
			cmp.Compare(second.ProviderCount, first.ProviderCount),
		)
	})
}

// closest orders search results by how near URnetwork says they are.
func closest(candidates []api.Location) []api.Location {
	ordered := slices.Clone(candidates)
	slices.SortStableFunc(ordered, func(first, second api.Location) int {
		return cmp.Or(
			cmp.Compare(first.MatchDistance, second.MatchDistance),
			cmp.Compare(sizeRank(first), sizeRank(second)),
			cmp.Compare(second.ProviderCount, first.ProviderCount),
		)
	})
	return ordered
}
