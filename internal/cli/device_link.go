package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/atomicfile"
	"github.com/synmux/ur/internal/credentials"
	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/settings"
)

const (
	// simultaneousParts is how many places ur adds to its device at once.
	simultaneousParts = 4
	// longestCleanUp is how long ur gets to remove its device when it stops.
	longestCleanUp = 15 * time.Second
	recordMode     = 0o600
	// saysDeviceIsGone is in the refusal to remove a device that isn't there.
	saysDeviceIsGone = "does not exist"
)

// deviceLink is how a command is connected to URnetwork. It is a device on the
// account, as somebody's phone is, with a part for each destination.
type deviceLink struct {
	deviceID string
	network  exit.Network
	exits    []*exit.Exit // one for each destination
}

// deviceKeeper puts the device of a command on the account and takes it away again.
type deviceKeeper struct {
	app   *App
	claim deviceClaim

	// signIn is for the account that the device is on. The user may sign in to
	// another one in the meantime. Its mutex is held during a renewal, so that there
	// is only one at a time.
	mutex  sync.Mutex
	signIn credentials.Token
}

// quietClient returns a client for the time when a display is there, or when the
// command has already said everything. A warning about the sign-in would be in the
// way.
func (keeper *deviceKeeper) quietClient(ctx context.Context) (*api.Client, error) {
	quiet := *keeper.app
	quiet.Stderr = io.Discard
	keeper.mutex.Lock()
	defer keeper.mutex.Unlock()
	client, signIn, err := quiet.clientFor(ctx, keeper.signIn)
	keeper.signIn = signIn
	return client, err
}

// connect adds a device to the account and starts to connect to every destination.
// When that fails, it takes the device away again. It first removes the devices that
// are still in the record, from an earlier command or an attempt that failed.
func (keeper *deviceKeeper) connect(
	ctx context.Context, client *api.Client, destinations []exit.Destination,
) (*deviceLink, error) {
	var stillThere []string
	for _, leftover := range keeper.claim.record.devices() {
		// That is no reason not to connect. The next one tries again.
		if err := removeDevice(ctx, client, leftover); err != nil {
			stillThere = append(stillThere, leftover)
		}
	}
	device, err := client.CreateDevice(ctx, api.NewDevice{Name: keeper.claim.deviceName()})
	if err != nil {
		command := keeper.claim.command()
		return nil, failedChange(err, "add `"+command+"` to your devices", "`"+command+"` was added to your devices", listOfDevices)
	}
	keeper.claim.record.keep(append(stillThere, device.ClientID))
	link := &deviceLink{deviceID: device.ClientID}
	if err := keeper.open(ctx, client, link, destinations); err != nil {
		return nil, errors.Join(err, keeper.disconnect(ctx, link))
	}
	return link, nil
}

// open starts to connect to every destination.
func (keeper *deviceKeeper) open(
	ctx context.Context, client *api.Client, link *deviceLink, destinations []exit.Destination,
) error {
	parts, err := keeper.addParts(ctx, client, link.deviceID, len(destinations))
	if err != nil {
		return fmt.Errorf("couldn't connect to URnetwork: %w", err)
	}
	// The network has to outlast the context, so that it can say goodbye.
	link.network, err = keeper.app.OpenNetwork(context.WithoutCancel(ctx), keeper.app.APIURL, keeper.app.Version)
	if err != nil {
		return err
	}
	for index, destination := range destinations {
		device, err := link.network.Open(parts[index].Secret, destination)
		if err != nil {
			return err
		}
		link.exits = append(link.exits, exit.New(device, keeper.app.Now))
	}
	return nil
}

