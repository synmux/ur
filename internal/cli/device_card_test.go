package cli

import (
	"testing"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/fleet"
)

func number(value float64) *float64 { return &value }

func TestDescribeAudience(test *testing.T) {
	audience := func(qualityPasses, speedPasses bool) []api.SharingScore {
		return []api.SharingScore{
			{Name: api.ScoreWeightQuality, Passes: qualityPasses}, {Name: api.ScoreTierQuality, Value: number(0), Passes: true},
			{Name: api.ScoreWeightSpeed, Passes: true}, {Name: api.ScoreTierSpeed, Value: number(3), Passes: speedPasses},
		}
	}
	for want, scores := range map[string][]api.SharingScore{
		"": nil, // as for a device that is limited
		"people who ask for quality (tier 0) or speed (tier 3)":                                                                      audience(true, true),
		"people who ask for quality (tier 0). Those who ask for speed (tier 3) get it only when URnetwork runs out of other devices": audience(true, false),
		"people who ask for speed (tier 3). Those who ask for quality (tier 0) get it only when URnetwork runs out of other devices": audience(false, true),
		"people who ask for quality (tier 0) or speed (tier 3), only when URnetwork runs out of other devices":                       audience(false, false),
		"people who ask for speed (tier 3)": audience(true, true)[2:],
	} {
		if got := describeAudience(api.SharingStatus{Scores: scores}); got != want {
			test.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestDescribePayout(test *testing.T) {
	for payout, want := range map[api.Payout]string{
		api.PayoutPaid:       "1.00 KiB in the last settled week",
		api.PayoutSeparately: "1.00 KiB in the last settled week, through your own place on the subnet",
		api.PayoutUnpaid:     "none of the 1.00 KiB in the last settled week, because no wallet was connected",
		api.PayoutNothing:    "nothing, because it shared no data in the last settled week",
		"brand new":          "unknown",
	} {
		if got := describePayout(api.SettledData{SharedBytes: 1024, Payout: payout}); got != want {
			test.Errorf("%s gives %q, want %q", payout, got, want)
		}
	}
}

func TestDescribeScores(test *testing.T) {
	for want, got := range map[string]string{
		"not measured yet": describeReliability(api.SharingStatus{Scores: []api.SharingScore{{Name: api.ScoreReliability1Hour}}}),
		"99.9% over an hour (should be at least 100%)": describeReliability(api.SharingStatus{Scores: []api.SharingScore{
			{Name: api.ScoreReliability1Hour, Value: number(0.9994), Minimum: number(1)},
		}}),
		"250 ms more than expected (should be at most 200 ms)": describeScore(
			&api.SharingScore{Value: number(250), Maximum: number(200)}, formatDelay, " more than expected"),
		"95% over an hour (just misses the limit)": describeReliability(api.SharingStatus{Scores: []api.SharingScore{
			{Name: api.ScoreReliability1Hour, Value: number(0.9499), Minimum: number(0.95)},
		}}),
		"200 ms (just misses the limit)": describeScore(&api.SharingScore{Value: number(200.4), Maximum: number(200)}, formatDelay, ""),
		"0 ms":                           describeScore(&api.SharingScore{Value: number(-3), Passes: true}, formatDelay, ""),
		"12.35 MB/s":                     describeScore(&api.SharingScore{Value: number(12_345_678)}, formatSpeed, ""),
		"3 of 20 test pages loaded (should be at least 80%). Nothing loads over IPv6.": (&App{}).describeWebsites(
			api.SharingStatus{Scores: []api.SharingScore{{
				Name: api.ScoreWebsites, Value: number(0.15), Minimum: number(0.8), Count: 3, Total: 20, Problem: "Nothing loads over IPv6.",
			}}}),
	} {
		if got != want {
			test.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestDescribeCountry(test *testing.T) {
	for want, country := range map[string]api.SharingCountry{
		"":                                   {},
		"Germany":                            {Name: "Germany", Code: "de", SeenCode: "DE"},
		"DE, but websites see it in FR":      {Code: "de", SeenCode: "fr"},
		"unknown, but websites see it in FR": {SeenCode: "fr"},
	} {
		if got := describeCountry(country); got != want {
			test.Errorf("%+v is shown as %q, want %q", country, got, want)
		}
	}
}

func TestDescribeSharing(test *testing.T) {
	for state, want := range map[api.SharingState]struct{ sharing, reason string }{
		api.SharingFine:         {"yes", ""},
		api.SharingTurnedOff:    {"no", ""},
		api.SharingNotConnected: {"not connected", ""},
		api.SharingWarmingUp:    {"warming up", "URnetwork's words."},
		api.SharingLimited:      {"limited by URnetwork", limitedReason},
		"brand_new":             {"unknown", "URnetwork's words."},
	} {
		status := api.SharingStatus{State: state, Explanation: "URnetwork's words."}
		if got := describeSharingOf(fleet.Device{Details: &api.Device{}, Status: &status}); got != want.sharing {
			test.Errorf("%s is shown as %q, want %q", state, got, want.sharing)
		}
		if got := describeReason(status); got != want.reason {
			test.Errorf("the reason of %s is %q, want %q", state, got, want.reason)
		}
	}
}

// What few devices have, and what an API from another year may leave out.
func TestDeviceCardOfARareDevice(test *testing.T) {
	app := &App{Now: time.Now}
	described := app.deviceCard(namedDevice{label: "Lab", Device: fleet.Device{
		ClientID: "lab-id", Name: "Lab",
		Details: &api.Device{
			Name: "Lab", Description: "Lab", Label: "rack 4\n", Roles: []string{"reader", "writer"},
			Exit: &api.ProxyExit{City: "Berlin", CountryCode: "de"},
		},
		Status: &api.SharingStatus{State: api.SharingTurnedOff, Country: &api.SharingCountry{}},
	}})
	want := []detail{
		{"Status", "offline"}, {"Label", "rack 4"}, {"Roles", "reader, writer"}, {"Added", "unknown"}, {"Exit", "Berlin, DE"},
		{"Sharing", "no"}, {"Offered", "0 times in the last hour"}, {"Shared", "unknown"}, {"ID", "lab-id"},
	}
	if described.title != "Lab" || len(described.details) != len(want) {
		test.Fatalf("got %+v", described)
	}
	for position, line := range described.details {
		if line != want[position] {
			test.Errorf("line %d is %+v, want %+v", position, line, want[position])
		}
	}
	if got := app.describeConnection(api.DeviceConnection{Host: "alpha"}, false); got != "alpha" {
		test.Errorf("a connection of which only the server is known is shown as %q", got)
	}
}
