package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/atomicfile"
	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/settings"
)

const (
	muxDeviceName = "ur mux"
	// simultaneousParts is how many places ur adds to its device at once.
	simultaneousParts = 4
	// longestCleanUp is how long ur gets to remove its device when it stops.
	longestCleanUp = 15 * time.Second
	recordMode     = 0o600
	// saysDeviceIsGone is in the refusal to remove a device that isn't there.
	saysDeviceIsGone = "does not exist"
)

// muxLink is how a `ur mux` is connected to URnetwork. It is a device on the
// account, as somebody's phone is, with a part for each place.
type muxLink struct {
	deviceID string
	network  exit.Network
	exits    []*exit.Exit // one for each place
}

// connect adds a device to the account and starts to connect to every place. When
// that fails, it takes the device away again. It first removes a device that is
// still in the record, from an earlier `ur mux` or an attempt that failed.
func (session *muxSession) connect(ctx context.Context, client *api.Client) (*muxLink, error) {
	if leftover := session.claim.record.leftover(); leftover != "" {
		// It can be on another account, or gone already. Either way, it is no reason
		// not to connect.
		_ = removeDevice(ctx, client, leftover)
	}
	device, err := client.CreateDevice(ctx, api.NewDevice{Name: session.claim.deviceName()})
	if err != nil {
		return nil, failedChange(err, "add `ur mux` to your devices", "`ur mux` was added to your devices", listOfDevices)
	}
	session.claim.record.keep(device.ClientID)
	link := &muxLink{deviceID: device.ClientID}
	if err := session.open(ctx, client, link); err != nil {
		return nil, errors.Join(err, session.disconnect(ctx, link))
	}
	return link, nil
}

// open starts to connect to every place.
func (session *muxSession) open(ctx context.Context, client *api.Client, link *muxLink) error {
	parts, err := addParts(ctx, client, link.deviceID, len(session.places))
	if err != nil {
		return fmt.Errorf("couldn't connect to URnetwork: %w", err)
	}
	// The network has to outlast the context, so that it can say goodbye.
	link.network, err = session.app.OpenNetwork(context.WithoutCancel(ctx), session.app.APIURL, session.app.Version)
	if err != nil {
		return err
	}
	for index, place := range session.places {
		device, err := link.network.Open(parts[index].Secret, place)
		if err != nil {
			return err
		}
		link.exits = append(link.exits, exit.New(device, session.app.Now))
	}
	return nil
}

// addParts adds some parts to a device. Each one connects by itself, but the
// account has only one more device, and the parts are removed together with it.
func addParts(ctx context.Context, client *api.Client, deviceID string, count int) ([]api.DeviceAccess, error) {
	adding, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	parts := make([]api.DeviceAccess, count)
	waiting := make(chan int, count)
	for index := range count {
		waiting <- index
	}
	close(waiting)
	var workers sync.WaitGroup
	for range min(simultaneousParts, count) {
		workers.Go(func() {
			for index := range waiting {
				part, err := client.CreateDevice(adding, api.NewDevice{Name: muxDeviceName, ParentID: deviceID})
				if err != nil {
					stop(err) // the others are of no use now
				}
				parts[index] = part
			}
		})
	}
	workers.Wait()
	return parts, context.Cause(adding)
}

// disconnect ends a link and removes its device from the account, even if the user
// has had enough.
func (session *muxSession) disconnect(ctx context.Context, link *muxLink) error {
	if link.network != nil {
		link.network.Close()
	}
	cleaning, cancel := context.WithTimeout(context.WithoutCancel(ctx), longestCleanUp)
	defer cancel()
	client, err := session.quietClient(cleaning)
	if err == nil {
		err = removeDevice(cleaning, client, link.deviceID)
	}
	if err != nil {
		return fmt.Errorf(
			"couldn't remove `ur mux` from your devices, so the next `ur mux` on this computer does that, or URnetwork after about 30 days: %w",
			err,
		)
	}
	session.claim.record.clear()
	return nil
}

// removeDevice removes a device. It is fine if somebody else has done that.
func removeDevice(ctx context.Context, client *api.Client, deviceID string) error {
	err := client.RemoveDevice(ctx, deviceID)
	var refusal *api.RefusalError
	if errors.As(err, &refusal) && strings.Contains(refusal.Message, saysDeviceIsGone) {
		return nil
	}
	return err
}

// muxClaim is what makes a `ur mux` different from the others on this computer.
type muxClaim struct {
	number  int
	record  muxRecord
	release func()
}

// claimMux takes the lowest number that no other `ur mux` on this computer has,
// until it is released.
func (app *App) claimMux() muxClaim {
	for number := 1; ; number++ {
		release, err := app.Settings.Claim(fmt.Sprintf("mux-%d.lock", number))
		switch {
		case err == nil:
			return muxClaim{number: number, record: newMuxRecord(app.Settings, number), release: release}
		case !errors.Is(err, settings.ErrBusy):
			// It works without a number too, such as in a container without a home
			// folder. Without a record, it can't mistake another one's device for a
			// leftover.
			return muxClaim{number: 1, release: func() {}}
		}
	}
}

// deviceName is what the account's list of devices shows.
func (claim muxClaim) deviceName() string {
	if claim.number == 1 {
		return muxDeviceName
	}
	return fmt.Sprintf("%s %d", muxDeviceName, claim.number)
}

// muxRecord is a file with the ID of the device that a `ur mux` has on the account.
// It is for the next one with the same number, in case this one can't remove the
// device, such as when the computer loses its power. Without the file, the device
// would stay until URnetwork removes it, which is why nothing here is an error.
type muxRecord struct {
	path string // empty when there is no place for the file
}

func newMuxRecord(directory settings.Directory, number int) muxRecord {
	folder, err := directory.Path()
	if err != nil {
		return muxRecord{}
	}
	return muxRecord{path: filepath.Join(folder, fmt.Sprintf("mux-%d.device", number))}
}

// leftover returns the ID in the file, or nothing.
func (record muxRecord) leftover() string {
	if record.path == "" {
		return ""
	}
	contents, err := os.ReadFile(record.path)
	deviceID := strings.TrimSpace(string(contents))
	if err != nil || uuid.Validate(deviceID) != nil {
		return ""
	}
	return deviceID
}

func (record muxRecord) keep(deviceID string) {
	if record.path == "" {
		return
	}
	file, err := atomicfile.Create(record.path, recordMode)
	if err != nil {
		return
	}
	if _, err := fmt.Fprintln(file, deviceID); err != nil {
		_ = file.Discard()
		return
	}
	_ = file.Commit()
}

func (record muxRecord) clear() {
	if record.path != "" {
		_ = os.Remove(record.path)
	}
}
