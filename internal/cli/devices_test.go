package cli_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api/apitest"
)

// devicesNow is a Sunday evening.
var devicesNow = time.Date(2026, 12, 27, 22, 0, 0, 0, time.UTC)

const (
	atticID = "0a1b2c3d-0000-4000-8000-000000000001"
	shedID  = "0b1b2c3d-0000-4000-8000-000000000002"
	phoneID = "0c1b2c3d-0000-4000-8000-000000000003"
)

const atticStatus = `{
	"client_id": "0a1b2c3d-0000-4000-8000-000000000001", "reason": "slow", "reason_code": "slow",
	"reason_text": "This connection measured slower than clients need, so it is offered much less often.",
	"admission": {"connected": true, "location_valid": true, "provide_public": true, "reliability_ok": true,
		"speed_test_done": true, "egress": "pass", "egress_measured_at": "2026-12-27T21:40:00Z"},
	"ranking": [
		{"name": "reliability_5m", "has_value": true, "value": 1, "has_minimum": true, "minimum": 0.95, "passes": true},
		{"name": "reliability_1h", "has_value": true, "value": 0.984, "has_minimum": true, "minimum": 0.95, "passes": true},
		{"name": "reliability_12h", "has_value": true, "value": 0.6125, "has_minimum": true, "minimum": 0.7, "passes": false},
		{"name": "url_checks", "has_value": true, "value": 0.95, "has_minimum": true, "minimum": 0.8, "passes": true, "count": 19, "total": 20},
		{"name": "speed_test", "has_value": true, "value": 500000, "has_minimum": true, "minimum": 819200, "passes": false},
		{"name": "latency", "has_value": true, "value": 35, "has_maximum": true, "maximum": 200, "passes": true},
		{"name": "weight_quality", "has_value": true, "value": 0.5, "passes": true},
		{"name": "tier_quality", "has_value": true, "value": 1, "has_maximum": true, "maximum": 2, "passes": true},
		{"name": "weight_speed", "has_value": true, "value": 0.1, "passes": true},
		{"name": "tier_speed", "has_value": true, "value": 3, "has_maximum": true, "maximum": 2, "passes": false}
	],
	"country": {"country_code": "de", "country": "Germany", "observed_country_code": "de"},
	"evaluate_time": "2026-12-27T21:58:00Z",
	"appearances": {"appearances_per_minute": [40, 2]},
	"provided": {"epoch": 3, "usage_byte_count": 80530636800, "payout": "paid"}
}`

const shedStatus = `{
	"client_id": "0b1b2c3d-0000-4000-8000-000000000002", "reason": "not_eligible", "reason_code": "withheld",
	"reason_text": "This connection isn't eligible to provide right now.",
	"admission": {"connected": true, "location_valid": true, "provide_public": true, "reliability_ok": true, "egress": "unprobed"},
	"ranking": [
		{"name": "reliability_5m", "has_value": true, "value": 2, "has_minimum": true, "minimum": 0.95, "passes": true},
		{"name": "url_checks", "has_value": false, "has_minimum": true, "minimum": 0.8, "passes": false},
		{"name": "speed_test", "has_value": false, "has_minimum": true, "minimum": 819200, "passes": false}
	],
	"country": {"country_code": "de", "country": "", "observed_country_code": "fr"},
	"appearances": {"appearances_per_minute": [1]},
	"provided": {"epoch": 3, "usage_byte_count": 1073741824, "payout": "unpaid"}
}`

