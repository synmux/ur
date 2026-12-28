package location_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/location"
)

// recordedFinder answers with what the real API answered in December 2026.
type recordedFinder struct {
	test *testing.T
}

func (finder recordedFinder) read(name string) []api.Location {
	finder.test.Helper()
	contents, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		finder.test.Fatal(err)
	}
	var recorded struct {
		Locations []api.Location `json:"locations"`
	}
	if err := json.Unmarshal(contents, &recorded); err != nil {
		finder.test.Fatal(err)
	}
	return recorded.Locations
}

func (finder recordedFinder) Countries(context.Context) ([]api.Location, error) {
	return finder.read("countries"), nil
}

func (finder recordedFinder) SearchLocations(_ context.Context, query string) ([]api.Location, error) {
	return finder.read("search-" + strings.ReplaceAll(query, " ", "-")), nil
}

// everything finds all the places that it has, whatever the search is. So the tests see
// what ur makes of them, and not how well URnetwork searches.
type everything []api.Location

func (finder everything) Countries(context.Context) ([]api.Location, error) {
	var countries []api.Location
	for _, place := range finder {
		if place.Type == api.LocationTypeCountry {
			countries = append(countries, place)
		}
	}
	return countries, nil
}

func (finder everything) SearchLocations(context.Context, string) ([]api.Location, error) {
	return slices.Clone(finder), nil
}

// recordedPlaces are the places of every recording: all the countries, and those with
// awkward names.
func recordedPlaces(test *testing.T) everything {
	test.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	if err != nil || len(files) == 0 {
		test.Fatalf("there are no recordings: %v", err)
	}
	places := map[string]api.Location{}
	for _, file := range files {
		for _, place := range (recordedFinder{test}).read(strings.TrimSuffix(filepath.Base(file), ".json")) {
			place.MatchDistance = 0
			places[place.ID] = place
		}
	}
	return slices.SortedFunc(maps.Values(places), func(first, second api.Location) int {
		return strings.Compare(first.ID, second.ID)
	})
}

func TestResolve(test *testing.T) {
	for query, want := range map[string]string{
		"DE":                          "Germany",
		"uk":                          "United Kingdom",
		"USA":                         "United States",
		"the uk":                      "United Kingdom",
		"The US":                      "United States",
		"turkey":                      "Türkiye",
		"netherlands":                 "The Netherlands",
		"The Netherlands":             "The Netherlands",
		"new york":                    "New York, United States",
		"New York, New York":          "New York, New York, United States",
		"new york, usa":               "New York, United States",
		"georgia, us":                 "Georgia, United States",
		"georgia, the usa":            "Georgia, United States",
		"georgia, ge":                 "Georgia",
		"georgia, United States":      "Georgia, United States",
		"sao paulo":                   "São Paulo, Brazil",
		"São Paulo, São Paulo,Brazil": "São Paulo, São Paulo, Brazil",
	} {
		place, err := location.Resolve(context.Background(), recordedFinder{test}, query)
		if err != nil {
			test.Errorf("Resolve(%q): %v", query, err)
			continue
		}
		if got := location.Label(place); got != want {
			test.Errorf("Resolve(%q) = %q, want %q", query, got, want)
		}
	}
}

func TestResolveAsksWhichGeorgia(test *testing.T) {
	_, err := location.Resolve(context.Background(), recordedFinder{test}, "Georgia")
	var ambiguous *location.AmbiguousError
	if !errors.As(err, &ambiguous) || len(ambiguous.Matches) != 2 {
		test.Fatalf("error = %v, want both Georgias", err)
	}
	// The country's name alone would give the same error again.
	if want := `"Georgia" is more than one place. Choose one of "Georgia, GE" or "Georgia, United States"`; err.Error() != want {
		test.Errorf("error = %q\nwant %q", err, want)
	}
}

