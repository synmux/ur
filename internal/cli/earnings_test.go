package cli_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api/apitest"
)

const noWallets, noDevices = `{"wallets":[]}`, `{"providers":[]}`

// earningsNow is a Sunday evening. The open week was complete at midnight, and
// the next one has begun.
var earningsNow = time.Date(2026, 12, 27, 22, 0, 0, 0, time.UTC)

// newEarningsFixture is signed in to an account that shares from three devices.
// The figures are made up.
func newEarningsFixture(test *testing.T) *fixture {
	fixture := newSignedInFixture(test)
	fixture.app.Now = func() time.Time { return earningsNow }
	fixture.saveToken(apitest.Token(earningsNow.Add(30 * day)))
	settled := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	const gibibyte = int64(1) << 30
	fixture.server.SetAnswer(apitest.PathEpochs, fmt.Sprintf(`{
		"epochs": [
			{"epoch": 11, "end_millis": %d, "share_bps": 2, "amount_rao": "1234500000", "served_byte_count": %d},
			{"epoch": 10, "end_millis": %d, "share_bps": 0, "amount_rao": "0", "served_byte_count": 0},
			{"epoch": 9, "end_millis": %d, "share_bps": 3, "served_byte_count": %d}
		],
		"current_epoch": {"epoch": 12, "start_millis": %d, "end_millis": %d, "served_byte_count": %d, "as_of_millis": %d},
		"current_block": {"epoch": 13, "served_byte_count": %d, "as_of_millis": %d}
	}`,
		settled.UnixMilli(), 75*gibibyte, settled.Add(-7*day).UnixMilli(), settled.Add(-14*day).UnixMilli(), 10*gibibyte,
		settled.UnixMilli(), settled.Add(7*day).UnixMilli(), 80*gibibyte, earningsNow.UnixMilli(),
		3*gibibyte, earningsNow.Add(-3*time.Hour).UnixMilli(),
	))
	fixture.server.SetAnswer(apitest.PathWallets, `{"wallets":[{"coldkey_ss58":"5SecretAddress","consent_scope":"network"}]}`)
	fixture.server.SetAnswer(apitest.PathLedger,
		`{"accounts":[{"cumulative":"5000000000","claimed":"2000000000","pending_cumulative":"6234500000"}],"unavailable_pools":[]}`)
	fixture.server.SetAnswer(apitest.PathSharingDays, fmt.Sprintf(`{"created_time": %q, "providers": [
		{"client_id": "phone-id", "connected": false, "uptime_last_24h": 0.04, "transfer_data_last_24h": 0},
		{"client_id": "attic-id", "connected": true, "uptime_last_24h": 24, "transfer_data_last_24h": 2.5,
			"clients_last_24h": 3, "contracts_last_24h": 5, "search_interest_last_24h": 100},
		{"client_id": "shed-id", "connected": true, "uptime_last_24h": 12.5, "transfer_data_last_24h": 0.25}
	]}`, earningsNow.Add(-time.Minute).Format(time.RFC3339)))
	fixture.server.SetAnswer(apitest.PathDevices, `{"clients": [
		{"client_id": "attic-id", "device_name": "Attic", "connections": [{"connection_host": "alpha"}]}, {"client_id": "shed-id", "device_name": "Shed\u001b[2J"}
	]}`)
	fixture.server.SetAnswer(apitest.PathSharingStatuses, `{"providers": [
		{"client_id": "attic-id", "reason": "none", "reason_code": "none", "admission": {"connected": true, "egress": "pass"}, "appearances": {"appearances_per_minute": [40, 2]}},
		{"client_id": "shed-id", "reason": "not_eligible", "reason_code": "withheld", "appearances": {"appearances_per_minute": [1]}}
	], "provided": {"unpaid_byte_count": 0}}`)
	return fixture
}

func localDate(year int, month time.Month, date int) string {
	return time.Date(year, month, date, 12, 0, 0, 0, time.UTC).Local().Format("2 Jan 2006")
}

