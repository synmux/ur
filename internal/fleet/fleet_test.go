package fleet_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/api/apitest"
	"github.com/synmux/ur/internal/fleet"
)

func newClient(test *testing.T) (*apitest.Server, *api.Client) {
	test.Helper()
	server := apitest.NewServer(test)
	server.Accept("token")
	client, err := api.New(server.URL, "token", api.WithRetryDelay(time.Millisecond))
	if err != nil {
		test.Fatal(err)
	}
	server.SetAnswer(apitest.PathDevices, `{"clients": [
		{"client_id": "old", "device_name": "Old phone", "auth_time": "2026-12-01T00:00:00Z"},
		{"client_id": "shed", "description": "Shed", "provide_mode": 3, "connections": [{"connect_time": "2026-12-27T00:00:00Z"}]},
		{"client_id": "recent", "auth_time": "2026-12-26T00:00:00Z"},
		{"client_id": "attic", "device_name": "Attic", "description": "Loft", "connections": [{"connect_time": "2026-12-20T00:00:00Z"}]}
	]}`)
	server.SetAnswer(apitest.PathSharingDays, `{"created_time": "2026-12-27T12:00:00Z", "providers": [
		{"client_id": "removed", "transfer_data_last_24h": 1}, {"client_id": "shed", "transfer_data_last_24h": 2}
	]}`)
	server.SetAnswer(apitest.PathSharingStatuses, `{"truncated": true, "providers": [
		{"client_id": "attic", "reason_code": "network_only"}
	], "provided": {"unpaid_byte_count": 8}}`)
	return server, client
}

func names(devices []fleet.Device) []string {
	var found []string
	for _, device := range devices {
		found = append(found, device.Name)
	}
	return found
}

func TestRead(test *testing.T) {
	_, client := newClient(test)
	read, err := fleet.Read(context.Background(), client)
	if err != nil || read.DaysErr != nil || read.StatusesErr != nil {
		test.Fatal(err, read.DaysErr, read.StatusesErr)
	}
	if got, want := names(read.List), []string{"Old phone", "Shed", "recent", "Attic", "removed"}; !slices.Equal(got, want) {
		test.Fatalf("the devices are %q, want %q", got, want)
	}
	if !read.IsPartial || read.UnpaidBytes != 8 || !read.MadeAt.Equal(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)) {
		test.Errorf("got %+v", read)
	}
	signedIn := read.SignedIn()
	if got, want := names(signedIn), []string{"Attic", "Shed", "recent", "Old phone"}; !slices.Equal(got, want) {
		test.Fatalf("the devices that are signed in are %q, want %q", got, want)
	}
	attic, shed, phone, removed := signedIn[0], signedIn[1], signedIn[2], read.List[4]
	if attic.Day != nil || attic.Status == nil || attic.Status.State != api.SharingOwnDevicesOnly || !attic.Shares() || !attic.IsOnline() {
		test.Errorf("got the first device as %+v", attic)
	}
	if shed.Day == nil || shed.Day.SharedBytes != 2<<30 || shed.Status != nil || !shed.Shares() || !shed.IsOnline() {
		test.Errorf("got the second device as %+v", shed)
	}
	if phone.Day != nil || phone.Status != nil || phone.Shares() || phone.IsOnline() {
		test.Errorf("got the third device as %+v", phone)
	}
	if removed.Details != nil || removed.Day == nil || !removed.Shares() || removed.IsOnline() {
		test.Errorf("got the device that is gone as %+v", removed)
	}
}

func TestReadWithFailures(test *testing.T) {
	no := apitest.Fault{Status: http.StatusTeapot, Body: "No."}
	server, client := newClient(test)
	server.Fail(apitest.PathSharingDays, no)
	server.Fail(apitest.PathSharingStatuses, no)
	read, err := fleet.Read(context.Background(), client)
	if err != nil || read.DaysErr == nil || read.StatusesErr == nil || len(read.List) != 4 {
		test.Errorf("without the figures, got %+v and the error %v", read, err)
	}

	// The other requests are given up, and must not hide why.
	server.Fail(apitest.PathDevices, no)
	_, err = fleet.Read(context.Background(), client)
	var statusError *api.StatusError
	if !errors.As(err, &statusError) || statusError.StatusCode != http.StatusTeapot {
		test.Errorf("without the list, got the error %v", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := fleet.Read(cancelled, client); !errors.Is(err, context.Canceled) {
		test.Errorf("got the error %v after cancelling", err)
	}
}

func TestReadStatus(test *testing.T) {
	server, client := newClient(test)
	server.SetAnswer(apitest.PathSharingStatuses+"?client_id=shed", `{"providers": [{"client_id": "shed", "reason_code": "slow"}]}`)
	for clientID, device := range map[string]fleet.Device{
		"shed":  {ClientID: "shed", Day: &api.SharingDay{}},
		"phone": {ClientID: "phone", Details: &api.Device{}},
		"attic": {ClientID: "attic", Status: &api.SharingStatus{State: api.SharingFine}},
	} {
		if err := device.ReadStatus(context.Background(), client); err != nil {
			test.Fatal(err)
		}
		isMissing := device.Status == nil
		if isMissing != (clientID == "phone") || !isMissing && (device.Status.State == api.SharingSlow) != (clientID == "shed") {
			test.Errorf("the status of %s is %+v", clientID, device.Status)
		}
	}
	if asked := len(server.Requests(apitest.PathSharingStatuses)); asked != 1 {
		test.Errorf("ur asked for %d devices, want only the one that shares and has no status", asked)
	}
}
