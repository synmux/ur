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
	if attic.Day != nil || attic.Status == nil || attic.Status.State != api.SharingOwnDevicesOnly || attic.StatusIsUnknown || !attic.Shares() || !attic.IsOnline() {
		test.Errorf("got the first device as %+v", attic)
	}
	if shed.Day == nil || shed.Day.SharedBytes != 2<<30 || shed.Status != nil || !shed.StatusIsUnknown || !shed.Shares() || !shed.IsOnline() {
		test.Errorf("got the second device as %+v", shed)
	}
	if phone.Day != nil || phone.Status != nil || !phone.StatusIsUnknown || phone.Shares() || phone.IsOnline() {
		test.Errorf("got the third device as %+v", phone)
	}
	if removed.Details != nil || removed.Day == nil || !removed.Shares() || removed.IsOnline() {
		test.Errorf("got the device that is gone as %+v", removed)
	}
}

// A device without a status doesn't share when URnetwork's answer is complete.
func TestReadTellsWhichStatusesAreUnknown(test *testing.T) {
	server, client := newClient(test)
	server.SetAnswer(apitest.PathSharingStatuses, `{"providers": [{"client_id": "attic", "reason_code": "network_only"}]}`)
	read, err := fleet.Read(context.Background(), client)
	if err != nil || slices.ContainsFunc(read.List, func(device fleet.Device) bool { return device.StatusIsUnknown }) {
		test.Errorf("a complete answer gives %+v and the error %v", read, err)
	}
	server.Fail(apitest.PathSharingStatuses, apitest.Fault{Status: http.StatusTeapot, Body: "No."})
	read, err = fleet.Read(context.Background(), client)
	if err != nil || slices.ContainsFunc(read.List, func(device fleet.Device) bool { return !device.StatusIsUnknown }) {
		test.Errorf("without an answer, got %+v and the error %v", read, err)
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

func TestReadWithoutDays(test *testing.T) {
	server, client := newClient(test)
	read, err := fleet.ReadWithoutDays(context.Background(), client)
	if err != nil || read.DaysErr != nil || !read.MadeAt.IsZero() || len(read.List) != 4 || read.List[1].Day != nil {
		test.Errorf("got %+v and the error %v", read, err)
	}
	if asked := len(server.Requests(apitest.PathSharingDays)); asked != 0 {
		test.Errorf("ur asked %d times for what it doesn't need", asked)
	}
}

func TestReadStatus(test *testing.T) {
	server, client := newClient(test)
	server.SetAnswer(apitest.PathSharingStatuses+"?client_id=shed", `{"providers": [{"client_id": "shed", "reason_code": "slow"}]}`)
	server.SetAnswer(apitest.PathSharingStatuses+"?client_id=stopped",
		`{"providers": [], "error": {"message": "Provider client not found in this network."}}`)
	server.SetAnswer(apitest.PathSharingStatuses+"?client_id=busy", `{"error": {"message": "Not now."}}`)
	for _, wanted := range []struct {
		device           fleet.Device
		state            api.SharingState
		fails, isUnknown bool
		requests         int
	}{
		{device: fleet.Device{ClientID: "shed", StatusIsUnknown: true}, state: api.SharingSlow, requests: 1},
		{device: fleet.Device{ClientID: "stopped", StatusIsUnknown: true, Day: &api.SharingDay{}}, requests: 1},
		{device: fleet.Device{ClientID: "busy", StatusIsUnknown: true}, fails: true, isUnknown: true, requests: 1},
		{device: fleet.Device{ClientID: "phone"}},
		{device: fleet.Device{ClientID: "attic", Status: &api.SharingStatus{State: api.SharingFine}}, state: api.SharingFine},
	} {
		device, before := wanted.device, len(server.Requests(apitest.PathSharingStatuses))
		err := device.ReadStatus(context.Background(), client)
		var state api.SharingState
		if device.Status != nil {
			state = device.Status.State
		}
		if (err != nil) != wanted.fails || state != wanted.state || device.StatusIsUnknown != wanted.isUnknown {
			test.Errorf("%s has the state %q (unknown: %t) and the error %v", device.ClientID, state, device.StatusIsUnknown, err)
		}
		if asked := len(server.Requests(apitest.PathSharingStatuses)) - before; asked != wanted.requests {
			test.Errorf("ur asked %d times about %s, want %d", asked, device.ClientID, wanted.requests)
		}
	}
}
