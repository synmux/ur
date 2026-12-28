package fleet_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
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

// A device without a status doesn't share when URnetwork's answer is complete, unless
// it was only just switched on.
func TestReadTellsWhichStatusesAreUnknown(test *testing.T) {
	unknown := func(read fleet.Devices) []string {
		return names(slices.DeleteFunc(slices.Clone(read.List), func(device fleet.Device) bool { return !device.StatusIsUnknown }))
	}
	server, client := newClient(test)
	server.SetAnswer(apitest.PathSharingStatuses, `{"providers": [{"client_id": "attic", "reason_code": "network_only"}]}`)
	read, err := fleet.Read(context.Background(), client)
	if got, want := unknown(read), []string{"Shed"}; err != nil || !slices.Equal(got, want) {
		test.Errorf("with a complete answer, %q are unknown, want %q, and the error is %v", got, want, err)
	}
	server.Fail(apitest.PathSharingStatuses, apitest.Fault{Status: http.StatusTeapot, Body: "No."})
	read, err = fleet.Read(context.Background(), client)
	if got := unknown(read); err != nil || len(got) != len(read.List) {
		test.Errorf("without an answer, only %q are unknown, and the error is %v", got, err)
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

// The figures can take URnetwork several seconds, and are of no use without the list.
func TestReadGivesTheRestUpWithoutTheList(test *testing.T) {
	server, client := newClient(test)
	server.Fail(apitest.PathDevices, apitest.Fault{Status: http.StatusTeapot, Body: "No."})
	answerNow := make(chan struct{})
	defer close(answerNow)
	server.Before(apitest.PathSharingDays, func() { <-answerNow })
	server.Before(apitest.PathSharingStatuses, func() { <-answerNow })
	failed := make(chan error, 1)
	go func() {
		_, err := fleet.Read(context.Background(), client)
		failed <- err
	}()
	select {
	case err := <-failed:
		if err == nil {
			test.Error("ur has devices without a list of them")
		}
	case <-time.After(5 * time.Second):
		test.Error("ur waits for the other answers although it has no list")
	}
}

func TestReadNamesDevices(test *testing.T) {
	server, client := newClient(test)
	server.SetAnswer(apitest.PathSharingDays, `{"providers": []}`)
	server.SetAnswer(apitest.PathSharingStatuses, `{"providers": []}`)
	for given, want := range map[string]string{
		`"device_name": "Attic", "description": "Loft"`:          "Attic",
		`"device_name": "", "description": "Loft"`:               "Loft",
		`"device_name": "\u200b", "description": "Loft"`:         "Loft",
		`"device_name": " \u200b\u2060 ", "description": "\n"`:   "the-id",
		`"device_name": "\u3164\u00ad", "description": "\u202e"`: "the-id",
		`"device_name": "👩\u200d👧", "description": ""`:           "👩\u200d👧",
		`"device_name": "\u200bAttic", "description": ""`:        "\u200bAttic",
	} {
		server.SetAnswer(apitest.PathDevices, `{"clients": [{"client_id": "the-id", `+given+`}]}`)
		read, err := fleet.Read(context.Background(), client)
		if got := names(read.List); err != nil || !slices.Equal(got, []string{want}) {
			test.Errorf("a device with %s is called %q, want %q, and the error is %v", given, got, want, err)
		}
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

func TestReadStatuses(test *testing.T) {
	server, client := newClient(test)
	var devices []*fleet.Device
	for number := range 12 {
		device := &fleet.Device{ClientID: fmt.Sprintf("device-%d", number), StatusIsUnknown: number != 5}
		devices = append(devices, device)
		server.SetAnswer(apitest.PathSharingStatuses+"?client_id="+device.ClientID,
			fmt.Sprintf(`{"providers": [{"client_id": %q, "reason_code": "slow"}]}`, device.ClientID))
	}
	for _, failing := range []int{3, 7} {
		server.SetAnswer(apitest.PathSharingStatuses+"?client_id="+devices[failing].ClientID,
			fmt.Sprintf(`{"providers": [], "error": {"message": "Not device %d now."}}`, failing))
	}
	// The first request waits for another one, so that both are there at once.
	var now, most atomic.Int32
	another := make(chan struct{})
	arrives := sync.OnceFunc(func() { close(another) })
	server.Before(apitest.PathSharingStatuses, func() {
		asking := now.Add(1)
		defer now.Add(-1)
		if asking > 1 {
			arrives()
		}
		for highest := most.Load(); asking > highest && !most.CompareAndSwap(highest, asking); {
			highest = most.Load()
		}
		select {
		case <-another:
			time.Sleep(5 * time.Millisecond) // for more to arrive, if ur sends more
		case <-time.After(5 * time.Second):
			test.Error("ur asks about one device after the other")
			arrives()
		}
	})
	err := fleet.ReadStatuses(context.Background(), client, devices)
	if err == nil || err.Error() != "Not device 3 now." {
		test.Errorf("got the error %v, want the first one", err)
	}
	for number, device := range devices {
		isAnswered := number != 3 && number != 5 && number != 7
		if (device.Status != nil) != isAnswered || device.StatusIsUnknown != (number == 3 || number == 7) {
			test.Errorf("device %d is %+v", number, *device)
		}
	}
	if asked := len(server.Requests(apitest.PathSharingStatuses)); asked != 11 || most.Load() > 4 {
		test.Errorf("ur asked %d times, want 11, and %d times at once, want 4 at most", asked, most.Load())
	}
}
