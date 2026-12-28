package cli

import (
	"cmp"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/fleet"
)

type devicesOutput struct {
	Devices []accountDeviceOutput `json:"devices"`
	DayAsOf time.Time             `json:"last_24h_as_of,omitzero"`
}

// accountDeviceOutput is a device as JSON, with everything that ur reads about it.
// What URnetwork doesn't say is left out.
type accountDeviceOutput struct {
	ID                 string             `json:"id"`
	DeviceID           string             `json:"device_id,omitempty"`
	Name               string             `json:"name"`
	Description        string             `json:"description,omitempty"`
	System             string             `json:"system,omitempty"`
	Label              string             `json:"label,omitempty"`
	Roles              []string           `json:"roles,omitempty"`
	Added              time.Time          `json:"added,omitzero"`
	Online             bool               `json:"online"`
	OnlineSince        time.Time          `json:"online_since,omitzero"`
	LastConnected      time.Time          `json:"last_connected,omitzero"`
	Connections        []connectionOutput `json:"connections"`
	Exit               *exitOutput        `json:"exit,omitempty"`
	SharesWithEveryone bool               `json:"shares_with_everyone"`
	howItSharesOutput
}

// howItSharesOutput is what `ur devices` and `ur earnings` both say about a device.
type howItSharesOutput struct {
	Sharing *sharingOutput `json:"sharing,omitempty"`
	// SharingIsUnknown tells a device whose status couldn't be had from one that
	// doesn't share.
	SharingIsUnknown bool              `json:"sharing_unknown,omitempty"`
	LastDay          *sharingDayOutput `json:"last_24h,omitempty"`
}

type connectionOutput struct {
	Since   time.Time `json:"since,omitzero"`
	Host    string    `json:"host"`
	Service string    `json:"service"`
	Block   string    `json:"block"`
}

type exitOutput struct {
	CountryCode string `json:"country_code"`
	Region      string `json:"region"`
	City        string `json:"city"`
}

type sharingOutput struct {
	// State is one of ur's own words in sharingStates, or URnetwork's for a state
	// that isn't among them. Reason is always URnetwork's.
	State           string         `json:"state"`
	Reason          string         `json:"reason"`
	Explanation     string         `json:"explanation,omitempty"`
	Decided         time.Time      `json:"decided,omitzero"`
	Country         string         `json:"country,omitempty"`
	CountryCode     string         `json:"country_code,omitempty"`
	SeenCountryCode string         `json:"seen_country_code,omitempty"`
	Offers          int64          `json:"offers_1h"`
	Checks          checksOutput   `json:"checks"`
	Scores          []scoreOutput  `json:"scores"`
	Settled         *settledOutput `json:"last_settled_week,omitempty"`
}

type checksOutput struct {
	Connected          bool      `json:"connected"`
	ClearLocation      bool      `json:"clear_location"`
	SharesWithEveryone bool      `json:"shares_with_everyone"`
	Reliable           bool      `json:"reliable"`
	SpeedMeasured      bool      `json:"speed_measured"`
	Websites           string    `json:"websites"`
	WebsitesTested     time.Time `json:"websites_tested,omitzero"`
}

// scoreOutput has the units of URnetwork: a share for a reliability and for
// url_checks, bytes a second for speed_test and milliseconds for latency.
type scoreOutput struct {
	Name    string   `json:"name"`
	Value   *float64 `json:"value,omitempty"`
	Minimum *float64 `json:"minimum,omitempty"`
	Maximum *float64 `json:"maximum,omitempty"`
	Passes  bool     `json:"passes"`
	Count   int      `json:"count,omitempty"`
	Total   int      `json:"total,omitempty"`
	Problem string   `json:"problem,omitempty"`
}

type settledOutput struct {
	SharedBytes int64      `json:"shared_bytes"`
	Payout      api.Payout `json:"payout"`
}

type sharingDayOutput struct {
	SharedBytes    int64   `json:"shared_bytes"`
	Users          int64   `json:"other_devices"`
	Contracts      int64   `json:"contracts"`
	Offers         int64   `json:"offers"`
	ConnectedHours float64 `json:"connected_hours"`
}

// describeDevices puts everything together for other programs.
func describeDevices(devices []namedDevice, madeAt time.Time) devicesOutput {
	output := devicesOutput{Devices: []accountDeviceOutput{}, DayAsOf: inUTC(madeAt)}
	for _, device := range devices {
		details := device.Details
		described := accountDeviceOutput{
			ID: device.ClientID, DeviceID: details.DeviceID, Name: device.Name, Description: details.Description,
			System: details.System, Label: details.Label, Roles: details.Roles,
			Added: inUTC(details.AddedTime), Online: device.IsOnline(), OnlineSince: inUTC(details.OnlineSince()),
			LastConnected: inUTC(details.SeenTime), Connections: []connectionOutput{},
			SharesWithEveryone: details.SharesWithEveryone(), howItSharesOutput: describeHowItShares(device.Device),
		}
		for _, connection := range details.Connections {
			described.Connections = append(described.Connections, connectionOutput{
				Since: inUTC(connection.OpenedTime), Host: connection.Host, Service: connection.Service, Block: connection.Block,
			})
		}
		if exit := details.Exit; exit != nil {
			described.Exit = &exitOutput{CountryCode: exit.CountryCode, Region: exit.Region, City: exit.City}
		}
		output.Devices = append(output.Devices, described)
	}
	return output
}

func describeHowItShares(device fleet.Device) howItSharesOutput {
	described := howItSharesOutput{SharingIsUnknown: device.StatusIsUnknown}
	if device.Status != nil {
		described.Sharing = describeStatus(*device.Status)
	}
	if day := device.Day; day != nil {
		described.LastDay = &sharingDayOutput{
			SharedBytes: day.SharedBytes, Users: day.Users, Contracts: day.Contracts, Offers: day.Offers,
			ConnectedHours: day.ConnectedTime.Hours(),
		}
	}
	return described
}

func describeStatus(status api.SharingStatus) *sharingOutput {
	checks := status.Checks
	described := &sharingOutput{
		State:  cmp.Or(sharingStates[status.State].inJSON, string(status.State)),
		Reason: status.Reason, Explanation: status.Explanation, Decided: inUTC(status.DecidedTime),
		Offers: status.Offers, Scores: []scoreOutput{},
		Checks: checksOutput{
			Connected: checks.Connected, ClearLocation: checks.HasClearLocation, SharesWithEveryone: checks.SharesWithEveryone,
			Reliable: checks.IsReliable, SpeedMeasured: checks.SpeedIsMeasured,
			Websites: checks.Websites, WebsitesTested: inUTC(checks.WebsitesTime),
		},
	}
	if country := status.Country; country != nil {
		described.Country, described.CountryCode, described.SeenCountryCode = country.Name, country.Code, country.SeenCode
	}
	for _, score := range status.Scores {
		described.Scores = append(described.Scores, scoreOutput(score))
	}
	if settled := status.Settled; settled != nil {
		described.Settled = &settledOutput{SharedBytes: settled.SharedBytes, Payout: settled.Payout}
	}
	return described
}