// newDevicesFixture is signed in to an account with two devices that share their
// connection and a phone that doesn't. Everything about them is made up.
func newDevicesFixture(test *testing.T) *fixture {
	fixture := newSignedInFixture(test)
	fixture.app.Now = func() time.Time { return devicesNow }
	fixture.saveToken(apitest.Token(devicesNow.Add(30 * day)))
	fixture.server.SetAnswer(apitest.PathDevices, fmt.Sprintf(`{"clients": [
		{"client_id": %q, "device_id": "phone-device", "device_name": "My phone", "description": "Old name", "device_spec": "16.1 Pixel 8",
			"create_time": "2026-10-03T12:00:00Z", "auth_time": "2026-12-20T09:00:00Z"},
		{"client_id": %q, "device_id": "shed-device", "device_name": "Shed\u001b[2J", "description": "Shed\u001b[2J", "device_spec": "",
			"create_time": "2026-11-05T12:00:00Z", "auth_time": "2026-12-27T19:00:00Z", "provide_mode": 3, "connections": [
				{"connect_time": "2026-12-27T19:00:05Z", "connection_host": "alpha", "connection_service": "connect", "connection_block": "g2"},
				{"connect_time": "2026-12-27T19:00:00Z", "connection_host": "beta", "connection_service": "connect", "connection_block": "g1"}
			]},
		{"client_id": %q, "device_id": "attic-device", "device_name": "Attic", "description": "Attic", "device_spec": "linux arm64",
			"create_time": "2026-10-03T12:00:00Z", "auth_time": "2026-12-26T18:00:00Z", "provide_mode": 3, "connections": [
				{"connect_time": "2026-12-26T18:00:00Z", "connection_host": "alpha", "connection_service": "connect", "connection_block": "g1"}
			]}
	]}`, phoneID, shedID, atticID))
	fixture.server.SetAnswer(apitest.PathSharingDays, fmt.Sprintf(`{"created_time": %q, "providers": [
		{"client_id": %q, "connected": true, "uptime_last_24h": 24, "transfer_data_last_24h": 2.5,
			"clients_last_24h": 17, "contracts_last_24h": 130, "search_interest_last_24h": 900},
		{"client_id": %q, "connected": true, "uptime_last_24h": 6, "search_interest_last_24h": 5}
	]}`, devicesNow.Add(-time.Minute).Format(time.RFC3339), atticID, shedID))
	fixture.server.SetAnswer(apitest.PathSharingStatuses, `{"providers": [`+atticStatus+","+shedStatus+`]}`)
	return fixture
}

// deviceTime is a moment as ur shows it, which depends on the time zone that the
// tests run in.
func deviceTime(moment string) string {
	parsed, err := time.Parse(time.RFC3339, moment)
	if err != nil {
		panic(err)
	}
	if parsed.Local().YearDay() == devicesNow.Local().YearDay() {
		return parsed.Local().Format("15:04:05")
	}
	return parsed.Local().Format("2 Jan 15:04:05")
}

// deviceHour is a moment that URnetwork only knows to the hour, as ur shows it.
func deviceHour(moment string) string {
	parsed, err := time.Parse(time.RFC3339, moment)
	if err != nil {
		panic(err)
	}
	if parsed.Local().YearDay() == devicesNow.Local().YearDay() {
		return parsed.Local().Format("about 15:04")
	}
	return parsed.Local().Format("2 Jan, about 15:04")
}

func atticCard() string {
	return `Attic
  Status        online since ` + deviceTime("2026-12-26T18:00:00Z") + `
  System        linux arm64
  Added         ` + localDate(2026, 10, 3) + `
  Sharing       slow
  Why           This connection measured slower than clients need, so it is
                offered much less often.
  Country       Germany
  Offered to    people who ask for quality (tier 1). Those who ask for speed
                (tier 3) get it only when URnetwork runs out of other devices
  Offered       42 times in the last hour, 900 times in 24 hours
  Shared        2.50 GiB in 24 hours, with 17 other devices under 130 contracts
  Connected     24.0 h in 24 hours
  Paid for      75.00 GiB in the last settled week
  Reliability   100% over 5 minutes, 98.4% over an hour, 61.3% over 12 hours
                (should be at least 70%)
  Speed         0.50 MB/s (should be at least 0.82 MB/s)
  Delay         35 ms more than expected
  Websites      19 of 20 test pages loaded, last tried at ` + deviceTime("2026-12-27T21:40:00Z") + `
  Connected to  alpha (connect g1)
  ID            ` + atticID + "\n"
}

func shedCard() string {
	return `Shed[2J
  Status        online since ` + deviceTime("2026-12-27T19:00:00Z") + `
  Added         ` + localDate(2026, 11, 5) + `
  Sharing       limited by URnetwork
  Why           It didn't pass a check that isn't shown here. URnetwork never
                says which one.
  Country       DE, but websites see it in FR
  Offered       1 time in the last hour, 5 times in 24 hours
  Shared        nothing in 24 hours
  Connected     6.0 h in 24 hours
  Paid for      none of the 1.00 GiB in the last settled week, because no wallet
                was connected
  Reliability   100% over 5 minutes
  Speed         not measured yet
  Delay         not measured yet
  Websites      not measured yet
  Connected to  alpha (connect g2), since ` + deviceTime("2026-12-27T19:00:05Z") + `
                beta (connect g1), since ` + deviceTime("2026-12-27T19:00:00Z") + `
  ID            ` + shedID + "\n"
}

