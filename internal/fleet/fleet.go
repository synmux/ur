// Package fleet joins what the API says in several places about the devices of
// an account.
package fleet

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/text"
)

// Device is one of an account's devices.
type Device struct {
	ClientID string
	// Name is what the account's owner calls the device, or its ID when it has
	// no name that anybody could see.
	Name string
	// Details is nil for a device that isn't signed in any more, but shared its
	// connection in the last 24 hours.
	Details *api.Device
	// Day is nil when the device doesn't share its connection, and when it started
	// to after URnetwork put the figures of the last 24 hours together.
	Day *api.SharingDay
	// Status is nil when the device doesn't share its connection, not even with
	// the account's own devices, and when StatusIsUnknown.
	Status *api.SharingStatus
	// StatusIsUnknown says that the device may have a status that couldn't be read,
	// or that URnetwork left out. It only looks at 32 devices at once, and needs some
	// minutes to notice one that was just switched on.
	StatusIsUnknown bool
}

// Devices is what is known about an account's devices.
type Devices struct {
	List []Device
	// MadeAt is when URnetwork put the figures of the last 24 hours together. It
	// keeps them for up to 6 hours when it is busy.
	MadeAt time.Time
	// IsPartial says that more devices share their connection than URnetwork gives
	// a status of.
	IsPartial bool
	// UnpaidBytes is the data of the last settled week that earned nothing,
	// because no wallet was connected for it.
	UnpaidBytes int64
	// DaysErr and StatusesErr say why no device has a Day or a Status. Those only
	// matter to a device that shares its connection.
	DaysErr, StatusesErr error
}

// Read returns the devices of the account. It fails only when it can't tell which
// devices there are.
func Read(ctx context.Context, client *api.Client) (Devices, error) { return read(ctx, client, true) }

// ReadWithoutDays is Read without what the devices shared in the last 24 hours,
// which can take URnetwork several seconds to say.
func ReadWithoutDays(ctx context.Context, client *api.Client) (Devices, error) {
	return read(ctx, client, false)
}

func read(ctx context.Context, client *api.Client, withDays bool) (Devices, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var (
		read      Devices
		listed    []api.Device
		listedErr error
		days      []api.SharingDay
		statuses  api.SharingStatuses
		reading   sync.WaitGroup
	)
	reading.Go(func() {
		if listed, listedErr = client.Devices(ctx); listedErr != nil {
			stop() // the rest is of no use then
		}
	})
	if withDays {
		reading.Go(func() { days, read.MadeAt, read.DaysErr = client.SharingDays(ctx) })
	}
	reading.Go(func() { statuses, read.StatusesErr = client.SharingStatuses(ctx) })
	reading.Wait()
	if listedErr != nil {
		return Devices{}, listedErr
	}
	read.List = join(listed, days, statuses.Devices)
	read.IsPartial, read.UnpaidBytes = statuses.IsPartial, statuses.UnpaidBytes
	for index := range read.List {
		device := &read.List[index]
		device.StatusIsUnknown = device.Status == nil && (read.IsPartial || read.StatusesErr != nil || device.isSwitchedOn())
	}
	return read, nil
}

// join puts together what belongs to the same device. Each list can have devices
// that the others lack.
func join(listed []api.Device, days []api.SharingDay, statuses []api.SharingStatus) []Device {
	var joined []Device
	indexes := map[string]int{}
	deviceWith := func(clientID string) *Device {
		index, isKnown := indexes[clientID]
		if !isKnown {
			index = len(joined)
			indexes[clientID] = index
			joined = append(joined, Device{ClientID: clientID, Name: clientID})
		}
		return &joined[index]
	}
	for _, details := range listed {
		device := deviceWith(details.ClientID)
		device.Details = &details
		for _, name := range []string{details.Name, details.Description} {
			if text.IsVisible(name) {
				device.Name = name
				break
			}
		}
	}
	for _, day := range days {
		deviceWith(day.ClientID).Day = &day
	}
	for _, status := range statuses {
		deviceWith(status.ClientID).Status = &status
	}
	return joined
}

// statusesAtOnce is how many devices ReadStatuses asks about at the same time.
const statusesAtOnce = 4

// ReadStatuses asks for the status of each of the devices, if it is unknown. One
// failure doesn't say anything about the next device, so it asks about all of them
// and returns the first failure.
func ReadStatuses(ctx context.Context, client *api.Client, devices []*Device) error {
	failures := make([]error, len(devices))
	positions := make(chan int)
	var asking sync.WaitGroup
	for range statusesAtOnce {
		asking.Go(func() {
			for position := range positions {
				failures[position] = devices[position].ReadStatus(ctx, client)
			}
		})
	}
	for position := range devices {
		positions <- position
	}
	close(positions)
	asking.Wait()
	return cmp.Or(failures...)
}

// ReadStatus asks for the status of the device, if it is unknown. It is for a few
// devices of an account that has more than URnetwork gives in one answer.
func (device *Device) ReadStatus(ctx context.Context, client *api.Client) error {
	if !device.StatusIsUnknown {
		return nil
	}
	status, err := client.SharingStatusOf(ctx, device.ClientID)
	if err != nil {
		return err
	}
	device.Status, device.StatusIsUnknown = status, false
	return nil
}

// Shares reports whether the device shares its connection, or did in the last 24
// hours.
func (device Device) Shares() bool {
	return device.Status != nil || device.Day != nil || device.isSwitchedOn()
}

// isSwitchedOn reports whether the device is set to share with everyone.
func (device Device) isSwitchedOn() bool {
	return device.Details != nil && device.Details.SharesWithEveryone()
}

// IsOnline reports whether the device is connected to URnetwork.
func (device Device) IsOnline() bool {
	return device.Details != nil && len(device.Details.Connections) > 0
}

// SignedIn returns the devices that are signed in to the account: those that are
// online first, and then the one that was there last.
func (read Devices) SignedIn() []Device {
	signedIn := slices.DeleteFunc(slices.Clone(read.List), func(device Device) bool { return device.Details == nil })
	slices.SortStableFunc(signedIn, func(one, other Device) int {
		if one.IsOnline() != other.IsOnline() {
			if one.IsOnline() {
				return -1
			}
			return 1
		}
		bySeen := 0
		if !one.IsOnline() {
			bySeen = other.Details.SeenTime.Compare(one.Details.SeenTime)
		}
		return cmp.Or(bySeen, cmp.Compare(one.Name, other.Name), cmp.Compare(one.ClientID, other.ClientID))
	})
	return signedIn
}