// localTime has the date only when that isn't the date of earningsNow, which
// depends on the time zone that the tests run in.
func localTime(moment time.Time) string {
	moment = moment.Local()
	if moment.YearDay() == earningsNow.Local().YearDay() {
		return moment.Format("15:04:05")
	}
	return moment.Format("2 Jan 15:04:05")
}

const deviceTable = `
DEVICE    SHARING               SHARED (24 H)  CONNECTED (24 H)  OFFERED (1 H)
Attic     yes                   2.50 GiB       24.0 h            42 times
Shed[2J   limited by URnetwork  256.00 MiB     12.5 h            1 time
phone-id  signed out            0 B            0.0 h             unknown
`

func weekTable() string {
	return "SETTLEMENT   DATA SHARED  EARNED\n" +
		localDate(2027, 1, 8) + "   3.00 GiB     still counting, up to " + localTime(earningsNow.Add(-3*time.Hour)) + "\n" +
		localDate(2027, 1, 1) + "   80.00 GiB    not settled yet\n" +
		localDate(2026, 12, 25) + "  75.00 GiB    1.2345 SN25α\n" +
		localDate(2026, 12, 18) + "  0 B          nothing\n" +
		localDate(2026, 12, 11) + "  10.00 GiB    unknown\n"
}

func TestEarnings(test *testing.T) {
	fixture := newEarningsFixture(test)
	want := "Ready to claim  3.0000 SN25α\nConfirming      1.2345 SN25α\nClaimed before  2.0000 SN25α\n\n" + weekTable() + deviceTable
	if stdout, stderr := fixture.mustRun("earnings"); stdout != want || stderr != "" {
		test.Errorf("got:\n%s\nwant:\n%s\nstderr: %s", stdout, want, stderr)
	}
	fixture.app.StdoutIsTerminal = true
	if stdout, stderr := fixture.mustRun("earnings"); stdout != want || stderr != "Checking your devices…\n" {
		test.Errorf("in a terminal, got:\n%s\nstderr: %s", stdout, stderr)
	}
}

func TestEarningsJSON(test *testing.T) {
	fixture := newEarningsFixture(test)
	stdout, stderr := fixture.mustRun("earnings", "--json")
	var got any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		test.Fatal(err)
	}
	var want any
	if err := json.Unmarshal([]byte(`{
		"claimable": "3", "confirming": "1.2345", "claimed": "2", "wallet_is_paid": true,
		"weeks": [
			{"state": "counting", "settles": "2027-01-08T12:00:00Z", "shared_bytes": 3221225472, "counted_until": "2026-12-27T19:00:00Z"},
			{"state": "waiting", "settles": "2027-01-01T12:00:00Z", "shared_bytes": 85899345920, "counted_until": "2026-12-27T22:00:00Z"},
			{"state": "settled", "settles": "2026-12-25T12:00:00Z", "shared_bytes": 80530636800, "earned": "1.2345"},
			{"state": "settled", "settles": "2026-12-18T12:00:00Z", "shared_bytes": 0, "earned": "0"},
			{"state": "settled", "settles": "2026-12-11T12:00:00Z", "shared_bytes": 10737418240}
		],
		"devices": [
			{
				"id": "attic-id", "name": "Attic", "online": true,
				"sharing": {"state": "sharing", "reason": "none", "offers_1h": 42, "scores": [], "checks": {
					"connected": true, "clear_location": false, "shares_with_everyone": false, "reliable": false, "speed_measured": false, "websites": "pass"
				}},
				"last_24h": {"shared_bytes": 2684354560, "other_devices": 3, "contracts": 5, "offers": 100, "connected_hours": 24}
			},
			{
				"id": "shed-id", "name": "Shed\u001b[2J", "online": false,
				"sharing": {"state": "limited", "reason": "not_eligible", "offers_1h": 1, "scores": [], "checks": {
					"connected": false, "clear_location": false, "shares_with_everyone": false, "reliable": false, "speed_measured": false, "websites": ""
				}},
				"last_24h": {"shared_bytes": 268435456, "other_devices": 0, "contracts": 0, "offers": 0, "connected_hours": 12.5}
			},
			{
				"id": "phone-id", "name": "phone-id",
				"last_24h": {"shared_bytes": 0, "other_devices": 0, "contracts": 0, "offers": 0, "connected_hours": 0.04}
			}
		],
		"last_24h_as_of": "2026-12-27T21:59:00Z"
	}`), &want); err != nil {
		test.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) || stderr != "" {
		test.Errorf("got:\n%s\nstderr: %s", stdout, stderr)
	}
	if strings.Contains(stdout, "5SecretAddress") {
		test.Error("the address of the wallet is in the output")
	}
}