func TestEveryNameThatIsShownCanBeTyped(test *testing.T) {
	finder := recordedPlaces(test)
	for _, place := range finder {
		label := location.Label(place)
		if strings.Contains(label, "geoname") {
			test.Errorf("%q has a number that nobody can type", label)
		}
		found, err := location.Resolve(context.Background(), finder, label)
		var ambiguous *location.AmbiguousError
		if errors.As(err, &ambiguous) {
			// Then the name that the error offers has to work.
			index := slices.IndexFunc(ambiguous.Matches, func(match api.Location) bool { return match.ID == place.ID })
			if index < 0 {
				test.Errorf("%q isn't among its own matches: %v", label, err)
				continue
			}
			offered := location.Labels(ambiguous.Matches)[index]
			if offered == label || !strings.Contains(err.Error(), fmt.Sprintf("%q", offered)) {
				test.Errorf("%q gives an error that doesn't help: %v", label, err)
			}
			label = offered
			found, err = location.Resolve(context.Background(), finder, label)
		}
		if err != nil || found.ID != place.ID {
			test.Errorf("Resolve(%q) = the %s %q, %v, want the %s", label, found.Type, location.Label(found), err, place.Type)
		}
	}
}

func TestResolveOrdinaryNames(test *testing.T) {
	finder := recordedPlaces(test)
	for query, want := range map[string]string{
		// Commas at the end
		"uk,": "United Kingdom", "de, ": "Germany", ",berlin,": "Berlin, State of Berlin, Germany",
		// Full stops
		"u.k.": "United Kingdom", "U.S.": "United States", "u.s.a.": "United States", "berlin, d.e.": "Berlin, State of Berlin, Germany",
		"st louis": "St. Louis, Missouri, United States", "St. Louis": "St. Louis, Missouri, United States", "bogota dc": "Bogota D.C., Colombia",
		// Letters with a stroke, and two letters in one
		"wroclaw": "Wrocław, Lower Silesia, Poland", "Slupsk": "Słupsk, Pomerania, Poland", "sogne": "Søgne, Agder, Norway",
		"dak nong province": "Đăk Nông Province, Vietnam", "peissenberg": "Peißenberg, Bavaria, Germany",
		// Numbers
		"san jose": "San Jose, California, United States", "San Jose (geoname 5392171)": "San Jose, California, United States",
		// Other names of countries
		"republic of korea": "South Korea", "russian federation": "Russia", "Viet Nam": "Vietnam", "macedonia": "North Macedonia",
		"bosnia": "Bosnia and Herzegovina", "bosnia & herzegovina": "Bosnia and Herzegovina", "emirates": "United Arab Emirates",
		"Deutschland": "Germany", "brasil": "Brazil", "berlin, deutschland": "Berlin, State of Berlin, Germany",
		// Other names of cities
		"New York City": "New York, New York, United States", "nyc": "New York, New York, United States",
		"new york city, usa": "New York, New York, United States",
		"washington dc":      "Washington, District of Columbia, United States", "Washington D.C.": "Washington, District of Columbia, United States",
		"bangalore": "Bengaluru, Karnataka, India", "bombay, india": "Mumbai, Maharashtra, India", "kiev": "Kyiv, Kyiv City, Ukraine",
		"København": "Copenhagen, Capital Region, Denmark", "Köln": "Cologne, North Rhine-Westphalia, Germany",
		"lisboa": "Lisbon, Portugal", "milano": "Milan, Lombardy, Italy", "münchen": "Munich, Bavaria, Germany", "praha": "Prague, Czechia",
		"roma": "Rome, Lazio, Italy", "warszawa": "Warsaw, Mazovia, Poland", "wien": "Vienna, Austria",
		// States of the United States
		"atlanta, ga": "Atlanta, Georgia, United States", "Los Angeles, CA": "Los Angeles, California, United States",
		"kansas city, mo": "Kansas City, Missouri, United States", "kansas city, ks, usa": "Kansas City, Kansas, United States",
		"washington, dc": "Washington, District of Columbia, United States", "washington, d.c.": "Washington, District of Columbia, United States",
		"new york, ny": "New York, New York, United States",
		// The same letters are the code of a country
		"vancouver, ca": "Vancouver, British Columbia, Canada", "london, ca": "London, Ontario, Canada", "cologne, de": "Cologne, North Rhine-Westphalia, Germany",
	} {
		place, err := location.Resolve(context.Background(), finder, query)
		if err != nil {
			test.Errorf("Resolve(%q): %v", query, err)
			continue
		}
		if got := location.Label(place); got != want {
			test.Errorf("Resolve(%q) = %q, want %q", query, got, want)
		}
		found, err := location.Search(context.Background(), finder, query)
		if err != nil || len(found) == 0 || found[0].ID != place.ID {
			test.Errorf("Search(%q) = %v, %v, want %q first", query, location.Labels(found), err, want)
		}
	}
}

