package apitest

import (
	"strings"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/text"
)

// PlaceID is the ID that the server gives a place, from its full name with the
// largest place first, such as "Germany/Bavaria/Munich".
func PlaceID(path string) string {
	return "place-" + strings.ReplaceAll(text.Fold(path), " ", "-")
}

// Places returns a small, real selection that includes the awkward cases: a
// country and a state with one name, a state and its city with one name, a name
// that starts with "The", and accents.
func Places() []api.Location {
	return []api.Location{
		city("Germany", "de", "Bavaria", "Munich", 1),
		region("Germany", "de", "Bavaria", 14),
		country("Germany", "de", 676),
		city("Germany", "de", "State of Berlin", "Berlin", 553),
		region("Germany", "de", "State of Berlin", 553),
		city("United States", "us", "New York", "New York", 51),
		region("United States", "us", "New York", 84),
		city("United States", "us", "Georgia", "Atlanta", 42),
		region("United States", "us", "Georgia", 49),
		country("United States", "us", 25703),
		country("Georgia", "ge", 1),
		region("Brazil", "br", "São Paulo", 545),
		city("Brazil", "br", "São Paulo", "São Paulo", 545),
		country("Brazil", "br", 545),
		country("The Netherlands", "nl", 40),
		country("United Kingdom", "gb", 300),
	}
}

func country(name, code string, providers int) api.Location {
	identifier := PlaceID(name)
	return api.Location{
		ID: identifier, Type: api.LocationTypeCountry, Name: name,
		Country: name, CountryCode: code, CountryLocationID: identifier,
		ProviderCount: providers, Stable: isStable(providers),
	}
}

func region(countryName, code, name string, providers int) api.Location {
	identifier := PlaceID(countryName + "/" + name)
	return api.Location{
		ID: identifier, Type: api.LocationTypeRegion, Name: name,
		Region: name, RegionLocationID: identifier,
		Country: countryName, CountryCode: code, CountryLocationID: PlaceID(countryName),
		ProviderCount: providers, Stable: isStable(providers),
	}
}

func city(countryName, code, regionName, name string, providers int) api.Location {
	identifier := PlaceID(countryName + "/" + regionName + "/" + name)
	return api.Location{
		ID: identifier, Type: api.LocationTypeCity, Name: name,
		City: name, CityLocationID: identifier,
		Region: regionName, RegionLocationID: PlaceID(countryName + "/" + regionName),
		Country: countryName, CountryCode: code, CountryLocationID: PlaceID(countryName),
		ProviderCount: providers, Stable: isStable(providers),
	}
}

func isStable(providers int) bool { return providers >= 10 }
