package api_test

import (
	"context"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/api/apitest"
)

func newServerAndClient(test *testing.T) (*apitest.Server, *api.Client) {
	test.Helper()
	server := apitest.NewServer(test)
	return server, newClient(test, server)
}

func TestAlpha(test *testing.T) {
	for amount, want := range map[api.Alpha]struct{ shown, exact string }{
		0:                     {"0.0000 SN25α", "0"},
		1:                     {"0.000000001 SN25α", "0.000000001"},
		99_990:                {"0.00009999 SN25α", "0.00009999"},
		100_000:               {"0.0001 SN25α", "0.0001"},
		3_241_049_999:         {"3.2410 SN25α", "3.241049999"},
		3_241_050_000:         {"3.2411 SN25α", "3.24105"},
		999_999_999:           {"1.0000 SN25α", "0.999999999"},
		20_000_000_000:        {"20.0000 SN25α", "20"},
		9_223_372_036_854_775: {"9223372.0369 SN25α", "9223372.036854775"},
		math.MaxInt64:         {"9223372036.8548 SN25α", "9223372036.854775807"},
	} {
		if amount.String() != want.shown || amount.Decimal() != want.exact {
			test.Errorf("%d is %q and %q, want %q and %q", int64(amount), amount.String(), amount.Decimal(), want.shown, want.exact)
		}
	}
}

func TestEpochs(test *testing.T) {
	server, client := newServerAndClient(test)
	server.SetAnswer(apitest.PathEpochs+"?limit=3", `{
		"epochs": [
			{"epoch": 7, "start_millis": 1000, "end_millis": 2000, "points": 1.5, "share_bps": 0, "amount_rao": "1500", "served_byte_count": 70},
			{"epoch": 6, "start_millis": 0, "end_millis": 1000, "points": 1, "share_bps": 12, "served_byte_count": 60},
			{"epoch": 5, "start_millis": 0, "end_millis": 0, "points": 0, "share_bps": 0, "served_byte_count": 0}
		],
		"current_epoch": {"epoch": 8, "start_millis": 2000, "end_millis": 3000, "served_byte_count": 80, "as_of_millis": 2500},
		"current_block": {"block_number": 9, "start_millis": 2100, "end_millis": 3100, "served_byte_count": 90, "as_of_millis": 2600, "epoch": 9}
	}`)
	epochs, err := client.Epochs(context.Background(), 3)
	if err != nil {
		test.Fatal(err)
	}
	if len(epochs.Settled) != 3 {
		test.Fatalf("got %d settled epochs, want 3", len(epochs.Settled))
	}
	paid, unclear, nothing := epochs.Settled[0], epochs.Settled[1], epochs.Settled[2]
	if paid.Number != 7 || !paid.End.Equal(time.UnixMilli(2000)) || paid.SharedBytes != 70 || paid.Earned == nil || *paid.Earned != 1500 {
		test.Errorf("the paid epoch is %+v", paid)
	}
	if unclear.Earned != nil {
		test.Errorf("an epoch with a share but no amount earned %v, want nil", *unclear.Earned)
	}
	if nothing.Earned == nil || *nothing.Earned != 0 {
		test.Errorf("an epoch without a share earned %v, want 0", nothing.Earned)
	}
	wantOpen := api.OpenEpoch{
		Number: 8, Start: time.UnixMilli(2000), End: time.UnixMilli(3000), SharedBytes: 80, CountedUntil: time.UnixMilli(2500),
	}
	if epochs.Open == nil || *epochs.Open != wantOpen {
		test.Errorf("the open epoch is %+v, want %+v", epochs.Open, wantOpen)
	}
	wantBlock := api.OpenBlock{Epoch: 9, SharedBytes: 90, CountedUntil: time.UnixMilli(2600)}
	if epochs.Block == nil || *epochs.Block != wantBlock {
		test.Errorf("the open block is %+v, want %+v", epochs.Block, wantBlock)
	}
}

func TestEpochsProblems(test *testing.T) {
	for body, want := range map[string]string{
		`{}`: "URnetwork's answer doesn't say what you have earned",
		`{"epochs":[{"epoch":1,"amount_rao":"1.5"}]}`:                  `URnetwork sent an amount that ur can't read: "1.5"`,
		`{"epochs":[{"epoch":1,"amount_rao":"-3"}]}`:                   `URnetwork sent an amount that ur can't read: "-3"`,
		`{"epochs":[],"error":{"message":"No account."}}`:              "No account.",
		`{"epochs":[{"epoch":1,"amount_rao":"99999999999999999999"}]}`: "that ur can't read",
	} {
		server, client := newServerAndClient(test)
		server.SetAnswer(apitest.PathEpochs, body)
		if _, err := client.Epochs(context.Background(), 1); err == nil || !strings.Contains(err.Error(), want) {
			test.Errorf("%s gives the error %v, want %q", body, err, want)
		}
	}
	server, client := newServerAndClient(test)
	server.SetAnswer(apitest.PathEpochs, `{"epochs":[]}`)
	if epochs, err := client.Epochs(context.Background(), 1); err != nil || epochs.Open != nil || epochs.Block != nil {
		test.Errorf("an account without epochs gives %+v and %v", epochs, err)
	}
}