func TestDevices(test *testing.T) {
	fixture := newDevicesFixture(test)
	phoneCard := `My phone
  Status        offline, last connected ` + deviceHour("2026-12-20T09:00:00Z") + `
  Description   Old name
  System        16.1 Pixel 8
  Added         ` + localDate(2026, 10, 3) + `
  Sharing       no
  ID            ` + phoneID + "\n"
	want := atticCard() + "\n" + shedCard() + "\n" + phoneCard
	if stdout, stderr := fixture.mustRun("devices"); stdout != want || stderr != "" {
		test.Errorf("got:\n%s\nwant:\n%s\nstderr: %s", stdout, want, stderr)
	}
	fixture.app.StdoutIsTerminal = true
	if stdout, stderr := fixture.mustRun("devices"); stdout != want || stderr != "Checking your devices…\n" {
		test.Errorf("in a terminal, got:\n%s\nstderr: %s", stdout, stderr)
	}
}

func TestDevicesShort(test *testing.T) {
	fixture := newDevicesFixture(test)
	stdout, stderr := fixture.mustRun("devices", "--short")
	want := [][]string{
		{"DEVICE", "STATUS", "SYSTEM", "SHARING"},
		{"Attic", "online since " + deviceTime("2026-12-26T18:00:00Z"), "linux arm64", "slow"},
		{"Shed[2J", "online since " + deviceTime("2026-12-27T19:00:00Z"), "unknown", "limited by URnetwork"},
		{"My phone", "offline, last connected " + deviceHour("2026-12-20T09:00:00Z"), "16.1 Pixel 8", "no"},
	}
	var got [][]string
	for line := range strings.Lines(stdout) {
		got = append(got, regexp.MustCompile(` {2,}`).Split(strings.TrimSpace(line), -1))
	}
	if !reflect.DeepEqual(got, want) || stderr != "" {
		test.Errorf("got:\n%s\nwant %q\nstderr: %s", stdout, want, stderr)
	}
	// The table has nothing about the last 24 hours, and that answer is slow.
	if asked := len(fixture.server.Requests(apitest.PathSharingDays)); asked != 0 {
		test.Errorf("ur asked %d times for figures that it doesn't show", asked)
	}
	fixture.mustFail("--short and --json at the same time", "devices", "--short", "--json")
}

func TestDevicesByName(test *testing.T) {
	fixture := newDevicesFixture(test)
	for want, references := range map[string][][]string{
		"Attic":           {{"attic"}, {"0a1b"}, {atticID}, {"attic", "ATTIC"}},
		"My phone":        {{"my phone"}, {"My", "phone"}},
		"Shed[2J":         {{"shed[2j"}},
		"Attic, My phone": {{"0c1b2c3d", "attic"}, {"my", "phone", "attic"}, {"attic", "my", "phone"}},
	} {
		for _, reference := range references {
			stdout, _ := fixture.mustRun(append([]string{"devices", "--short"}, reference...)...)
			var names []string
			for _, line := range strings.Split(strings.TrimSpace(stdout), "\n")[1:] {
				names = append(names, line[:strings.Index(line, "  ")])
			}
			if got := strings.Join(names, ", "); got != want {
				test.Errorf("%q gives %q, want %q", reference, got, want)
			}
		}
	}
	const advice = "Run `ur devices --short` to see yours."
	fixture.mustFail("You have no device called \"barn\". "+advice, "devices", "attic", "barn")
	fixture.mustFail("You have no device called \"\". "+advice, "devices", " ")
}

func TestDevicesWithTheSameName(test *testing.T) {
	fixture := newDevicesFixture(test)
	fixture.server.SetAnswer(apitest.PathDevices, fmt.Sprintf(
		`{"clients": [{"client_id": %q, "device_name": "provider"}, {"client_id": %q, "device_name": "provider"}]}`, atticID, shedID,
	))
	stdout, _ := fixture.mustRun("devices", "provider")
	if !strings.HasPrefix(stdout, "provider (0a1b2c3d)\n") || !strings.Contains(stdout, "\n\nprovider (0b1b2c3d)\n") {
		test.Errorf("two devices with one name give:\n%s", stdout)
	}
	// A device is called the same when it is alone.
	stdout, _ = fixture.mustRun("devices", "provider (0b1b2c3d)")
	if !strings.HasPrefix(stdout, "provider (0b1b2c3d)\n") || strings.Contains(stdout, "0a1b2c3d") {
		test.Errorf("one of two devices with one name gives:\n%s", stdout)
	}
}

