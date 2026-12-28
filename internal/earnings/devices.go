package earnings

import (
	"cmp"
	"context"
	"slices"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/fleet"
)

// ReadDevices returns the devices that share their connection, or did in the last
// 24 hours. Those that shared the most come first, and those without figures last.
// Like fleet.Read, it fails only when it can't tell which devices there are.
func ReadDevices(ctx context.Context, client *api.Client) (fleet.Devices, error) {
	read, err := fleet.Read(ctx, client)
	if err != nil {
		return fleet.Devices{}, err
	}
	read.List = slices.DeleteFunc(read.List, func(device fleet.Device) bool { return !device.Shares() })
	slices.SortStableFunc(read.List, func(one, other fleet.Device) int {
		return cmp.Or(cmp.Compare(sharedOrUnknown(other), sharedOrUnknown(one)), cmp.Compare(one.Name, other.Name))
	})
	return read, nil
}

// sharedOrUnknown returns how much the device shared, or less than nothing when
// that isn't known.
func sharedOrUnknown(device fleet.Device) int64 {
	if device.Day == nil {
		return -1
	}
	return device.Day.SharedBytes
}