func TestWalletBalance(test *testing.T) {
	server, client := newServerAndClient(test)
	server.SetAnswer(apitest.PathLedger+"?coldkey=5Wallet&partial=true", `{"coldkey": "0x00", "accounts": [
		{"label": "Pool 1", "cumulative": "1000", "claimed": "400", "pending_cumulative": "1250"},
		{"label": "Pool 2", "cumulative": "10", "claimed": "10", "pending_cumulative": null},
		{"label": "Capture the flag", "cumulative": "0", "claimed": "0", "pending_cumulative": "5"}
	], "unavailable_pools": []}`)
	balance, err := client.WalletBalance(context.Background(), "5Wallet")
	if err != nil {
		test.Fatal(err)
	}
	if want := (api.WalletBalance{Claimed: 410, Claimable: 600, Confirming: 255}); balance != want {
		test.Errorf("the balance is %+v, want %+v", balance, want)
	}
}

func TestWalletBalanceProblems(test *testing.T) {
	for body, want := range map[string]string{
		`{}`: "URnetwork can't read all of it right now",
		`{"accounts":[],"unavailable_pools":[{"no_id":1,"label":"Pool 1"}]}`:             "URnetwork can't read all of it right now",
		`{"accounts":[{"cumulative":"","claimed":"0"}]}`:                                 "that ur can't read",
		`{"accounts":[{"cumulative":"1","claimed":"x"}]}`:                                "that ur can't read",
		`{"accounts":[{"cumulative":"1","claimed":"1","pending_cumulative":"nothing"}]}`: "that ur can't read",
	} {
		server, client := newServerAndClient(test)
		server.SetAnswer(apitest.PathLedger, body)
		if _, err := client.WalletBalance(context.Background(), "5Wallet"); err == nil || !strings.Contains(err.Error(), want) {
			test.Errorf("%s gives the error %v, want %q", body, err, want)
		}
	}
}

// The ledger answers with problem details, which would otherwise be shown as
// JSON.
func TestProblemDetailsAreReadable(test *testing.T) {
	for body, want := range map[string]string{
		`{"type":"about:blank","title":"Bad address","status":400,"detail":"The coldkey is not valid."}`: "(HTTP 400): The coldkey is not valid.",
		`{"type":"about:blank","title":"Bad address","status":400}`:                                      "(HTTP 400): Bad address",
		`{"other":1}`: `(HTTP 400): {"other":1}`,
	} {
		server, client := newServerAndClient(test)
		server.Fail(apitest.PathLedger, apitest.Fault{Status: http.StatusBadRequest, Body: body})
		if _, err := client.WalletBalance(context.Background(), "5Wallet"); err == nil || !strings.HasSuffix(err.Error(), want) {
			test.Errorf("%s gives the error %v, want %q", body, err, want)
		}
	}
}

func TestSharingDays(test *testing.T) {
	server, client := newServerAndClient(test)
	server.SetAnswer(apitest.PathSharingDays, `{"created_time": "2026-12-27T12:00:00.5Z", "providers": [
		{"client_id": "one", "connected": true, "uptime_last_24h": 1.13, "transfer_data_last_24h": 1.5, "payout_last_24h": 0},
		{"client_id": "two-connections", "connected": true, "uptime_last_24h": 47.9, "transfer_data_last_24h": 0}
	]}`)
	days, madeAt, err := client.SharingDays(context.Background())
	if err != nil {
		test.Fatal(err)
	}
	want := []api.SharingDay{
		{ClientID: "one", Connected: true, ConnectedTime: time.Hour + 468*time.Second, SharedBytes: 3 << 29},
		{ClientID: "two-connections", Connected: true, ConnectedTime: 24 * time.Hour},
	}
	if !slices.Equal(days, want) || !madeAt.Equal(time.Date(2026, 12, 27, 12, 0, 0, 5e8, time.UTC)) {
		test.Errorf("got %+v at %v, want %+v", days, madeAt, want)
	}
}

func TestSharingStatuses(test *testing.T) {
	server, client := newServerAndClient(test)
	server.SetAnswer(apitest.PathSharingStatuses+"?format=compact", `{"providers": [
		{"client_id": "one", "reason": "none", "reason_code": "none",
			"appearances": {"start_minute": 1, "bucket_seconds": 60, "appearances_per_minute": [3, 0, 4]}},
		{"client_id": "two", "reason": "not_providing", "reason_code": "not_providing"}
	], "provided": {"epoch": 3, "usage_byte_count": 9, "unpaid_byte_count": 5}}`)
	statuses, err := client.SharingStatuses(context.Background())
	if err != nil {
		test.Fatal(err)
	}
	want := []api.SharingStatus{
		{ClientID: "one", State: api.SharingFine, Offers: 7}, {ClientID: "two", State: api.SharingTurnedOff},
	}
	if len(statuses.Devices) != 2 || statuses.Devices[0] != want[0] || statuses.Devices[1] != want[1] || statuses.UnpaidBytes != 5 {
		test.Errorf("got %+v, want %+v and 5 unpaid bytes", statuses, want)
	}
}
