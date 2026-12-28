package earnings

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/synmux/ur/internal/api"
)

// Device is a device that shares its connection, or did in the last 24 hours.
type Device struct {
	ClientID string
	// Name is what the account's owner calls the device, or its ID when it has
	// no name.
	Name string
	// Day is nil when the device started to share after URnetwork put the figures
	// of the last 24 hours together.
	Day *api.SharingDay
	// Status is nil when URnetwork left the device out, because it only looks at
	// 32 of them.
	Status *api.SharingStatus
}

// Devices is how an account's devices are doing.
type Devices struct {
	// List has those that shared the most first, and those without figures last.
	List []Device
	// MadeAt is when URnetwork put the figures of the last 24 hours together. It
	// keeps them for up to 6 hours when it is busy.
	MadeAt time.Time
	// UnpaidBytes is the data of the last settled week that earned nothing,
	// because no wallet was connected for it.
	UnpaidBytes int64
}

// ReadDevices returns the devices that share their connection.
func ReadDevices(ctx context.Context, client *api.Client) (Devices, error) {
	var (
		days     []api.SharingDay
		madeAt   time.Time
		named    []api.Device
		statuses api.SharingStatuses
	)
	err := together(ctx,
		func(ctx context.Context) (err error) {
			days, madeAt, err = client.SharingDays(ctx)
			return err
		},
		func(ctx context.Context) (err error) {
			named, err = client.Devices(ctx)
			return err
		},
		func(ctx context.Context) (err error) {
			statuses, err = client.SharingStatuses(ctx)
			return err
		},
	)
	if err != nil {
		return Devices{}, err
	}
	return Devices{List: join(days, named, statuses.Devices), MadeAt: madeAt, UnpaidBytes: statuses.UnpaidBytes}, nil
}

// together runs functions at the same time. When one fails, it stops the others
// and returns the first failure.
func together(ctx context.Context, functions ...func(context.Context) error) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var running sync.WaitGroup
	for _, function := range functions {
		running.Go(func() {
			if err := function(ctx); err != nil {
				stop(err) // only the first one counts
			}
		})
	}
	running.Wait()
	if ctx.Err() == nil {
		return nil
	}
	return context.Cause(ctx)
}

func join(days []api.SharingDay, named []api.Device, statuses []api.SharingStatus) []Device {
	names := map[string]string{}
	for _, device := range named {
		names[device.ClientID] = cmp.Or(device.Name, device.Description)
	}
	// Either list can have a device that the other one lacks.
	var devices []Device
	indexes := map[string]int{}
	deviceWith := func(clientID string) *Device {
		index, isKnown := indexes[clientID]
		if !isKnown {
			index = len(devices)
			indexes[clientID] = index
			devices = append(devices, Device{ClientID: clientID, Name: cmp.Or(names[clientID], clientID)})
		}
		return &devices[index]
	}
	for _, day := range days {
		deviceWith(day.ClientID).Day = &day
	}
	for _, status := range statuses {
		deviceWith(status.ClientID).Status = &status
	}
	slices.SortStableFunc(devices, func(one, other Device) int {
		return cmp.Or(cmp.Compare(other.sharedOrUnknown(), one.sharedOrUnknown()), cmp.Compare(one.Name, other.Name))
	})
	return devices
}

// sharedOrUnknown returns how much the device shared, or less than nothing when
// that isn't known.
func (device Device) sharedOrUnknown() int64 {
	if device.Day == nil {
		return -1
	}
	return device.Day.SharedBytes
}