func TestDevicesJSON(test *testing.T) {
	fixture := newDevicesFixture(test)
	stdout, stderr := fixture.mustRun("devices", "--json")
	var got any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		test.Fatal(err)
	}
	var want any
	if err := json.Unmarshal([]byte(`{"last_24h_as_of": "2026-12-27T21:59:00Z", "devices": [
		{
			"id": "`+atticID+`", "device_id": "attic-device", "name": "Attic", "description": "Attic", "system": "linux arm64",
			"added": "2026-10-03T12:00:00Z", "online": true, "online_since": "2026-12-26T18:00:00Z", "last_connected": "2026-12-26T18:00:00Z",
			"connections": [{"since": "2026-12-26T18:00:00Z", "host": "alpha", "service": "connect", "block": "g1"}],
			"shares_with_everyone": true,
			"sharing": {
				"state": "slow", "reason": "slow", "decided": "2026-12-27T21:58:00Z", "offers_1h": 42,
				"explanation": "This connection measured slower than clients need, so it is offered much less often.",
				"country": "Germany", "country_code": "de", "seen_country_code": "de",
				"checks": {
					"connected": true, "clear_location": true, "shares_with_everyone": true, "reliable": true, "speed_measured": true,
					"websites": "pass", "websites_tested": "2026-12-27T21:40:00Z"
				},
				"scores": [
					{"name": "reliability_5m", "value": 1, "minimum": 0.95, "passes": true},
					{"name": "reliability_1h", "value": 0.984, "minimum": 0.95, "passes": true},
					{"name": "reliability_12h", "value": 0.6125, "minimum": 0.7, "passes": false},
					{"name": "url_checks", "value": 0.95, "minimum": 0.8, "passes": true, "count": 19, "total": 20},
					{"name": "speed_test", "value": 500000, "minimum": 819200, "passes": false},
					{"name": "latency", "value": 35, "maximum": 200, "passes": true},
					{"name": "weight_quality", "value": 0.5, "passes": true},
					{"name": "tier_quality", "value": 1, "maximum": 2, "passes": true},
					{"name": "weight_speed", "value": 0.1, "passes": true},
					{"name": "tier_speed", "value": 3, "maximum": 2, "passes": false}
				],
				"last_settled_week": {"shared_bytes": 80530636800, "payout": "paid"}
			},
			"last_24h": {"shared_bytes": 2684354560, "other_devices": 17, "contracts": 130, "offers": 900, "connected_hours": 24}
		},
		{
			"id": "`+shedID+`", "device_id": "shed-device", "name": "Shed\u001b[2J", "description": "Shed\u001b[2J",
			"added": "2026-11-05T12:00:00Z", "online": true, "online_since": "2026-12-27T19:00:00Z", "last_connected": "2026-12-27T19:00:00Z",
			"connections": [
				{"since": "2026-12-27T19:00:05Z", "host": "alpha", "service": "connect", "block": "g2"},
				{"since": "2026-12-27T19:00:00Z", "host": "beta", "service": "connect", "block": "g1"}
			],
			"shares_with_everyone": true,
			"sharing": {
				"state": "limited", "reason": "not_eligible", "explanation": "This connection isn't eligible to provide right now.",
				"offers_1h": 1, "country_code": "de", "seen_country_code": "fr",
				"checks": {
					"connected": true, "clear_location": true, "shares_with_everyone": true, "reliable": true, "speed_measured": false,
					"websites": "unprobed"
				},
				"scores": [
					{"name": "reliability_5m", "value": 2, "minimum": 0.95, "passes": true},
					{"name": "url_checks", "minimum": 0.8, "passes": false},
					{"name": "speed_test", "minimum": 819200, "passes": false}
				],
				"last_settled_week": {"shared_bytes": 1073741824, "payout": "unpaid"}
			},
			"last_24h": {"shared_bytes": 0, "other_devices": 0, "contracts": 0, "offers": 5, "connected_hours": 6}
		},
		{
			"id": "`+phoneID+`", "device_id": "phone-device", "name": "My phone", "description": "Old name", "system": "16.1 Pixel 8",
			"added": "2026-10-03T12:00:00Z", "online": false, "last_connected": "2026-12-20T09:00:00Z", "connections": [],
			"shares_with_everyone": false
		}
	]}`), &want); err != nil {
		test.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) || stderr != "" {
		test.Errorf("got:\n%s\nstderr: %s", stdout, stderr)
	}
}