func TestCodesOfStatesAreForTheUnitedStates(test *testing.T) {
	finder := append(recordedPlaces(test), api.Location{
		ID: "1", Type: api.LocationTypeCity, Name: "Berkovitsa", Region: "Montana", Country: "Bulgaria", CountryCode: "bg",
	})
	for _, query := range []string{"munich, ca", "london, ga", "atlanta, ca", "berkovitsa, mt"} {
		found, err := location.Resolve(context.Background(), finder, query)
		var notFound *location.NotFoundError
		if !errors.As(err, &notFound) {
			test.Errorf("Resolve(%q) = %q, %v, want nothing", query, location.Label(found), err)
		}
	}
}

// A place that has the name itself isn't hidden by the one that usually has it.
func TestOtherNamesOfCitiesHideNothing(test *testing.T) {
	finder := everything{
		{ID: "1", Type: api.LocationTypeCity, Name: "Rome", Region: "Lazio", Country: "Italy", CountryCode: "it"},
		{ID: "2", Type: api.LocationTypeCity, Name: "Roma", Region: "Texas", Country: "United States", CountryCode: "us"},
	}
	for query, want := range map[string]string{"roma, texas": "2", "Roma, Texas, United States": "2", "roma, italy": "1"} {
		if place, err := location.Resolve(context.Background(), finder, query); err != nil || place.ID != want {
			test.Errorf("Resolve(%q) = %q, %v, want %q", query, place.ID, err, want)
		}
	}
	_, err := location.Resolve(context.Background(), finder, "roma")
	var ambiguous *location.AmbiguousError
	if !errors.As(err, &ambiguous) || len(ambiguous.Matches) != 2 {
		test.Errorf("error = %v, want both", err)
	}
	// Both names are searched for, and each place is listed once.
	if places, err := location.Search(context.Background(), finder, "roma"); err != nil || len(places) != 2 {
		test.Errorf("Search = %q, %v, want both", location.Labels(places), err)
	}
}