// addParts adds some parts to a device. Each one connects by itself, but the
// account has only one more device, and the parts are removed together with it.
func (keeper *deviceKeeper) addParts(
	ctx context.Context, client *api.Client, deviceID string, count int,
) ([]api.DeviceAccess, error) {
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
				part, err := client.CreateDevice(adding, api.NewDevice{Name: keeper.claim.command(), ParentID: deviceID})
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
func (keeper *deviceKeeper) disconnect(ctx context.Context, link *deviceLink) error {
	if link.network != nil {
		link.network.Close()
	}
	cleaning, cancel := context.WithTimeout(context.WithoutCancel(ctx), longestCleanUp)
	defer cancel()
	client, err := keeper.quietClient(cleaning)
	if err == nil {
		err = removeDevice(cleaning, client, link.deviceID)
	}
	if err != nil {
		return fmt.Errorf(
			"couldn't remove `%[1]s` from your devices, so the next `%[1]s` on this computer does that, or URnetwork after about 30 days: %[2]w",
			keeper.claim.command(), err,
		)
	}
	keeper.claim.record.drop(link.deviceID)
	return nil
}

// removeDevice removes a device. It is fine if somebody else has done that, or if the
// device is on another account.
func removeDevice(ctx context.Context, client *api.Client, deviceID string) error {
	err := client.RemoveDevice(ctx, deviceID)
	var refusal *api.RefusalError
	if errors.As(err, &refusal) && strings.Contains(refusal.Message, saysDeviceIsGone) {
		return nil
	}
	return err
}

// deviceClaim is what makes a running command different from others like it on this
// computer.
type deviceClaim struct {
	// name is that of the command without the "ur", such as "mux".
	name    string
	number  int
	record  deviceRecord
	release func()
}

// claimDevice takes the lowest number that no other command with this name has on
// this computer, until it is released.
func (app *App) claimDevice(name string) deviceClaim {
	for number := 1; ; number++ {
		release, err := app.Settings.Claim(fmt.Sprintf("%s-%d.lock", name, number))
		switch {
		case err == nil:
			return deviceClaim{name: name, number: number, record: newDeviceRecord(app.Settings, name, number), release: release}
		case !errors.Is(err, settings.ErrBusy):
			// It works without a number too, such as in a container without a home
			// folder. Without a record, it can't mistake another one's device for a
			// leftover.
			return deviceClaim{name: name, number: 1, release: func() {}}
		}
	}
}

// command is what the user typed, such as "ur mux".
func (claim deviceClaim) command() string { return "ur " + claim.name }

// deviceName is what the account's list of devices shows.
func (claim deviceClaim) deviceName() string {
	if claim.number == 1 {
		return claim.command()
	}
	return fmt.Sprintf("%s %d", claim.command(), claim.number)
}

// deviceRecord is a file with the IDs of the devices that a command has on the account:
// its own, and any that an earlier one left and that couldn't be removed yet. It is for
// the next one with the same name and number, in case this one can't remove them, such as
// when the computer loses its power. Without the file, they would stay until URnetwork
// removes them, which is why nothing here is an error. Only the command that has the
// number touches the file.
type deviceRecord struct {
	path string // empty when there is no place for the file
}

func newDeviceRecord(directory settings.Directory, name string, number int) deviceRecord {
	folder, err := directory.Path()
	if err != nil {
		return deviceRecord{}
	}
	return deviceRecord{path: filepath.Join(folder, fmt.Sprintf("%s-%d.device", name, number))}
}

// devices returns the IDs in the file, which has one on each line.
func (record deviceRecord) devices() []string {
	if record.path == "" {
		return nil
	}
	contents, err := os.ReadFile(record.path)
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(strings.Fields(string(contents)), func(word string) bool { return uuid.Validate(word) != nil })
}

// drop takes a device that is gone out of the file.
func (record deviceRecord) drop(deviceID string) {
	record.keep(slices.DeleteFunc(record.devices(), func(kept string) bool { return kept == deviceID }))
}

// keep replaces what is in the file. Without any devices, there is no file.
func (record deviceRecord) keep(deviceIDs []string) {
	if record.path == "" {
		return
	}
	if len(deviceIDs) == 0 {
		_ = os.Remove(record.path)
		return
	}
	file, err := atomicfile.Create(record.path, recordMode)
	if err != nil {
		return
	}
	defer func() { _ = file.Discard() }()
	// An unusual umask could otherwise leave a file that the next ur can't read.
	if err := file.Chmod(recordMode); err != nil {
		return
	}
	if _, err := fmt.Fprintln(file, strings.Join(deviceIDs, "\n")); err != nil {
		return
	}
	_ = file.Commit()
}