func TestDevicesShowsWhatItCan(test *testing.T) {
	unavailable := apitest.Fault{Status: http.StatusServiceUnavailable, Body: "Try again."}
	const statusesError = "Error: Couldn't read how sharing is going: URnetwork answered with an error (HTTP 503): Try again.\n"
	const daysError = "Error: Couldn't read what your devices shared: URnetwork answered with an error (HTTP 503): Try again.\n"

	fixture := newDevicesFixture(test)
	fixture.server.Fail(apitest.PathSharingStatuses, unavailable, unavailable, unavailable)
	stdout, stderr, exitCode := fixture.run("devices", "attic")
	const withoutStatus = `
  Sharing       switched on
  Offered       900 times in 24 hours
  Shared        2.50 GiB in 24 hours, with 17 other devices under 130 contracts
  Connected     24.0 h in 24 hours
  Connected to  alpha (connect g1)
`
	if exitCode != 1 || !strings.Contains(stdout, withoutStatus) || stderr != statusesError {
		test.Errorf("without a status, ur exits with %d and prints:\n%s\nstderr: %s", exitCode, stdout, stderr)
	}

	fixture.server.Fail(apitest.PathSharingDays, unavailable, unavailable, unavailable)
	stdout, stderr, exitCode = fixture.run("devices", "attic")
	const withoutDay = "\n  Offered       42 times in the last hour\n  Shared        unknown\n"
	if exitCode != 1 || !strings.Contains(stdout, withoutDay) || stderr != daysError {
		test.Errorf("without figures, ur exits with %d and prints:\n%s\nstderr: %s", exitCode, stdout, stderr)
	}

	fixture.server.Fail(apitest.PathSharingStatuses, unavailable, unavailable, unavailable)
	fixture.server.Fail(apitest.PathSharingDays, unavailable, unavailable, unavailable)
	stdout, stderr, exitCode = fixture.run("devices", "--json")
	if exitCode != 1 || !json.Valid([]byte(stdout)) || strings.Contains(stdout, `"sharing"`) || strings.Contains(stdout, "24h") ||
		strings.Count(stdout, `"sharing_unknown": true`) != 3 || stderr != statusesError+strings.TrimPrefix(daysError, "Error: ") {
		test.Errorf("without both, ur --json exits with %d and prints:\n%s\nstderr: %s", exitCode, stdout, stderr)
	}
}

const leftOutNote = "You share from more devices than URnetwork describes at once. " +
	"Run `ur devices` with the name of one to see how its sharing is going.\n"