func TestNumbersTellPlacesApart(test *testing.T) {
	city := func(placeID, name string) api.Location {
		return api.Location{ID: placeID, Type: api.LocationTypeCity, Name: name, Region: "California", Country: "United States", CountryCode: "us"}
	}
	region := api.Location{ID: "3", Type: api.LocationTypeRegion, Name: "San Jose (geoname 33)", Country: "United States", CountryCode: "us"}
	plain, first, second := city("0", "San Jose"), city("1", "San Jose (geoname 11)"), city("2", "San Jose (geoname 22)")
	for name, testCase := range map[string]struct {
		places everything
		labels []string
	}{
		"one with a number": {
			places: everything{first}, labels: []string{"San Jose, California, United States"},
		},
		"one with and one without": {
			places: everything{plain, first},
			labels: []string{"San Jose, California, United States", "San Jose (geoname 11), California, United States"},
		},
		"both with": {
			places: everything{first, second},
			labels: []string{"San Jose (geoname 11), California, United States", "San Jose (geoname 22), California, United States"},
		},
		"a region with": {
			places: everything{plain, region},
			labels: []string{"San Jose, California, United States", "San Jose, United States"},
		},
	} {
		test.Run(name, func(test *testing.T) {
			labels := location.Labels(testCase.places)
			if !slices.Equal(labels, testCase.labels) {
				test.Fatalf("labels = %q, want %q", labels, testCase.labels)
			}
			for index, label := range labels {
				place, err := location.Resolve(context.Background(), testCase.places, label)
				if err != nil || place.ID != testCase.places[index].ID {
					test.Errorf("Resolve(%q) = %q, %v, want %q", label, place.ID, err, testCase.places[index].ID)
				}
			}
		})
	}
	_, err := location.Resolve(context.Background(), everything{first, second}, "san jose, california, united states")
	var ambiguous *location.AmbiguousError
	if !errors.As(err, &ambiguous) || !strings.Contains(err.Error(), "geoname 11") || !strings.Contains(err.Error(), "geoname 22") {
		test.Errorf("error = %v, want one that tells the two apart", err)
	}
	if got, want := location.OriginalLabel(first), "San Jose (geoname 11), California, United States"; got != want {
		test.Errorf("OriginalLabel = %q, want %q", got, want)
	}
}

func TestResolveSuggestsNearMisses(test *testing.T) {
	for query, want := range map[string]string{
		"germny":   "Germany",
		"atlantis": "Atlanta, Georgia, United States",
		// URnetwork finds nothing near this without the country.
		"berln, germany": "State of Berlin, Germany",
	} {
		_, err := location.Resolve(context.Background(), recordedFinder{test}, query)
		var notFound *location.NotFoundError
		if !errors.As(err, &notFound) || len(notFound.Suggestions) == 0 {
			test.Fatalf("Resolve(%q) error = %v, want suggestions", query, err)
		}
		if got := location.Label(notFound.Suggestions[0]); got != want {
			test.Errorf("Resolve(%q) suggests %q first, want %q", query, got, want)
		}
		if !strings.Contains(err.Error(), "Did you mean") {
			test.Errorf("error = %q, want it to offer the suggestions", err)
		}
	}
	// A place that is where the query says comes before all others.
	_, err := location.Resolve(context.Background(), recordedPlaces(test), "londo, ontario")
	var misspelt *location.NotFoundError
	if !errors.As(err, &misspelt) || len(misspelt.Suggestions) == 0 || misspelt.Suggestions[0].Region != "Ontario" {
		test.Errorf("error = %v, want a place in Ontario first", err)
	}
	for _, query := range []string{"xx", " , "} {
		_, err := location.Resolve(context.Background(), recordedFinder{test}, query)
		var notFound *location.NotFoundError
		if !errors.As(err, &notFound) || !strings.Contains(err.Error(), "ur locations") {
			test.Errorf("Resolve(%q) = %v, want a pointer to the list", query, err)
		}
	}
}

func TestOnlyTwoLettersAreACountryCode(test *testing.T) {
	finder := &countingFinder{}
	for _, query := range []string{"ж", "12", "ß", "ﬁ", "æ"} {
		_, _ = location.Resolve(context.Background(), finder, query)
		_, _ = location.Search(context.Background(), finder, query)
	}
	if finder.searches != 10 || finder.lists != 0 {
		test.Errorf("searched %d times and listed countries %d times, want 10 and 0", finder.searches, finder.lists)
	}
}

// countingFinder finds nothing and counts how it was asked.
type countingFinder struct{ searches, lists int }

func (finder *countingFinder) Countries(context.Context) ([]api.Location, error) {
	finder.lists++
	return nil, nil
}

func (finder *countingFinder) SearchLocations(context.Context, string) ([]api.Location, error) {
	finder.searches++
	return nil, nil
}

