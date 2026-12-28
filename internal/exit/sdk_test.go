package exit

import (
	"errors"
	"testing"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"

	"github.com/synmux/ur/internal/api"
)

func TestDevicesURL(test *testing.T) {
	for address, want := range map[string]string{
		api.DefaultBaseURL:             "wss://connect.bringyour.com",
		"https://api.example.com/":     "wss://connect.example.com",
		"https://beta-api.example.com": "wss://beta-connect.example.com",
	} {
		if got, err := devicesURL(address); err != nil || got != want {
			test.Errorf("devicesURL(%q) = %q, %v, want %q", address, got, err, want)
		}
	}
	for _, address := range []string{"http://localhost:1234", "http://127.0.0.1", "https://api", "https://myapi.example.com", "https://ur.example.com", "://"} {
		if got, err := devicesURL(address); err == nil {
			test.Errorf("devicesURL(%q) = %q, want an error", address, got)
		}
	}
}

func TestConnectLocations(test *testing.T) {
	best, err := connectLocationFor(nil)
	if err != nil || !best.ConnectLocationId.BestAvailable || best.ConnectLocationId.LocationId != nil {
		test.Errorf("the best available is %+v, %v", best, err)
	}

	const city, region, country = "0190a1b2-0000-7000-8000-000000000001", "0190a1b2-0000-7000-8000-000000000002", "0190a1b2-0000-7000-8000-000000000003"
	place := api.Location{
		ID: city, Type: api.LocationTypeCity, Name: "Berlin", City: "Berlin", Region: "State of Berlin", Country: "Germany", CountryCode: "de",
		CityLocationID: city, RegionLocationID: region, CountryLocationID: country,
	}
	berlin, err := connectLocationFor(&place)
	if err != nil {
		test.Fatal(err)
	}
	if berlin.ConnectLocationId.BestAvailable || berlin.ConnectLocationId.LocationId.String() != city ||
		berlin.CityLocationId.String() != city || berlin.RegionLocationId.String() != region || berlin.CountryLocationId.String() != country {
		test.Errorf("the IDs are %+v", berlin)
	}
	if berlin.LocationType != sdk.LocationTypeCity || berlin.Name != "Berlin" || berlin.CountryCode != "de" {
		test.Errorf("Berlin is %+v", berlin)
	}

	germany, err := connectLocationFor(&api.Location{ID: country, Type: api.LocationTypeCountry, Name: "Germany", CountryLocationID: country})
	if err != nil || germany.CityLocationId != nil || germany.RegionLocationId != nil || germany.LocationType != sdk.LocationTypeCountry {
		test.Errorf("Germany is %+v, %v", germany, err)
	}
	for _, broken := range []api.Location{{Name: "Nowhere"}, {ID: "nonsense", Name: "Nowhere"}, {ID: city, RegionLocationID: "nonsense"}} {
		if place, err := connectLocationFor(&broken); err == nil {
			test.Errorf("%+v became %+v, want an error", broken, place)
		}
	}
}

func TestTroubles(test *testing.T) {
	for reason, want := range map[string]error{
		connect.WindowStallPlatformUnreachable:   ErrCutOff,
		connect.WindowStallProvidersUnresponsive: ErrNoAnswer,
		connect.WindowStallRateLimited:           ErrTooOften,
		connect.WindowStallAuthFailing:           ErrNotAllowed,
		connect.WindowStallDeviceClockWrong:      ErrWrongClock,
		"":                                       nil,
		"something new":                          nil,
	} {
		if got := troubleFor(reason); !errors.Is(got, want) {
			test.Errorf("troubleFor(%q) = %v, want %v", reason, got, want)
		}
	}
}