// URnetwork describes 32 of the devices that share at once.
func TestDevicesThatURnetworkLeavesOut(test *testing.T) {
	fixture := newDevicesFixture(test)
	fixture.server.SetAnswer(apitest.PathSharingStatuses, `{"truncated": true, "providers": [`+atticStatus+`]}`)
	fixture.server.SetAnswer(apitest.PathSharingStatuses+"?client_id="+shedID, `{"providers": [`+shedStatus+`]}`)
	stdout, stderr := fixture.mustRun("devices")
	if !strings.HasPrefix(stdout, atticCard()) || strings.Count(stdout, "switched on") != 1 || stderr != leftOutNote {
		test.Errorf("got:\n%s\nstderr: %s", stdout, stderr)
	}
	if got, note := fixture.unknownInJSON("devices"); got != "Shed\x1b[2J, My phone" || note != leftOutNote {
		test.Errorf("in the JSON, %q are unknown, and stderr is %q", got, note)
	}
	if got, note := fixture.unknownInJSON("devices", "shed[2J"); got != "" || note != "" {
		test.Errorf("in the JSON of a device that ur asked about, %q are unknown, and stderr is %q", got, note)
	}

	// The phone may share with the account's own devices, which only its status says.
	if !strings.Contains(stdout, "  Sharing       not with everyone\n") {
		test.Errorf("a device that may share in some way is shown as:\n%s", stdout)
	}
	for answer, sharing := range map[string]string{
		`{"providers": [], "error": {"message": "Provider client not found in this network."}}`:   "no",
		fmt.Sprintf(`{"providers": [{"client_id": %q, "reason_code": "network_only"}]}`, phoneID): "only for your devices",
	} {
		fixture.server.SetAnswer(apitest.PathSharingStatuses+"?client_id="+phoneID, answer)
		if stdout, stderr = fixture.mustRun("devices", "my phone"); !strings.Contains(stdout, "  Sharing      "+sharing+"\n") || stderr != "" {
			test.Errorf("got:\n%s\nwant %q\nstderr: %s", stdout, sharing, stderr)
		}
	}
	if stdout, stderr = fixture.mustRun("devices", "shed[2J"); stdout != shedCard() || stderr != "" {
		test.Errorf("got:\n%s\nstderr: %s", stdout, stderr)
	}
	fixture.server.SetAnswer(apitest.PathSharingStatuses+"?client_id="+shedID, `{"error": {"message": "Not now."}}`)
	const problem = "Error: Couldn't read how sharing is going: Not now.\n"
	stdout, stderr, exitCode := fixture.run("devices", "shed[2J")
	if exitCode != 1 || !strings.Contains(stdout, "switched on") || stderr != problem {
		test.Errorf("ur exits with %d and prints:\n%s\nstderr: %s", exitCode, stdout, stderr)
	}

	// A device after the one that fails still gets its status.
	fixture.server.SetAnswer(apitest.PathSharingStatuses, `{"truncated": true, "providers": []}`)
	fixture.server.SetAnswer(apitest.PathSharingStatuses+"?client_id="+atticID, `{"error": {"message": "Not now."}}`)
	fixture.server.SetAnswer(apitest.PathSharingStatuses+"?client_id="+shedID, `{"providers": [`+shedStatus+`]}`)
	stdout, stderr, exitCode = fixture.run("devices", atticID, shedID)
	if exitCode != 1 || strings.Count(stdout, "switched on") != 1 || !strings.HasSuffix(stdout, shedCard()) || stderr != problem {
		test.Errorf("ur exits with %d and prints:\n%s\nstderr: %s", exitCode, stdout, stderr)
	}
}

// A device that is signed out isn't shown, so nobody could ask for it by name.
func TestURnetworkLeavesOutASignedOutDevice(test *testing.T) {
	fixture := newDevicesFixture(test)
	fixture.server.SetAnswer(apitest.PathSharingDays, fmt.Sprintf(`{"created_time": %q, "providers": [
		{"client_id": "0c1b2c3d-0000-4000-8000-000000000009", "uptime_last_24h": 3, "transfer_data_last_24h": 1}
	]}`, devicesNow.Add(-time.Minute).Format(time.RFC3339)))
	phoneStatus := fmt.Sprintf(`{"client_id": %q, "reason_code": "network_only"}`, phoneID)
	fixture.server.SetAnswer(apitest.PathSharingStatuses, `{"truncated": true, "providers": [`+atticStatus+","+shedStatus+","+phoneStatus+`]}`)
	for _, arguments := range []string{"devices", "devices --json"} {
		if stdout, stderr := fixture.mustRun(strings.Fields(arguments)...); stderr != "" || strings.Contains(stdout, `"sharing_unknown"`) {
			test.Errorf("`ur %s` knows about every device that it shows:\n%s\nstderr: %s", arguments, stdout, stderr)
		}
	}
}

// unknownInJSON returns the devices of which a command's JSON says that it isn't
// known how their sharing goes, with what the command prints beside it.
func (fixture *fixture) unknownInJSON(arguments ...string) (names, stderr string) {
	fixture.test.Helper()
	stdout, stderr := fixture.mustRun(append(arguments, "--json")...)
	var output struct {
		Devices []struct {
			Name      string `json:"name"`
			IsUnknown bool   `json:"sharing_unknown"`
			Sharing   any    `json:"sharing"`
		} `json:"devices"`
	}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		fixture.test.Fatal(err)
	}
	var unknown []string
	for _, device := range output.Devices {
		if device.IsUnknown {
			unknown = append(unknown, device.Name)
		}
		if device.IsUnknown && device.Sharing != nil {
			fixture.test.Errorf("%s has a status that isn't known", device.Name)
		}
	}
	return strings.Join(unknown, ", "), stderr
}

