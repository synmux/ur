package api_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/api/apitest"
)

func TestDevices(test *testing.T) {
	server, client := newServerAndClient(test)
	server.SetAnswer(apitest.PathDevices, `{"clients": [
		{"client_id": "attic-id", "device_id": "attic-device", "network_id": "network", "description": "Loft", "device_name": "Attic",
			"device_spec": "linux arm64", "create_time": "2026-10-03T09:00:00Z", "auth_time": "2026-12-26T19:00:00.25Z",
			"provide_mode": 3, "roles": ["reader"], "principal": "a label", "exit": {"country_code": "de", "city": "Berlin"},
			"connections": [
				{"connection_id": "second", "connect_time": "2026-12-26T21:00:00Z", "connection_host": "beta"},
				{"connection_id": "first", "connect_time": "2026-12-26T19:00:00Z", "connection_host": "alpha",
					"connection_service": "connect", "connection_block": "g1"}
			]},
		{"client_id": "phone-id", "device_id": "phone-device", "description": "", "device_name": "", "device_spec": "",
			"create_time": "2026-10-03T09:00:00Z", "auth_time": "2026-10-03T09:00:00Z"}
	]}`)
	devices, err := client.Devices(context.Background())
	if err != nil {
		test.Fatal(err)
	}
	evening, added := time.Date(2026, 12, 26, 19, 0, 0, 0, time.UTC), time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)
	want := []api.Device{
		{
			ClientID: "attic-id", DeviceID: "attic-device", Name: "Attic", Description: "Loft", System: "linux arm64",
			AddedTime: added, SeenTime: evening.Add(250 * time.Millisecond), Label: "a label", Roles: []string{"reader"},
			ProvideMode: 3, Exit: &api.ProxyExit{CountryCode: "de", City: "Berlin"},
			Connections: []api.DeviceConnection{
				{OpenedTime: evening.Add(2 * time.Hour), Host: "beta"},
				{OpenedTime: evening, Host: "alpha", Service: "connect", Block: "g1"},
			},
		},
		{ClientID: "phone-id", DeviceID: "phone-device", AddedTime: added, SeenTime: added},
	}
	if !reflect.DeepEqual(devices, want) {
		test.Fatalf("got  %+v\nwant %+v", devices, want)
	}
	if !devices[0].SharesWithEveryone() || devices[1].SharesWithEveryone() {
		test.Error("the wrong device shares with everyone")
	}
	if since := devices[0].OnlineSince(); !since.Equal(evening) {
		test.Errorf("the first device is online since %v, want its oldest connection", since)
	}
	if since := devices[1].OnlineSince(); !since.IsZero() {
		test.Errorf("a device without a connection is online since %v", since)
	}
}

const statusAnswer = `{"truncated": true, "providers": [
	{"client_id": "one", "reason": "none", "reason_code": "none", "reason_text": "Everything checks out.",
		"admission": {"connected": true, "location_valid": true, "provide_public": true, "reliability_ok": true,
			"speed_test_done": true, "egress": "pass", "egress_measured_at": "2026-12-27T21:00:00Z"},
		"ranking": [
			{"name": "url_checks", "has_value": true, "value": 0.95, "has_minimum": true, "minimum": 0.8, "passes": true,
				"count": 19, "total": 20, "reason": "One failed."},
			{"name": "latency", "has_value": false, "value": 0, "has_minimum": false, "minimum": 0, "has_maximum": true, "maximum": 200}
		],
		"country": {"country_code": "de", "country": "Germany", "observed_country_code": "fr", "explanation": "ignored"},
		"evaluate_time": "2026-12-27T21:58:00Z", "provided": {"epoch": 3, "usage_byte_count": 9, "payout": "paid"},
		"appearances": {"start_minute": 1, "bucket_seconds": 60, "appearances_per_minute": [3, 0, 4]}},
	{"client_id": "two", "reason": "not_providing", "reason_code": "not_providing"}
], "provided": {"epoch": 3, "usage_byte_count": 9, "unpaid_byte_count": 5}}`

func TestSharingStatuses(test *testing.T) {
	server, client := newServerAndClient(test)
	server.SetAnswer(apitest.PathSharingStatuses, statusAnswer)
	statuses, err := client.SharingStatuses(context.Background())
	if err != nil {
		test.Fatal(err)
	}
	number := func(value float64) *float64 { return &value }
	want := api.SharingStatuses{IsPartial: true, UnpaidBytes: 5, Devices: []api.SharingStatus{
		{
			ClientID: "one", State: api.SharingFine, Reason: "none", Explanation: "Everything checks out.", Offers: 7,
			Checks: api.SharingChecks{
				Connected: true, HasClearLocation: true, SharesWithEveryone: true, IsReliable: true, SpeedIsMeasured: true,
				Websites: "pass", WebsitesTime: time.Date(2026, 12, 27, 21, 0, 0, 0, time.UTC),
			},
			Scores: []api.SharingScore{
				{
					Name: api.ScoreWebsites, Value: number(0.95), Minimum: number(0.8), Passes: true,
					Count: 19, Total: 20, Problem: "One failed.",
				},
				{Name: api.ScoreDelay, Maximum: number(200)}, // not a delay of 0
			},
			Country:     &api.SharingCountry{Name: "Germany", Code: "de", SeenCode: "fr"},
			Settled:     &api.SettledData{SharedBytes: 9, Payout: api.PayoutPaid},
			DecidedTime: time.Date(2026, 12, 27, 21, 58, 0, 0, time.UTC),
		},
		{ClientID: "two", State: api.SharingTurnedOff, Reason: "not_providing"},
	}}
	if !reflect.DeepEqual(statuses, want) {
		test.Errorf("got  %+v\nwant %+v", statuses, want)
	}
	if score := statuses.Devices[0].Score(api.ScoreDelay); score == nil || *score.Maximum != 200 {
		test.Errorf("the score of the delay is %+v", score)
	}
	if score := statuses.Devices[1].Score(api.ScoreDelay); score != nil {
		test.Errorf("a device without scores has the score %+v", score)
	}
}

func TestSharingStatusOf(test *testing.T) {
	server, client := newServerAndClient(test)
	server.SetAnswer(apitest.PathSharingStatuses+"?client_id=a%26b", `{"providers": [{"client_id": "a&b", "reason_code": "slow"}]}`)
	server.SetAnswer(apitest.PathSharingStatuses+"?client_id=gone", `{"providers": [], "error": {"message": "Provider client not found in this network."}}`)
	server.SetAnswer(apitest.PathSharingStatuses+"?client_id=busy", `{"providers": [], "error": {"message": "Not now."}}`)
	server.SetAnswer(apitest.PathSharingStatuses+"?client_id=silent", `{"providers": [{"client_id": "another"}]}`)
	if status, err := client.SharingStatusOf(context.Background(), "a&b"); err != nil || status == nil || status.State != api.SharingSlow {
		test.Errorf("got %+v and %v", status, err)
	}
	if status, err := client.SharingStatusOf(context.Background(), "gone"); err != nil || status != nil {
		test.Errorf("a device that doesn't share gives %+v and %v", status, err)
	}
	if status, err := client.SharingStatusOf(context.Background(), "busy"); err == nil || status != nil {
		test.Errorf("another refusal gives %+v and %v", status, err)
	}
	if status, err := client.SharingStatusOf(context.Background(), "silent"); err != nil || status != nil {
		test.Errorf("an answer without the device gives %+v and %v", status, err)
	}
}
