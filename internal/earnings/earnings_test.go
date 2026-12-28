package earnings_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/api/apitest"
	"github.com/synmux/ur/internal/earnings"
)

const week = 7 * 24 * time.Hour

var friday = time.Date(2026, 12, 25, 18, 30, 0, 0, time.UTC)

func newClient(test *testing.T) (*apitest.Server, *api.Client) {
	test.Helper()
	server := apitest.NewServer(test)
	server.Accept("good-token")
	client, err := api.New(server.URL, "good-token", api.WithRetryDelay(time.Millisecond))
	if err != nil {
		test.Fatal(err)
	}
	return server, client
}

// seen is a week without pointers, for comparing.
type seen struct {
	state   earnings.State
	settles time.Time
	shared  int64
	earned  api.Alpha
	counted time.Time
}

const missing = -1

func look(weeks []earnings.Week) []seen {
	var all []seen
	for _, one := range weeks {
		described := seen{state: one.State, settles: one.Settles, shared: missing, earned: missing, counted: one.CountedUntil}
		if one.SharedBytes != nil {
			described.shared = *one.SharedBytes
		}
		if one.Earned != nil {
			described.earned = *one.Earned
		}
		all = append(all, described)
	}
	return all
}

func TestWeeks(test *testing.T) {
	earned := api.Alpha(5)
	settled := []api.Epoch{
		{Number: 11, End: friday, Earned: &earned, SharedBytes: 110}, {Number: 10, End: friday.Add(-week), SharedBytes: 100},
	}
	wantSettled := []seen{
		{state: earnings.Settled, settles: friday, shared: 110, earned: 5},
		{state: earnings.Settled, settles: friday.Add(-week), shared: 100, earned: missing},
	}
	counted := friday.Add(48 * time.Hour)
	open := func(number int64) *api.OpenEpoch {
		start := friday.Add(time.Duration(number-12) * week)
		return &api.OpenEpoch{Number: number, Start: start, End: start.Add(week), SharedBytes: 120, CountedUntil: counted}
	}
	block := func(epoch int64) *api.OpenBlock {
		return &api.OpenBlock{Epoch: epoch, SharedBytes: 130, CountedUntil: counted}
	}
	for name, given := range map[string]struct {
		epochs api.Epochs
		want   []seen
	}{
		"from Sunday to Friday, the open week is complete and the next one grows": {
			api.Epochs{Settled: settled, Open: open(12), Block: block(13)},
			append([]seen{
				{earnings.Counting, friday.Add(2 * week), 130, missing, counted},
				{earnings.Waiting, friday.Add(week), 120, missing, counted},
			}, wantSettled...),
		},
		"a block that belongs two weeks ahead": {
			api.Epochs{Settled: settled, Open: open(12), Block: block(14)},
			append([]seen{
				{earnings.Counting, friday.Add(3 * week), 130, missing, counted},
				{earnings.Waiting, friday.Add(week), 120, missing, counted},
			}, wantSettled...),
		},
		"from Friday to Sunday, the open week still grows": {
			api.Epochs{Settled: settled, Open: open(12), Block: block(12)},
			append([]seen{{earnings.Counting, friday.Add(week), 120, missing, counted}}, wantSettled...),
		},
		"a week that has ended but isn't settled": {
			api.Epochs{Settled: settled, Open: open(13), Block: block(13)},
			append([]seen{
				{earnings.Counting, friday.Add(2 * week), 120, missing, counted},
				{earnings.Waiting, friday.Add(week), missing, missing, time.Time{}},
			}, wantSettled...),
		},
		"many weeks that aren't settled": {
			api.Epochs{Settled: settled[:1], Open: open(40)},
			[]seen{
				{earnings.Counting, friday.Add(29 * week), 120, missing, counted},
				{earnings.Waiting, friday.Add(28 * week), missing, missing, time.Time{}},
				{earnings.Waiting, friday.Add(27 * week), missing, missing, time.Time{}},
				{earnings.Waiting, friday.Add(26 * week), missing, missing, time.Time{}},
				{earnings.Waiting, friday.Add(25 * week), missing, missing, time.Time{}},
				wantSettled[0],
			},
		},
		"only the open block": {
			api.Epochs{Block: block(1)}, []seen{{earnings.Counting, time.Time{}, 130, missing, counted}},
		},
		"only settled weeks": {api.Epochs{Settled: settled}, wantSettled},
		"nothing":            {api.Epochs{}, nil},
	} {
		test.Run(name, func(test *testing.T) {
			if got := look(earnings.Weeks(given.epochs)); !slices.Equal(got, given.want) {
				test.Errorf("got:\n%+v\nwant:\n%+v", got, given.want)
			}
		})
	}
}