// runAndCancel runs a command line that somebody cancels while URnetwork still
// works on one of its answers.
func (fixture *fixture) runAndCancel(slowPath string, arguments ...string) (stdout, stderr string, exitCode int) {
	fixture.test.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fixture.server.Before(slowPath, func() {
		time.Sleep(100 * time.Millisecond) // for the other answers to arrive
		cancel()
	})
	defer fixture.server.Before(slowPath, nil)
	fixture.stdout.Reset()
	fixture.stderr.Reset()
	exitCode = fixture.app.Run(ctx, arguments)
	return fixture.stdout.String(), fixture.stderr.String(), exitCode
}

// A part of the devices or of their figures could look like all there is.
func TestDevicesCancelled(test *testing.T) {
	fixture := newDevicesFixture(test)
	for _, arguments := range [][]string{{"devices"}, {"devices", "--json"}, {"devices", "attic"}} {
		for _, slowPath := range []string{apitest.PathSharingDays, apitest.PathSharingStatuses} {
			stdout, stderr, exitCode := fixture.runAndCancel(slowPath, arguments...)
			if stdout != "" || stderr != "Cancelled.\n" || exitCode != 130 {
				test.Errorf("%q, cancelled during %s, exits with %d and prints:\n%s\nstderr: %s", arguments, slowPath, exitCode, stdout, stderr)
			}
		}
	}
}

func TestDevicesWithLongNames(test *testing.T) {
	fixture := newDevicesFixture(test)
	const start = "The computer under the stairs in the hal" // 40 characters
	fixture.server.SetAnswer(apitest.PathDevices, fmt.Sprintf(`{"clients": [
		{"client_id": %q, "device_name": "%sl"}, {"client_id": %q, "device_name": "%slway"}, {"client_id": %q, "device_name": "%s"}
	]}`, atticID, start, shedID, start, phoneID, start))
	stdout, _ := fixture.mustRun("devices", "--short")
	const cut = "The computer under the stairs in the ha…"
	for _, want := range []string{"\n" + cut + " (0a1b2c3d)  offline", "\n" + cut + " (0b1b2c3d)  offline", "\n" + start + " "} {
		if !strings.Contains(stdout, want) {
			test.Errorf("the table lacks %q:\n%s", want, stdout)
		}
	}
	// The card and the JSON have all of it, and what the table shows is a name too.
	if stdout, _ = fixture.mustRun("devices", cut+" (0b1b2c3d)"); !strings.HasPrefix(stdout, start+"lway\n") {
		test.Errorf("the name in the table gives the card:\n%s", stdout)
	}
	if stdout, _ = fixture.mustRun("devices", "--json"); !strings.Contains(stdout, `"name": "`+start+`lway"`) {
		test.Errorf("the JSON is:\n%s", stdout)
	}
}

func TestDevicesWithOldFigures(test *testing.T) {
	fixture := newDevicesFixture(test)
	fixture.server.SetAnswer(apitest.PathSharingDays,
		fmt.Sprintf(`{"created_time": "2026-12-27T18:00:00Z", "providers": [{"client_id": %q}]}`, atticID))
	want := "What was shared in 24 hours is as it was at " + deviceTime("2026-12-27T18:00:00Z") + ".\n"
	for note, arguments := range map[string][]string{want: {"devices"}, "": {"devices", "--short"}} {
		if _, stderr := fixture.mustRun(arguments...); stderr != note {
			test.Errorf("%q prints the note %q, want %q", arguments, stderr, note)
		}
	}
	// The phone has no such figures.
	if _, stderr := fixture.mustRun("devices", "my phone"); stderr != "" {
		test.Errorf("for a device that doesn't share, ur prints the note %q", stderr)
	}
}

func TestDevicesProblems(test *testing.T) {
	newFixture(test).mustFail("You're not signed in. Run `ur login` first.", "devices")
	fixture := newDevicesFixture(test)
	fixture.server.Fail(apitest.PathDevices, apitest.Fault{Status: http.StatusTeapot, Body: "No."})
	fixture.mustFail("URnetwork answered with an error (HTTP 418): No.", "devices")

	fixture.server.SetAnswer(apitest.PathDevices, `{"clients": []}`)
	const note = "No device is signed in to your account. Sign in to URnetwork's app on one, and it shows up here.\n"
	if stdout, stderr := fixture.mustRun("devices"); stdout != "" || stderr != note {
		test.Errorf("without devices, ur prints %q and %q", stdout, stderr)
	}
	if stdout, stderr := fixture.mustRun("devices", "--json"); !strings.Contains(stdout, `"devices": []`) || stderr != "" {
		test.Errorf("without devices, ur --json prints %q and %q", stdout, stderr)
	}
}