func TestEarningsShowsWhatItCan(test *testing.T) {
	unavailable := apitest.Fault{Status: http.StatusServiceUnavailable, Body: "Try again."}
	fail := func(fixture *fixture, paths ...string) {
		for _, path := range paths {
			fixture.server.Fail(path, unavailable, unavailable, unavailable)
		}
	}
	const (
		answer         = "URnetwork answered with an error (HTTP 503): Try again.\n"
		statusesError  = "Couldn't read how sharing is going: " + answer
		daysError      = "Couldn't read what your devices shared: " + answer
		withoutFigures = `
DEVICE   SHARING               SHARED (24 H)  CONNECTED (24 H)  OFFERED (1 H)
Attic    yes                   unknown        unknown           42 times
Shed[2J  limited by URnetwork  unknown        unknown           1 time
`
		withoutStatuses = `
DEVICE    SHARING            SHARED (24 H)  CONNECTED (24 H)  OFFERED (1 H)
Attic     not with everyone  2.50 GiB       24.0 h            unknown
Shed[2J   not with everyone  256.00 MiB     12.5 h            unknown
phone-id  signed out         0 B            0.0 h             unknown
`
	)
	for name, given := range map[string]struct {
		paths                  []string
		wantDevices, wantError string
	}{
		"without figures":  {[]string{apitest.PathSharingDays}, withoutFigures, daysError},
		"without statuses": {[]string{apitest.PathSharingStatuses}, withoutStatuses, statusesError},
		// Whether one of them shares isn't known then.
		"without both":        {[]string{apitest.PathSharingDays, apitest.PathSharingStatuses}, "", statusesError + daysError},
		"without the devices": {[]string{apitest.PathDevices}, "", "Couldn't read how your devices are doing: " + answer},
	} {
		test.Run(name, func(test *testing.T) {
			fixture := newEarningsFixture(test)
			fail(fixture, given.paths...)
			stdout, stderr, exitCode := fixture.run("earnings")
			if exitCode != 1 || !strings.HasSuffix(stdout, weekTable()+given.wantDevices) || stderr != "Error: "+given.wantError {
				test.Errorf("ur exits with %d and prints:\n%s\nstderr: %s", exitCode, stdout, stderr)
			}
			fail(fixture, given.paths...)
			stdout, stderr, exitCode = fixture.run("earnings", "--json")
			if exitCode != 1 || !json.Valid([]byte(stdout)) || stderr != "Error: "+given.wantError ||
				strings.Contains(stdout, `"last_24h"`) != strings.Contains(given.wantDevices, "GiB") ||
				strings.Contains(stdout, `"state": "limited"`) != strings.Contains(given.wantDevices, "limited") {
				test.Errorf("ur --json exits with %d and prints:\n%s\nstderr: %s", exitCode, stdout, stderr)
			}
		})
	}

	fixture := newEarningsFixture(test)
	fixture.server.SetAnswer(apitest.PathLedger, `{"accounts":[],"unavailable_pools":[{"no_id":1}]}`)
	stdout, stderr, exitCode := fixture.run("earnings")
	const walletsError = "Error: Couldn't read what you can claim: URnetwork can't read all of it right now.\n"
	if want := "Ready to claim  unknown\n\n" + weekTable() + deviceTable; exitCode != 1 || stdout != want || stderr != walletsError {
		test.Errorf("without a balance, ur exits with %d and prints:\n%s\nstderr: %s", exitCode, stdout, stderr)
	}
	stdout, _, exitCode = fixture.run("earnings", "--json")
	if exitCode != 1 || !json.Valid([]byte(stdout)) || strings.Contains(stdout, "claim") || strings.Contains(stdout, "wallet") {
		test.Errorf("without a balance, ur --json exits with %d and prints:\n%s", exitCode, stdout)
	}
}