func TestReadWalletsCountsEachWalletOnce(test *testing.T) {
	server, client := newClient(test)
	server.SetAnswer(apitest.PathWallets, `{"wallets": [
		{"coldkey_ss58": "5One"}, {"coldkey_ss58": "5One", "client_id": "a", "consent_scope": "provider", "through_epoch": 9},
		{"coldkey_ss58": "5Two", "client_id": "b"}, {"coldkey_ss58": ""}
	]}`)
	server.SetAnswer(apitest.PathLedger+"?coldkey=5One&partial=true",
		`{"accounts":[{"cumulative":"30","claimed":"10","pending_cumulative":"35"}],"unavailable_pools":[]}`)
	server.SetAnswer(apitest.PathLedger+"?coldkey=5Two&partial=true",
		`{"accounts":[{"cumulative":"4","claimed":"1","pending_cumulative":null}],"unavailable_pools":[]}`)
	wallets, err := earnings.ReadWallets(context.Background(), client)
	if err != nil {
		test.Fatal(err)
	}
	want := earnings.Wallets{WalletBalance: api.WalletBalance{Claimed: 11, Claimable: 23, Confirming: 5}, AnyConnected: true, PaidThrough: 9}
	if wallets != want {
		test.Errorf("got %+v, want %+v", wallets, want)
	}
}

func TestReadWalletsThatAreNotPaid(test *testing.T) {
	server, client := newClient(test)
	server.SetAnswer(apitest.PathWallets, `{"wallets":[]}`)
	if wallets, err := earnings.ReadWallets(context.Background(), client); err != nil || wallets != (earnings.Wallets{}) {
		test.Errorf("no wallets give %+v and %v", wallets, err)
	}
	server.SetAnswer(apitest.PathWallets, `{"wallets":[{"coldkey_ss58":""}]}`)
	if wallets, err := earnings.ReadWallets(context.Background(), client); err != nil || wallets != (earnings.Wallets{}) {
		test.Errorf("a wallet without an address gives %+v and %v", wallets, err)
	}
	server.SetAnswer(apitest.PathWallets, `{"wallets":[{"coldkey_ss58":"5One"}]}`)
	server.SetAnswer(apitest.PathLedger, `{"accounts":[],"unavailable_pools":[]}`)
	if wallets, err := earnings.ReadWallets(context.Background(), client); err != nil || wallets != (earnings.Wallets{AnyConnected: true}) {
		test.Errorf("a wallet that isn't for earnings gives %+v and %v", wallets, err)
	}
}

func TestArePaidIn(test *testing.T) {
	server, client := newClient(test)
	server.SetAnswer(apitest.PathLedger, `{"accounts":[],"unavailable_pools":[]}`)
	for connected, want := range map[string]map[int64]bool{
		``: {0: false, 5: false},
		`{"coldkey_ss58":"5One","through_epoch":9}`:     {0: false, 5: false},
		`{"coldkey_ss58":"","consent_scope":"network"}`: {0: false, 5: false},
		`{"coldkey_ss58":"5One","consent_scope":"network","from_epoch":3,"through_epoch":9}`: {
			0: true, 2: true, 9: true, 10: false,
		},
		`{"coldkey_ss58":"5One","consent_scope":"network","through_epoch":9},
			{"coldkey_ss58":"5One","consent_scope":"provider","through_epoch":4}`: {9: true, 10: false},
		`{"coldkey_ss58":"5One","consent_scope":"hotkey"}`: {0: true, 1000: true},
	} {
		server.SetAnswer(apitest.PathWallets, `{"wallets":[`+connected+`]}`)
		wallets, err := earnings.ReadWallets(context.Background(), client)
		if err != nil {
			test.Fatal(err)
		}
		for epoch, isPaid := range want {
			if wallets.ArePaidIn(epoch) != isPaid {
				test.Errorf("with the wallets [%s], ArePaidIn(%d) = %t, want %t", connected, epoch, !isPaid, isPaid)
			}
		}
	}
}

func TestCurrentEpoch(test *testing.T) {
	open, block := &api.OpenEpoch{Number: 12}, &api.OpenBlock{Epoch: 13}
	for want, epochs := range map[int64]api.Epochs{0: {}, 12: {Open: open}, 13: {Open: open, Block: block}} {
		if got := earnings.CurrentEpoch(epochs); got != want {
			test.Errorf("CurrentEpoch = %d, want %d", got, want)
		}
	}
}

