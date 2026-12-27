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
	api.SharingDay
	// Name is what the account's owner calls the device, or its ID when it has
	// no name.
	Name string
	// Status is nil when URnetwork left the device out, because it only looks at
	// 32 of them.
	Status *api.SharingStatus
}

// Devices is how an account's devices are doing.
type Devices struct {
	// List has those that shared the most first.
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
	statusOf := map[string]*api.SharingStatus{}
	for _, status := range statuses {
		statusOf[status.ClientID] = &status
	}
	devices := make([]Device, 0, len(days))
	for _, day := range days {
		devices = append(devices, Device{
			SharingDay: day, Name: cmp.Or(names[day.ClientID], day.ClientID), Status: statusOf[day.ClientID],
		})
	}
	slices.SortStableFunc(devices, func(one, other Device) int {
		return cmp.Or(cmp.Compare(other.SharedBytes, one.SharedBytes), cmp.Compare(one.Name, other.Name))
	})
	return devices
}