// The weeks are on the screen by the time that the devices come.
func TestEarningsCancelled(test *testing.T) {
	fixture := newEarningsFixture(test)
	for _, given := range []struct {
		slowPath, want string
		arguments      []string
	}{
		{apitest.PathWallets, "", []string{"earnings"}},
		{apitest.PathWallets, "", []string{"earnings", "--json"}},
		{apitest.PathSharingDays, "Ready to claim  3.0000 SN25α\nConfirming      1.2345 SN25α\nClaimed before  2.0000 SN25α\n\n" + weekTable(), []string{"earnings"}},
		{apitest.PathSharingDays, "", []string{"earnings", "--json"}},
	} {
		stdout, stderr, exitCode := fixture.runAndCancel(given.slowPath, given.arguments...)
		if stdout != given.want || stderr != "Cancelled.\n" || exitCode != 130 {
			test.Errorf("%q, cancelled during %s, exits with %d and prints:\n%s\nstderr: %s",
				given.arguments, given.slowPath, exitCode, stdout, stderr)
		}
	}
}

func TestEarningsWithoutAWallet(test *testing.T) {
	const noWallet = "Your account has no wallet to pay, so sharing earns nothing. Connect one in URnetwork's app.\n"
	const unpaidWallet = "The wallet on your account isn't set up to be paid now, so sharing earns nothing. Connect it again in URnetwork's app.\n"
	fixture := newEarningsFixture(test)
	fixture.server.SetAnswer(apitest.PathWallets, noWallets)
	if stdout, stderr := fixture.mustRun("earnings"); stdout != weekTable()+deviceTable || stderr != noWallet {
		test.Errorf("got:\n%s\nstderr: %s", stdout, stderr)
	}
	// These wallets aren't paid any more, but what they hold can still be claimed.
	for _, wallet := range []string{
		`{"coldkey_ss58":"5Old"}`, `{"coldkey_ss58":"5Old","consent_scope":"network","from_epoch":1,"through_epoch":12}`,
	} {
		fixture.server.SetAnswer(apitest.PathWallets, `{"wallets":[`+wallet+`]}`)
		if stdout, stderr := fixture.mustRun("earnings"); !strings.HasPrefix(stdout, "Ready to claim  3.0000 SN25α\n") || stderr != unpaidWallet {
			test.Errorf("with the wallet %s, got:\n%s\nstderr: %s", wallet, stdout, stderr)
		}
		if stdout, _ := fixture.mustRun("earnings", "--json"); !strings.Contains(stdout, `"wallet_is_paid": false`) {
			test.Errorf("with the wallet %s, the JSON is:\n%s", wallet, stdout)
		}
	}
}

func TestEarningsWithUnpaidData(test *testing.T) {
	fixture := newEarningsFixture(test)
	fixture.server.SetAnswer(apitest.PathSharingStatuses, `{"providers":[],"provided":{"unpaid_byte_count":1024}}`)
	stdout, stderr := fixture.mustRun("earnings")
	if want := "1.00 KiB of the data in the last settled week earned nothing, because no wallet was connected for it.\n"; stderr != want {
		test.Errorf("stderr is %q, want %q", stderr, want)
	}
	// The list of statuses is complete, so the device has stopped to share.
	if !strings.Contains(stdout, "\nAttic     no          2.50 GiB") {
		test.Errorf("a device that shared but has no status is shown as:\n%s", stdout)
	}
}

