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
		{"client_id": "attic-id", "connected": true, "uptime_last_24h": 24, "transfer_data_last_24h": 2.5},
		{"client_id": "shed-id", "connected": true, "uptime_last_24h": 12.5, "transfer_data_last_24h": 0.25}
	]}`, earningsNow.Add(-time.Minute).Format(time.RFC3339)))
	fixture.server.SetAnswer(apitest.PathDevices, `{"clients": [
		{"client_id": "attic-id", "device_name": "Attic"}, {"client_id": "shed-id", "device_name": "Shed\u001b[2J"}
	]}`)
	fixture.server.SetAnswer(apitest.PathSharingStatuses, `{"providers": [
		{"client_id": "attic-id", "reason_code": "none", "appearances": {"appearances_per_minute": [40, 2]}},
		{"client_id": "shed-id", "reason_code": "withheld", "appearances": {"appearances_per_minute": [1]}}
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
DEVICE    STATUS                SHARED (24 H)  CONNECTED (24 H)  OFFERED (1 H)
Attic     sharing               2.50 GiB       24.0 h            42 times
Shed[2J   limited by URnetwork  256.00 MiB     12.5 h            1 time
phone-id  not connected         0 B            0.0 h             unknown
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
		"claimable": "3", "confirming": "1.2345", "claimed": "2", "wallet_connected": true,
		"weeks": [
			{"state": "counting", "settles": "2027-01-08T12:00:00Z", "shared_bytes": 3221225472, "counted_until": "2026-12-27T19:00:00Z"},
			{"state": "waiting", "settles": "2027-01-01T12:00:00Z", "shared_bytes": 85899345920, "counted_until": "2026-12-27T22:00:00Z"},
			{"state": "settled", "settles": "2026-12-25T12:00:00Z", "shared_bytes": 80530636800, "earned": "1.2345"},
			{"state": "settled", "settles": "2026-12-18T12:00:00Z", "shared_bytes": 0, "earned": "0"},
			{"state": "settled", "settles": "2026-12-11T12:00:00Z", "shared_bytes": 10737418240}
		],
		"devices": [
			{"id": "attic-id", "name": "Attic", "connected": true, "shared_bytes_24h": 2684354560, "connected_hours_24h": 24, "state": "none", "offers_1h": 42},
			{"id": "shed-id", "name": "Shed\u001b[2J", "connected": true, "shared_bytes_24h": 268435456, "connected_hours_24h": 12.5, "state": "withheld", "offers_1h": 1},
			{"id": "phone-id", "name": "phone-id", "connected": false, "shared_bytes_24h": 0, "connected_hours_24h": 0.04}
		],
		"devices_as_of": "2026-12-27T21:59:00Z"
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
	unavailable := apitest.Fault{Status: http.StatusServiceUnavailable, Body: "Cached response is temporarily unavailable."}
	const devicesError = "Error: Couldn't read how your devices are doing: URnetwork answered with an error (HTTP 503): " +
		"Cached response is temporarily unavailable.\n"

	fixture := newEarningsFixture(test)
	fixture.server.Fail(apitest.PathSharingDays, unavailable, unavailable, unavailable)
	stdout, stderr, exitCode := fixture.run("earnings")
	if exitCode != 1 || !strings.HasSuffix(stdout, weekTable()) || stderr != devicesError {
		test.Errorf("without devices, ur exits with %d and prints:\n%s\nstderr: %s", exitCode, stdout, stderr)
	}
	fixture.server.Fail(apitest.PathSharingDays, unavailable, unavailable, unavailable)
	stdout, stderr, exitCode = fixture.run("earnings", "--json")
	if exitCode != 1 || !json.Valid([]byte(stdout)) || strings.Contains(stdout, "devices") || stderr != devicesError {
		test.Errorf("without devices, ur --json exits with %d and prints:\n%s\nstderr: %s", exitCode, stdout, stderr)
	}

	fixture.server.SetAnswer(apitest.PathLedger, `{"accounts":[],"unavailable_pools":[{"no_id":1}]}`)
	stdout, stderr, exitCode = fixture.run("earnings")
	const walletsError = "Error: Couldn't read what you can claim: URnetwork can't read all of it right now.\n"
	if want := "Ready to claim  unknown\n\n" + weekTable() + deviceTable; exitCode != 1 || stdout != want || stderr != walletsError {
		test.Errorf("without a balance, ur exits with %d and prints:\n%s\nstderr: %s", exitCode, stdout, stderr)
	}
	stdout, _, exitCode = fixture.run("earnings", "--json")
	if exitCode != 1 || !json.Valid([]byte(stdout)) || strings.Contains(stdout, "claim") || strings.Contains(stdout, "wallet") {
		test.Errorf("without a balance, ur --json exits with %d and prints:\n%s", exitCode, stdout)
	}
}

func TestEarningsWithoutAWallet(test *testing.T) {
	const note = "Your account has no wallet to pay, so sharing earns nothing. Connect one in URnetwork's app.\n"
	fixture := newEarningsFixture(test)
	fixture.server.SetAnswer(apitest.PathWallets, noWallets)
	if stdout, stderr := fixture.mustRun("earnings"); stdout != weekTable()+deviceTable || stderr != note {
		test.Errorf("got:\n%s\nstderr: %s", stdout, stderr)
	}
	// These wallets aren't paid any more, but what they hold can still be claimed.
	for _, wallet := range []string{
		`{"coldkey_ss58":"5Old"}`, `{"coldkey_ss58":"5Old","consent_scope":"network","from_epoch":1,"through_epoch":12}`,
	} {
		fixture.server.SetAnswer(apitest.PathWallets, `{"wallets":[`+wallet+`]}`)
		if stdout, stderr := fixture.mustRun("earnings"); !strings.HasPrefix(stdout, "Ready to claim  3.0000 SN25α\n") || stderr != note {
			test.Errorf("with the wallet %s, got:\n%s\nstderr: %s", wallet, stdout, stderr)
		}
		if stdout, _ := fixture.mustRun("earnings", "--json"); !strings.Contains(stdout, `"wallet_connected": false`) {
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
	if !strings.Contains(stdout, "\nAttic     connected      2.50 GiB") {
		test.Errorf("a device without a status isn't shown as connected:\n%s", stdout)
	}
}

// URnetwork can keep the figures of the last 24 hours for hours, so a device that
// is new may only be in the list of statuses.
func TestEarningsOfANewDevice(test *testing.T) {
	fixture := newEarningsFixture(test)
	fixture.server.SetAnswer(apitest.PathSharingDays, noDevices)
	stdout, _ := fixture.mustRun("earnings")
	const want = `
DEVICE   STATUS                SHARED (24 H)  CONNECTED (24 H)  OFFERED (1 H)
Attic    sharing               unknown        unknown           42 times
Shed[2J  limited by URnetwork  unknown        unknown           1 time
`
	if !strings.HasSuffix(stdout, want) {
		test.Errorf("got:\n%s\nwant it to end with:\n%s", stdout, want)
	}
	stdout, _ = fixture.mustRun("earnings", "--json")
	if !strings.Contains(stdout, `"offers_1h": 42`) || strings.Contains(stdout, "_24h") || strings.Contains(stdout, `"connected"`) {
		test.Errorf("the JSON of new devices is:\n%s", stdout)
	}
	fixture.server.SetAnswer(apitest.PathSharingStatuses, `{"providers":[{"client_id":"attic-id","reason_code":"brand_new"}]}`)
	if stdout, _ = fixture.mustRun("earnings"); !strings.Contains(stdout, "Attic   unknown  unknown        unknown           0 times\n") {
		test.Errorf("a device in a state that ur doesn't know gives:\n%s", stdout)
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
