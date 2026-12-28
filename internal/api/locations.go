package api

import (
	"context"
	"net/http"
)

// LocationType is the size of a place.
type LocationType string

// The places that a proxy can be in, from the largest.
const (
	LocationTypeCountry LocationType = "country"
	LocationTypeRegion  LocationType = "region"
	LocationTypeCity    LocationType = "city"
)

// Location is a place where URnetwork has providers.
type Location struct {
	ID                string       `json:"location_id"`
	Type              LocationType `json:"location_type"`
	Name              string       `json:"name"`
	City              string       `json:"city,omitempty"`
	Region            string       `json:"region,omitempty"`
	Country           string       `json:"country,omitempty"`
	CountryCode       string       `json:"country_code,omitempty"`
	CityLocationID    string       `json:"city_location_id,omitempty"`
	RegionLocationID  string       `json:"region_location_id,omitempty"`
	CountryLocationID string       `json:"country_location_id,omitempty"`
	ProviderCount     int          `json:"provider_count"`
	Stable            bool         `json:"stable"`
	StrongPrivacy     bool         `json:"strong_privacy"`
	// MatchDistance is how far the name is from the search, 0 being exact.
	MatchDistance int `json:"match_distance,omitempty"`
}

type locationsAnswer struct {
	Locations list[Location] `json:"locations"`
}

func (answer locationsAnswer) all() ([]Location, error) {
	return answer.Locations.all("which places there are")
}

// Countries lists every country that has providers now.
func (client *Client) Countries(ctx context.Context) ([]Location, error) {
	var answer locationsAnswer
	err := client.do(ctx, call{method: http.MethodGet, path: "/network/provider-locations", repeatable: true}, &answer)
	if err != nil {
		return nil, err
	}
	places, err := answer.all()
	if err != nil {
		return nil, err
	}
	countries := make([]Location, 0, len(places))
	for _, candidate := range places {
		if candidate.Type == LocationTypeCountry {
			countries = append(countries, candidate)
		}
	}
	return countries, nil
}

// SearchLocations finds countries, regions and cities by name. URnetwork allows
// for typing mistakes, and also returns the places around a match.
func (client *Client) SearchLocations(ctx context.Context, query string) ([]Location, error) {
	var answer locationsAnswer
	err := client.do(ctx, call{
		method:     http.MethodPost,
		path:       "/network/find-provider-locations",
		body:       map[string]string{"query": query},
		repeatable: true,
	}, &answer)
	if err != nil {
		return nil, err
	}
	return answer.all()
}