// URnetwork can keep the figures of the last 24 hours for hours, so a device that
// is new may only be in the list of statuses.
func TestEarningsOfANewDevice(test *testing.T) {
	fixture := newEarningsFixture(test)
	fixture.server.SetAnswer(apitest.PathSharingDays, noDevices)
	stdout, _ := fixture.mustRun("earnings")
	const want = `
DEVICE   SHARING               SHARED (24 H)  CONNECTED (24 H)  OFFERED (1 H)
Attic    yes                   unknown        unknown           42 times
Shed[2J  limited by URnetwork  unknown        unknown           1 time
`
	if !strings.HasSuffix(stdout, want) {
		test.Errorf("got:\n%s\nwant it to end with:\n%s", stdout, want)
	}
	stdout, _ = fixture.mustRun("earnings", "--json")
	if !strings.Contains(stdout, `"offers_1h": 42`) || strings.Contains(stdout, `"last_24h"`) {
		test.Errorf("the JSON of new devices is:\n%s", stdout)
	}
	fixture.server.SetAnswer(apitest.PathSharingStatuses, `{"providers":[{"client_id":"attic-id","reason_code":"brand_new"}]}`)
	if stdout, _ = fixture.mustRun("earnings"); !strings.Contains(stdout, "Attic   unknown  unknown        unknown           0 times\n") {
		test.Errorf("a device in a state that ur doesn't know gives:\n%s", stdout)
	}
	if stdout, _ = fixture.mustRun("earnings", "--json"); !strings.Contains(stdout, `"state": "brand_new"`) {
		test.Errorf("a device in a state that ur doesn't know gives the JSON:\n%s", stdout)
	}
}

// A device that was just switched on is in neither list, because URnetwork makes
// them only now and then.
func TestEarningsOfADeviceThatWasJustSwitchedOn(test *testing.T) {
	fixture := newEarningsFixture(test)
	fixture.server.SetAnswer(apitest.PathSharingDays, noDevices)
	fixture.server.SetAnswer(apitest.PathSharingStatuses, noDevices)
	fixture.server.SetAnswer(apitest.PathDevices, `{"clients": [
		{"client_id": "attic-id", "device_name": "Attic", "provide_mode": 3}, {"client_id": "shed-id", "device_name": "Shed"}
	]}`)
	const want = `
DEVICE  SHARING      SHARED (24 H)  CONNECTED (24 H)  OFFERED (1 H)
Attic   switched on  unknown        unknown           unknown
`
	if stdout, stderr := fixture.mustRun("earnings"); !strings.HasSuffix(stdout, want) || stderr != "" {
		test.Errorf("got:\n%s\nwant it to end with:\n%s\nstderr: %s", stdout, want, stderr)
	}
	if unknown, stderr := fixture.unknownInJSON("earnings"); unknown != "Attic" || stderr != "" {
		test.Errorf("in the JSON, %q are unknown, and stderr is %q", unknown, stderr)
	}
}