func TestReadDevices(test *testing.T) {
	server, client := newClient(test)
	server.SetAnswer(apitest.PathSharingDays, `{"created_time": "2026-12-27T12:00:00Z", "providers": [
		{"client_id": "idle", "transfer_data_last_24h": 0},
		{"client_id": "busy", "transfer_data_last_24h": 2, "connected": true},
		{"client_id": "also idle", "transfer_data_last_24h": 0}
	]}`)
	server.SetAnswer(apitest.PathDevices, `{"clients": [
		{"client_id": "busy", "device_name": "Attic", "description": "ignored"},
		{"client_id": "idle", "device_name": "", "description": "Shed"}, {"client_id": "phone", "device_name": "Not sharing"},
		{"client_id": "just begun", "device_name": "Barn", "provide_mode": 3}
	]}`)
	server.SetAnswer(apitest.PathSharingStatuses, `{"providers": [
		{"client_id": "new", "reason_code": "warming_up"},
		{"client_id": "busy", "reason_code": "slow", "appearances": {"appearances_per_minute": [2]}}
	], "provided": {"unpaid_byte_count": 8}}`)
	devices, err := earnings.ReadDevices(context.Background(), client)
	if err != nil {
		test.Fatal(err)
	}
	var names []string
	for _, device := range devices.List {
		names = append(names, device.Name)
	}
	if want := []string{"Attic", "Shed", "also idle", "Barn", "new"}; !slices.Equal(names, want) {
		test.Fatalf("the devices are %q, want %q", names, want)
	}
	if status := devices.List[0].Status; status == nil || status.State != api.SharingSlow || status.Offers != 2 {
		test.Errorf("the status of the busy device is %+v", status)
	}
	if devices.List[1].Status != nil {
		test.Error("a device that URnetwork left out has a status")
	}
	if added := devices.List[4]; added.Day != nil || added.Status == nil || added.Status.State != api.SharingWarmingUp {
		test.Errorf("the device that has no figures yet is %+v", added)
	}
	if devices.UnpaidBytes != 8 || !devices.MadeAt.Equal(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)) {
		test.Errorf("got %d unpaid bytes at %v", devices.UnpaidBytes, devices.MadeAt)
	}
}

func TestReadDevicesKeepsWhatItHas(test *testing.T) {
	server, client := newClient(test)
	server.SetAnswer(apitest.PathDevices, `{"clients": [{"client_id": "attic"}, {"client_id": "shed"}]}`)
	server.SetAnswer(apitest.PathSharingDays, `{"providers": [{"client_id": "shed", "transfer_data_last_24h": 1}]}`)
	server.SetAnswer(apitest.PathSharingStatuses, `{"providers": [{"client_id": "attic", "reason_code": "slow"}]}`)
	server.Fail(apitest.PathSharingDays, apitest.Fault{Status: http.StatusTeapot, Body: "No."})
	devices, err := earnings.ReadDevices(context.Background(), client)
	if err != nil || devices.DaysErr == nil || devices.StatusesErr != nil || len(devices.List) != 1 || devices.List[0].Name != "attic" {
		test.Errorf("without figures, got %+v and the error %v", devices, err)
	}
	server.Fail(apitest.PathSharingStatuses, apitest.Fault{Status: http.StatusTeapot, Body: "No."})
	devices, err = earnings.ReadDevices(context.Background(), client)
	if err != nil || devices.DaysErr != nil || devices.StatusesErr == nil || len(devices.List) != 1 || devices.List[0].Name != "shed" {
		test.Errorf("without statuses, got %+v and the error %v", devices, err)
	}
}

// The other requests are given up when one fails, and must not hide why.
func TestReadDevicesReportsWhyThereAreNone(test *testing.T) {
	server, client := newClient(test)
	server.SetAnswer(apitest.PathSharingDays, `{}`)
	server.SetAnswer(apitest.PathDevices, `{}`)
	server.SetAnswer(apitest.PathSharingStatuses, `{}`)
	server.Fail(apitest.PathDevices, apitest.Fault{Status: http.StatusTeapot, Body: "No."})
	_, err := earnings.ReadDevices(context.Background(), client)
	var statusError *api.StatusError
	if !errors.As(err, &statusError) || statusError.StatusCode != http.StatusTeapot {
		test.Errorf("got the error %v, want the one from the devices", err)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := earnings.ReadDevices(cancelled, client); !errors.Is(err, context.Canceled) {
		test.Errorf("got the error %v after cancelling", err)
	}
}
