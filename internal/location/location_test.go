package location_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/location"
)

// recordedFinder answers with what the real API answered on 26 December 2026.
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
	if want := `"Georgia" is more than one place. Choose one of "Georgia" or "Georgia, United States"`; err.Error() != want {
		test.Errorf("error = %q\nwant %q", err, want)
	}
}

func TestResolveSuggestsNearMisses(test *testing.T) {
	for query, want := range map[string]string{
		"germny":   "Germany",
		"atlantis": "Atlanta, Georgia, United States",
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
	for _, query := range []string{"ж", "12", "ß", "ﬁ"} {
		_, _ = location.Resolve(context.Background(), finder, query)
		_, _ = location.Search(context.Background(), finder, query)
	}
	if finder.searches != 8 || finder.lists != 0 {
		test.Errorf("searched %d times and listed countries %d times, want 8 and 0", finder.searches, finder.lists)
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

func TestAmbiguousErrorWithoutPlaces(test *testing.T) {
	if got, want := (&location.AmbiguousError{Query: "here"}).Error(), `"here" is more than one place`; got != want {
		test.Errorf("error = %q, want %q", got, want)
	}
}

func TestIsBestAvailable(test *testing.T) {
	for query, want := range map[string]bool{"best": true, "Best Available": true, "anywhere": true, "germany": false, "": false} {
		if got := location.IsBestAvailable(query); got != want {
			test.Errorf("IsBestAvailable(%q) = %v, want %v", query, got, want)
		}
	}
}