func TestSearchPutsTheNamedPlaceFirst(test *testing.T) {
	for query, want := range map[string][]string{
		"netherlands": {"The Netherlands"},
		"new york":    {"New York, United States", "New York, New York, United States", "Buffalo, New York, United States"},
		"georgia":     {"Georgia", "Georgia, United States"},
		"atlantis":    {"Atlanta, Georgia, United States", "United States", "Georgia, United States"},
	} {
		places, err := location.Search(context.Background(), recordedFinder{test}, query)
		if err != nil {
			test.Fatal(err)
		}
		for index, label := range want {
			if got := location.Label(places[index]); got != label {
				test.Errorf("Search(%q)[%d] = %q, want %q", query, index, got, label)
			}
		}
	}
}

func TestSearchWithSurroundings(test *testing.T) {
	for query, want := range map[string][]string{
		"berlin":                           {"Berlin, State of Berlin, Germany", "State of Berlin, Germany", "Germany"},
		"berlin, germany":                  {"Berlin, State of Berlin, Germany", "State of Berlin, Germany"},
		"Berlin, State of Berlin, Germany": {"Berlin, State of Berlin, Germany"},
		"berln, germany":                   {"State of Berlin, Germany", "Berlin, State of Berlin, Germany"},
	} {
		places, err := location.Search(context.Background(), recordedFinder{test}, query)
		if labels := location.Labels(places); err != nil || !slices.Equal(labels, want) {
			test.Errorf("Search(%q) = %q, %v, want %q", query, labels, err, want)
		}
	}
	finder := recordedPlaces(test)
	for _, query := range []string{
		"london, great britain", "hague, netherlands", "washington, united states", "singapore, singapore",
		"singapore, singapore, singapore", "georgia, ge",
	} {
		place, err := location.Resolve(context.Background(), finder, query)
		if err != nil {
			test.Errorf("Resolve(%q): %v", query, err)
			continue
		}
		places, err := location.Search(context.Background(), finder, query)
		if err != nil || places[0].ID != place.ID {
			test.Errorf("Search(%q) = %q, %v, want %q first, as Resolve does", query, location.Labels(places), err, location.Label(place))
		}
	}
}

func TestSearchSaysWhenItFindsNothing(test *testing.T) {
	unlisted := &countingFinder{}
	for query, finder := range map[string]location.Finder{"ke": unlisted, "burma": unlisted, "cote d'ivoire,": unlisted, "nowhere": unlisted, " , ": unlisted} {
		places, err := location.Search(context.Background(), finder, query)
		var notFound *location.NotFoundError
		if !errors.As(err, &notFound) || notFound.Query != query || len(notFound.Suggestions) != 0 || len(places) != 0 {
			test.Errorf("Search(%q) = %v, %v, want a NotFoundError", query, places, err)
		}
	}
	if unlisted.searches != 1 {
		test.Errorf("searched %d times, want only once, because a code isn't the start of a name", unlisted.searches)
	}
	_, err := location.Search(context.Background(), recordedFinder{test}, "berlin, france")
	var notFound *location.NotFoundError
	if !errors.As(err, &notFound) || len(notFound.Suggestions) == 0 || !strings.Contains(err.Error(), `"Berlin, State of Berlin, Germany"`) {
		test.Errorf("error = %v, want one that suggests Berlin", err)
	}
}

func TestAmbiguousErrorWithoutPlaces(test *testing.T) {
	if got, want := (&location.AmbiguousError{Query: "here"}).Error(), `"here" is more than one place`; got != want {
		test.Errorf("error = %q, want %q", got, want)
	}
}

func TestIsBestAvailable(test *testing.T) {
	for query, want := range map[string]bool{
		"best": true, "Best Available": true, "anywhere": true, "best,": true, "germany": false, "": false, "best, germany": false,
	} {
		if got := location.IsBestAvailable(query); got != want {
			test.Errorf("IsBestAvailable(%q) = %v, want %v", query, got, want)
		}
	}
}