func TestEarningsWithoutSharing(test *testing.T) {
	fixture := newEarningsFixture(test)
	fixture.server.SetAnswer(apitest.PathWallets, noWallets)
	fixture.server.SetAnswer(apitest.PathSharingDays, noDevices)
	fixture.server.SetAnswer(apitest.PathSharingStatuses, noDevices)
	fixture.server.SetAnswer(apitest.PathEpochs, `{"epochs":[{"epoch":1,"end_millis":1000,"amount_rao":"0"}]}`)
	const want = "You haven't shared any data in these weeks.\n\nNone of your devices shares its connection.\n"
	if stdout, stderr := fixture.mustRun("earnings"); stdout != want || stderr != "" {
		test.Errorf("got:\n%s\nstderr: %s", stdout, stderr)
	}
	// A share without an amount isn't nothing, even without data.
	fixture.server.SetAnswer(apitest.PathEpochs, `{"epochs":[{"epoch":1,"end_millis":1000,"share_bps":12,"served_byte_count":0}]}`)
	if stdout, _ := fixture.mustRun("earnings"); !strings.Contains(stdout, "  0 B          unknown\n") {
		test.Errorf("a week with an unknown amount is hidden:\n%s", stdout)
	}
	// Epoch 2 has ended, and URnetwork's answer leaves it out until it is settled.
	fixture.server.SetAnswer(apitest.PathEpochs, `{
		"epochs":[{"epoch":1,"end_millis":1000,"amount_rao":"0"}], "current_epoch":{"epoch":3,"start_millis":2000,"end_millis":3000}
	}`)
	if stdout, _ := fixture.mustRun("earnings"); !strings.Contains(stdout, "  unknown      not settled yet\n") {
		test.Errorf("a week with unknown data is hidden:\n%s", stdout)
	}
	fixture.server.SetAnswer(apitest.PathEpochs, `{"epochs":[]}`)
	if stdout, _ := fixture.mustRun("earnings"); !strings.HasPrefix(stdout, "URnetwork has no weeks to show yet.\n\n") {
		test.Errorf("without weeks, ur prints:\n%s", stdout)
	}
	stdout, _ := fixture.mustRun("earnings", "--json")
	if !strings.Contains(stdout, `"weeks": []`) || !strings.Contains(stdout, `"devices": []`) || strings.Contains(stdout, "as_of") {
		test.Errorf("the JSON of an account that shares nothing is:\n%s", stdout)
	}
}

func TestEarningsOfManyDevices(test *testing.T) {
	fixture := newEarningsFixture(test)
	var providers []string
	for number := range 23 {
		providers = append(providers, fmt.Sprintf(`{"client_id":"device-%02d","transfer_data_last_24h":%d}`, number, number))
	}
	old := earningsNow.Add(-2 * time.Hour)
	fixture.server.SetAnswer(apitest.PathSharingDays, fmt.Sprintf(
		`{"created_time":%q,"providers":[%s]}`, old.Format(time.RFC3339), strings.Join(providers, ","),
	))
	stdout, stderr := fixture.mustRun("earnings")
	if strings.Count(stdout, "device-") != 20 || !strings.Contains(stdout, "device-03") || strings.Contains(stdout, "device-02") {
		test.Errorf("want the 20 busiest devices, got:\n%s", stdout)
	}
	want := "The list leaves out 5 devices. `ur earnings --json` has them all.\n" +
		"URnetwork last looked at your devices at " + localTime(old) + ".\n"
	if stderr != want {
		test.Errorf("stderr is %q, want %q", stderr, want)
	}
	if stdout, _ = fixture.mustRun("earnings", "--json"); strings.Count(stdout, `"id": "device-`) != 23 {
		test.Errorf("the JSON doesn't have every device:\n%s", stdout)
	}
}

// URnetwork describes 32 devices at once, and those that shared the most can be among
// the others.
func TestEarningsOfDevicesThatURnetworkLeavesOut(test *testing.T) {
	fixture := newEarningsFixture(test)
	var providers, devices, statuses []string
	for number := range 40 {
		clientID := fmt.Sprintf("device-%02d", number)
		providers = append(providers, fmt.Sprintf(`{"client_id":%q,"transfer_data_last_24h":%d}`, clientID, number))
		devices = append(devices, fmt.Sprintf(`{"client_id":%q,"provide_mode":3}`, clientID))
		status := fmt.Sprintf(`{"client_id":%q,"reason_code":"none"}`, clientID)
		if number < 32 {
			statuses = append(statuses, status)
		}
		fixture.server.SetAnswer(apitest.PathSharingStatuses+"?client_id="+clientID, `{"providers":[`+status+`]}`)
	}
	fixture.server.SetAnswer(apitest.PathSharingDays, `{"providers":[`+strings.Join(providers, ",")+`]}`)
	fixture.server.SetAnswer(apitest.PathDevices, `{"clients":[`+strings.Join(devices, ",")+`]}`)
	fixture.server.SetAnswer(apitest.PathSharingStatuses, `{"truncated":true,"providers":[`+strings.Join(statuses, ",")+`]}`)

	const left = "The list leaves out 20 devices. `ur earnings --json` has them all.\n"
	stdout, stderr := fixture.mustRun("earnings")
	if strings.Count(stdout, "  yes  ") != 20 || stderr != left {
		test.Errorf("got:\n%s\nstderr: %s", stdout, stderr)
	}
	if asked := len(fixture.server.Requests(apitest.PathSharingStatuses)); asked != 1+8 {
		test.Errorf("ur asked %d times, want once for all devices and once for each of the 8 that are shown without a status", asked)
	}

	fixture.server.SetAnswer(apitest.PathSharingStatuses+"?client_id=device-35", `{"error":{"message":"Not now."}}`)
	stdout, stderr, exitCode := fixture.run("earnings")
	if exitCode != 1 || strings.Count(stdout, "  yes  ") != 19 || !strings.Contains(stdout, "\ndevice-35  switched on  ") ||
		stderr != left+"Error: Couldn't read how sharing is going: Not now.\n" {
		test.Errorf("ur exits with %d and prints:\n%s\nstderr: %s", exitCode, stdout, stderr)
	}

	// The JSON has every device, which would be too many to ask about.
	before := len(fixture.server.Requests(apitest.PathSharingStatuses))
	unknown, stderr := fixture.unknownInJSON("earnings")
	if want := "device-39, device-38, device-37, device-36, device-35, device-34, device-33, device-32"; unknown != want || stderr != leftOutNote {
		test.Errorf("in the JSON, %q are unknown, want %q, and stderr is %q", unknown, want, stderr)
	}
	if asked := len(fixture.server.Requests(apitest.PathSharingStatuses)) - before; asked != 1 {
		test.Errorf("ur --json asked %d times, want once", asked)
	}
}

func TestEarningsWithLongNames(test *testing.T) {
	fixture := newEarningsFixture(test)
	const long = "The computer under the stairs in the hallway"
	fixture.server.SetAnswer(apitest.PathDevices, `{"clients":[{"client_id":"attic-id","device_name":"`+long+`"}]}`)
	if stdout, _ := fixture.mustRun("earnings"); !strings.Contains(stdout, "\nThe computer under the stairs in the ha…  yes  ") {
		test.Errorf("got:\n%s", stdout)
	}
	if stdout, _ := fixture.mustRun("earnings", "--json"); !strings.Contains(stdout, `"name": "`+long+`"`) {
		test.Errorf("the JSON is:\n%s", stdout)
	}
}

func TestEarningsWeeks(test *testing.T) {
	fixture := newEarningsFixture(test)
	fixture.server.SetAnswer(apitest.PathEpochs, `{}`) // for any other number of weeks
	fixture.server.SetAnswer(apitest.PathEpochs+"?limit=8", `{"epochs":[{"epoch":1,"amount_rao":"8","served_byte_count":1}]}`)
	fixture.server.SetAnswer(apitest.PathEpochs+"?limit=104", `{"epochs":[{"epoch":1,"amount_rao":"104","served_byte_count":1}]}`)
	for want, arguments := range map[string][]string{
		" 0.000000008 SN25α\n": {"earnings"}, " 0.000000104 SN25α\n": {"earnings", "--weeks", "104"},
	} {
		if stdout, _ := fixture.mustRun(arguments...); !strings.Contains(stdout, want) {
			test.Errorf("%q prints:\n%s", arguments, stdout)
		}
	}
	for _, weeks := range []string{"0", "-1", "105"} {
		fixture.mustFail("--weeks must be between 1 and 104.", "earnings", "--weeks", weeks)
	}
}

func TestEarningsProblems(test *testing.T) {
	newFixture(test).mustFail("You're not signed in. Run `ur login` first.", "earnings")
	fixture := newEarningsFixture(test)
	fixture.server.SetAnswer(apitest.PathEpochs, `{}`)
	fixture.mustFail("URnetwork's answer doesn't say what you have earned.", "earnings")
	fixture.mustFail("URnetwork's answer doesn't say what you have earned.", "earnings", "--json")
}
